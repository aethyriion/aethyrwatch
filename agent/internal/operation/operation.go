// Package operation restarts and updates the game server so that players are warned, a bad version goes back, and the
// operator's sign-in limit returns whatever happens to the agent.
package operation

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aethyriion/aethyrwatch/agent/internal/host"
	"github.com/aethyriion/aethyrwatch/agent/internal/openwatch"
)

// blockLimit lets no new player in: 0 would mean no limit, so one is the lowest. An empty server still takes one player, and
// the game's own admins are never held back.
const blockLimit = 1

// notKept is how the server says that a change holds, but is lost at its next start.
const notKept = "set, but not kept for the next start"

// Server is the OpenWatch admin surface.
type Server interface {
	Info(context.Context) (openwatch.Info, error)
	Login(context.Context) (openwatch.Login, error)
	SetLogin(context.Context, int) (openwatch.Login, error)
	Occupied(context.Context) (matches, players int, err error)
	Notice(ctx context.Context, text string) error
}

// Container is the server's container.
type Container interface {
	Ref(digest string) (string, error)
	Configured() (string, error)
	// Pull also refuses a version below that of the image notBelow; "" stands for no limit.
	Pull(ctx context.Context, ref, notBelow string) error
	Up(ctx context.Context, ref string) error
	Stop(ctx context.Context) error
	Inspect(ctx context.Context) (host.State, error)
}

// State copies the server's files. Backup makes an encrypted copy and puts it in the bucket.
type State interface {
	Backup(ctx context.Context) error
	Snapshot() error
	Restore() error
	DropSnapshot() error
}

// Times are the waits. Default is for the real server; the tests use shorter ones.
type Times struct {
	Drain  time.Duration // the longest wait for the matches
	Poll   time.Duration // between two looks at the server
	Start  time.Duration // the longest a server may take until it answers
	Steady time.Duration // how long it must then answer without a restart
	Retry  time.Duration // between two tries to give the limit back
}

// Default is what the plan asks for.
var Default = Times{Drain: 20 * time.Minute, Poll: 5 * time.Second, Start: 4 * time.Minute, Steady: 45 * time.Second, Retry: 5 * time.Second}

// ErrBusy refuses an operation while another one runs.
var ErrBusy = errors.New("another operation is running")

// Manager runs one operation at a time.
type Manager struct {
	server    Server
	container Container
	state     State
	times     Times
	files     files
	log       *slog.Logger
	changed   func(Record) // told of each step

	mu      sync.Mutex
	broken  error // the journal cannot be read: no operation may overwrite it
	current *Record
	last    *Record
	cancel  context.CancelFunc // ends the drain; nil outside it
	first   context.CancelFunc // ends a first start, which an operation may replace; nil outside it
	keeping sync.Mutex         // held while an ended operation's limit is given back, and while a new one begins
	done    chan struct{}      // closed when the running operation is over
}

// New makes a manager whose journal is in dir. Call Recover before anything else.
func New(dir string, server Server, container Container, state State, times Times, log *slog.Logger, changed func(Record)) *Manager {
	m := &Manager{server: server, container: container, state: state, times: times, log: log, changed: changed,
		files: files{journal: filepath.Join(dir, "operation.json"), last: filepath.Join(dir, "last-operation.json")}}
	last, err := m.files.load(m.files.last)
	if err != nil {
		log.Warn("the record of the last operation cannot be read", "error", err)
	}
	m.last = last
	return m
}

// Recover finishes what an earlier run of the agent left. It returns at once; the work goes on until ctx ends. A journal that
// cannot be read is an error, because it may hold a sign-in limit that must go back.
func (m *Manager) Recover(ctx context.Context) error {
	r, err := m.files.load(m.files.journal)
	if err != nil {
		err = fmt.Errorf("the operation journal %s cannot be read, and may hold a sign-in limit that must go back: %w", m.files.journal, err)
		m.mu.Lock()
		m.broken = err
		m.mu.Unlock()
		return err
	}
	if r == nil {
		return nil
	}
	if m.last != nil && m.last.ID == r.ID && m.last.RollbackFailed { // it was over but for its journal
		return os.Remove(m.files.journal)
	}
	m.log.Warn("an operation was interrupted", "id", r.ID, "kind", r.Kind, "phase", r.Phase)
	m.begin(r)
	go func() {
		defer m.end()
		m.resume(ctx, r)
	}()
	return nil
}

// Start begins an operation and returns its record. digest is for an update alone. With now, a restart does not wait for the matches.
func (m *Manager) Start(ctx context.Context, kind Kind, digest, actor string, now bool) (Record, error) {
	m.mu.Lock()
	broken := m.broken
	m.mu.Unlock()
	if broken != nil {
		return Record{}, broken
	}
	old, err := m.container.Configured()
	if err != nil {
		return Record{}, fmt.Errorf("the running version is not known: %w", err)
	}
	m.keeping.Lock()
	defer m.keeping.Unlock()
	fromCopy := m.Broken()
	if fromCopy && kind != Update {
		return Record{}, errBroken
	}
	r := &Record{ID: rand.Text()[:16], Kind: kind, Actor: actor, Phase: Preparing, OldImage: old, NewImage: old, FromCopy: fromCopy, Began: time.Now().UTC()}
	_, last := m.Status()
	if fromCopy {
		r.OldImage = last.OldImage // the copy is from that version
	}
	if last != nil && last.LimitSaved { // it could not be given back yet, so what the server has now is not the operator's
		r.LimitSaved, r.Limit, r.LimitForce = true, last.Limit, last.LimitForce
	}
	if kind == Update {
		if r.NewImage, err = m.container.Ref(digest); err != nil {
			return Record{}, err
		}
		if r.NewImage == old && !fromCopy {
			return Record{}, errors.New("the server runs that version already")
		}
	}
	for !m.begin(r) {
		if !m.endFirstStart() {
			return Record{}, ErrBusy
		}
	}
	if err := m.files.save(m.files.journal, r); err != nil {
		m.end()
		return Record{}, err
	}
	first := *r
	go func() {
		defer m.end()
		m.run(ctx, r, now)
	}()
	return first, nil
}

// Cancel ends the wait for the matches. After it, an operation cannot be stopped.
func (m *Manager) Cancel() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel == nil {
		return errors.New("no operation is waiting for matches")
	}
	m.cancel()
	return nil
}

// Status gives the running operation and the last one; either can be nil.
func (m *Manager) Status() (current, last *Record) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current != nil {
		c := *m.current
		current = &c
	}
	if m.last != nil {
		l := *m.last
		last = &l
	}
	return current, last
}

// Busy reports whether an operation runs.
func (m *Manager) Busy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.done != nil
}

var errBroken = errors.New("the last rollback failed and the server's files may be damaged: install a version from the panel, which puts the rollback copy back first, or see agent/README.md")

// Broken says that the last rollback failed and nothing has repaired it since. The rollback copy must stay that long.
func (m *Manager) Broken() bool {
	_, last := m.Status()
	return last != nil && last.RollbackFailed && !last.Repaired
}

// checkRepair looks whether a person repaired the server after a failed rollback: the agent starts nothing in that state. One
// answer proves little, so the server must pass the same check as a new version.
func (m *Manager) checkRepair(ctx context.Context) {
	_, before := m.Status()
	if _, err := m.server.Info(ctx); err != nil {
		return
	}
	ref, err := m.container.Configured()
	if err == nil {
		err = m.healthy(ctx, ref)
	}
	if err != nil {
		m.log.Warn("the server answers after a failed rollback, but is not healthy", "error", err)
		return
	}
	m.keeping.Lock()
	defer m.keeping.Unlock()
	if _, last := m.Status(); !m.Busy() && last != nil && last.ID == before.ID {
		last.Repaired = true
		if err := m.files.save(m.files.last, last); err != nil {
			m.log.Error("the last operation's record cannot be written", "error", err)
			return
		}
		m.mu.Lock()
		m.last = last
		m.mu.Unlock()
		m.log.Info("the server was repaired by hand, and is healthy")
	}
}

// endFirstStart makes room for an operation when what runs is only a first start. A version that cannot start must not keep a
// better one away.
func (m *Manager) endFirstStart() bool {
	m.mu.Lock()
	stop, done := m.first, m.done
	m.mu.Unlock()
	if done == nil {
		return true
	}
	if stop == nil {
		return false
	}
	stop()
	<-done
	return true
}

// Wait blocks until no operation runs.
func (m *Manager) Wait() {
	m.mu.Lock()
	done := m.done
	m.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (m *Manager) begin(r *Record) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.done != nil {
		return false
	}
	c := *r
	m.current, m.done = &c, make(chan struct{})
	return true
}

func (m *Manager) end() {
	m.mu.Lock()
	defer m.mu.Unlock()
	close(m.done)
	m.current, m.done, m.cancel, m.first = nil, nil, nil, nil
}

// step writes the phase to disk, then tells of it.
func (m *Manager) step(r *Record, p Phase, detail string) error {
	r.Phase, r.Detail = p, detail
	if err := m.files.save(m.files.journal, r); err != nil {
		return fmt.Errorf("the journal cannot be written: %w", err)
	}
	m.tell(r)
	return nil
}

func (m *Manager) tell(r *Record) {
	c := *r
	m.mu.Lock()
	m.current = &c
	m.mu.Unlock()
	m.log.Info("operation", "id", r.ID, "kind", r.Kind, "phase", r.Phase, "detail", r.Detail)
	m.changed(c)
}

// run is an operation from its start. When ctx ends the agent is stopping: it leaves the journal for the next start.
func (m *Manager) run(ctx context.Context, r *Record, now bool) {
	if r.FromCopy {
		m.fromCopy(ctx, r)
		return
	}
	if r.Kind == Update {
		if err := m.prepare(ctx, r); err != nil {
			m.close(ctx, r, false, "nothing was changed: "+err.Error())
			return
		}
	}
	if !now {
		if err := m.drain(ctx, r); err != nil {
			m.close(ctx, r, false, "the server was not touched: "+err.Error())
			return
		}
	}
	if err := m.step(r, Stopping, "stopping the server"); err != nil {
		m.close(ctx, r, false, err.Error())
		return
	}
	if err := m.container.Stop(ctx); err != nil {
		m.revive(ctx, r, "the server could not be stopped: "+err.Error())
		return
	}
	if r.Kind == Update {
		if err := m.state.Snapshot(); err != nil {
			m.revive(ctx, r, "the rollback copy failed: "+err.Error())
			return
		}
		if err := m.step(r, Swapping, "starting the new version"); err != nil {
			m.revive(ctx, r, err.Error())
			return
		}
	}
	m.bringUp(ctx, r)
}

// fromCopy is an update after a failed rollback. No server runs, and the files are not worth a backup: the copy goes back first.
func (m *Manager) fromCopy(ctx context.Context, r *Record) {
	err := m.step(r, Preparing, "downloading the version and its data pack")
	if err == nil {
		notBelow := r.OldImage
		if r.NewImage == r.OldImage { // the way back: the copy is from this very version
			notBelow = ""
		}
		err = m.container.Pull(ctx, r.NewImage, notBelow)
	}
	if err == nil {
		err = m.step(r, Stopping, "putting the rollback copy back")
	}
	if err == nil {
		err = m.container.Stop(ctx)
	}
	if err == nil {
		err = m.state.Restore()
	}
	if err == nil {
		err = m.step(r, Swapping, "starting the version")
	}
	if err != nil {
		m.abandon(ctx, r, "the rollback copy is still there, and nothing was started: "+err.Error())
		return
	}
	m.bringUp(ctx, r)
}

func (m *Manager) prepare(ctx context.Context, r *Record) error {
	if err := m.step(r, Preparing, "downloading the new version and its data pack"); err != nil {
		return err
	}
	if err := m.container.Pull(ctx, r.NewImage, r.OldImage); err != nil {
		return err
	}
	if err := m.step(r, Preparing, "backing up"); err != nil {
		return err
	}
	return m.state.Backup(ctx)
}

// drain blocks new sign-ins, warns the players and waits for the matches, but not for ever.
func (m *Manager) drain(ctx context.Context, r *Record) error {
	login, err := m.server.Login(ctx)
	// A server that gives no answer at all for so long is as good as down. One that answers with an error is not.
	var act *openwatch.ActError
	for end := time.Now().Add(m.times.Start); err != nil && !errors.Is(err, openwatch.ErrNoServer) && !errors.As(err, &act); login, err = m.server.Login(ctx) {
		if time.Now().After(end) {
			m.log.Warn("the server does not answer: going on without a warning to the players", "error", err)
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(m.times.Poll):
		}
	}
	if errors.Is(err, openwatch.ErrNoServer) {
		return nil // nobody plays on a server that is down, and an update may be its cure
	}
	if err != nil {
		return err
	}
	// The old limit is on disk before the server gets the new one.
	if !r.LimitSaved {
		r.LimitSaved, r.Limit = true, login.Limit
	}
	if err := m.step(r, Draining, "waiting for the matches to end"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, m.times.Drain)
	defer cancel()
	stopped := false
	m.mu.Lock()
	m.cancel = func() { stopped = true; cancel() }
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.cancel = nil
		m.mu.Unlock()
	}()
	if _, err := m.server.SetLogin(ctx, blockLimit); err != nil && !strings.HasPrefix(err.Error(), notKept) {
		return fmt.Errorf("sign-ins could not be blocked: %w", err)
	}
	what := "restarts"
	if r.Kind == Update {
		what = "restarts for an update"
	}
	end := time.Now().Add(m.times.Drain)
	// Warn at the start, and again when half, a quarter and a twentieth of the time is left.
	marks := []time.Duration{m.times.Drain, m.times.Drain / 2, m.times.Drain / 4, m.times.Drain / 20}
	for {
		left := time.Until(end)
		if len(marks) > 0 && left <= marks[0] {
			for len(marks) > 0 && left <= marks[0] {
				marks = marks[1:]
			}
			// A notice that fails is no reason to stop.
			if err := m.server.Notice(ctx, fmt.Sprintf("AethyrWatch %s in %d min at the latest. Please finish your match.", what, int((left+59*time.Second)/time.Minute))); err != nil {
				m.log.Warn("the notice was not sent", "error", err)
			}
		}
		if n, _, err := m.server.Occupied(ctx); err == nil && n == 0 {
			return nil
		} else if err == nil {
			if d := fmt.Sprintf("waiting for %d matches", n); d != r.Detail {
				r.Detail = d
				m.tell(r)
			}
		}
		select {
		case <-ctx.Done():
			m.mu.Lock()
			defer m.mu.Unlock()
			if stopped {
				return errors.New("cancelled")
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil // the wait is over; the players had their warnings
			}
			return ctx.Err()
		case <-time.After(m.times.Poll):
		}
	}
}

// bringUp starts the new version and keeps it only when it is healthy.
func (m *Manager) bringUp(ctx context.Context, r *Record) {
	err := m.container.Up(ctx, r.NewImage)
	if err == nil {
		err = m.healthy(ctx, r.NewImage)
	}
	if err == nil {
		m.close(ctx, r, true, "done")
		return
	}
	if ctx.Err() != nil {
		return
	}
	if r.Kind == Restart {
		m.close(ctx, r, false, "the server did not come back: "+err.Error())
		return
	}
	m.rollback(ctx, r, "the new version is not healthy: "+err.Error())
}

// rollback puts the old version and the state from before the update back. It may run again after a crash.
func (m *Manager) rollback(ctx context.Context, r *Record, why string) {
	if err := m.step(r, RollingBack, why); err != nil {
		m.log.Error("rolling back without the journal", "error", err)
	}
	err := m.container.Stop(ctx)
	if err == nil {
		err = m.state.Restore()
	}
	if err == nil {
		err = m.container.Up(ctx, r.OldImage)
	}
	if err == nil {
		err = m.healthy(ctx, r.OldImage)
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		m.abandon(ctx, r, why+"; THE ROLLBACK FAILED TOO: install another version, or repair the server by hand: "+err.Error())
		return
	}
	m.close(ctx, r, false, "rolled back: "+why)
}

// abandon ends an operation that leaves no server that is known to work. The copy and the saved limit stay for the next one.
func (m *Manager) abandon(ctx context.Context, r *Record, detail string) {
	if ctx.Err() != nil {
		return // the next start goes on from the journal
	}
	r.OK, r.RollbackFailed, r.Detail = false, true, detail
	m.finish(r)
}

// finish writes the operation's record and closes the journal.
func (m *Manager) finish(r *Record) {
	if err := m.files.finish(r); err != nil {
		m.log.Error("the journal cannot be closed", "error", err)
	}
	m.mu.Lock()
	c := *r
	m.last = &c
	m.mu.Unlock()
	m.tell(r)
}

// revive starts the old version again after a stop that led nowhere. The state is unchanged.
func (m *Manager) revive(ctx context.Context, r *Record, why string) {
	if ctx.Err() != nil {
		return
	}
	if err := m.container.Up(ctx, r.OldImage); err != nil {
		why += "; the server could not be started again: " + err.Error()
	}
	m.close(ctx, r, false, why)
}

// close gives the limit back and ends the operation. It is only for a server whose files are whole: untouched, or proven by a
// healthy version. So the rollback copy can go.
func (m *Manager) close(ctx context.Context, r *Record, ok bool, detail string) {
	if ctx.Err() != nil {
		return // the agent is stopping: the next start goes on from the journal
	}
	r.OK = ok
	if err := m.step(r, Restoring, detail); err != nil {
		m.log.Error("the journal cannot be written", "error", err)
	}
	brief, cancel := context.WithTimeout(ctx, m.times.Start)
	given := m.giveLimitBack(brief, r)
	cancel()
	if ctx.Err() != nil {
		return
	}
	if !given {
		m.log.Warn("the server does not answer; its sign-in limit goes back when it does", "limit", r.Limit)
	}
	if err := m.state.DropSnapshot(); err != nil {
		m.log.Warn("the rollback copy stays", "error", err)
	}
	m.finish(r)
}

// KeepLimit gives back the limit of an operation that ended while the server did not answer. After a failed rollback it first
// waits until the server is repaired. It runs until ctx ends.
func (m *Manager) KeepLimit(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(6 * m.times.Retry):
		}
		if m.Broken() && !m.Busy() {
			m.checkRepair(ctx)
		}
		m.keeping.Lock()
		if current, last := m.Status(); current == nil && !m.Busy() && !m.Broken() && last != nil && last.LimitSaved && m.limitBack(ctx, last, m.files.last) == nil {
			last.LimitSaved, last.LimitForce = false, false
			if err := m.files.save(m.files.last, last); err != nil {
				m.log.Error("the last operation's record cannot be written", "error", err)
			}
			m.mu.Lock()
			m.last = last
			m.mu.Unlock()
			m.log.Info("the sign-in limit is back", "limit", last.Limit)
		}
		m.keeping.Unlock()
	}
}

// limitBack tries once to give the limit back. A limit that someone else set meanwhile stays. file is where r is kept.
func (m *Manager) limitBack(ctx context.Context, r *Record, file string) error {
	now, err := m.server.Login(ctx)
	if err != nil {
		return err
	}
	if now.Limit != blockLimit && !r.LimitForce || now.Limit == r.Limit && !r.LimitForce {
		return nil
	}
	after, err := m.server.SetLogin(ctx, r.Limit)
	if err != nil {
		if strings.HasPrefix(err.Error(), notKept) && !r.LimitForce {
			r.LimitForce = true
			if serr := m.files.save(file, r); serr != nil {
				m.log.Error("the journal cannot be written", "error", serr)
			}
		}
		return err
	}
	if after.Limit != r.Limit {
		return fmt.Errorf("the server says the limit is %d, not %d", after.Limit, r.Limit)
	}
	return nil
}

// giveLimitBack tries until it works or ctx ends.
func (m *Manager) giveLimitBack(ctx context.Context, r *Record) bool {
	for try := 0; r.LimitSaved; try++ {
		err := m.limitBack(ctx, r, m.files.journal)
		if err == nil {
			r.LimitSaved, r.LimitForce = false, false
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		if try%12 == 0 {
			m.log.Warn("the sign-in limit is not back yet", "limit", r.Limit, "error", err)
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(m.times.Retry):
		}
	}
	return true
}

// healthy waits until the server answers from the wanted image, and then goes on answering without a restart: its own
// supervisor starts a server that crashes again, so one answer proves little.
func (m *Manager) healthy(ctx context.Context, ref string) error {
	limit := time.Now().Add(m.times.Start)
	started, since := "", time.Time{}
	last := errors.New("it did not answer")
	for restarts := 0; ; {
		st, err := m.container.Inspect(ctx)
		if err == nil && st.Image == ref && st.Restarts >= 3 {
			return errors.New("it ends right after each start")
		}
		if err == nil && (!st.Running || st.Image != ref) {
			err = errors.New("the container does not run the wanted version")
		}
		var info openwatch.Info
		if err == nil {
			info, err = m.server.Info(ctx)
		}
		switch {
		case err != nil:
			last, since = err, time.Time{}
		case started != "" && info.Started != started:
			if restarts++; restarts > 1 {
				return errors.New("it restarts over and over")
			}
			started, since = info.Started, time.Now()
		case since.IsZero():
			started, since = info.Started, time.Now()
		case time.Since(since) >= m.times.Steady:
			return nil
		}
		if time.Now().After(limit) && since.IsZero() {
			return fmt.Errorf("no healthy answer within %s: %w", m.times.Start, last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(m.times.Poll):
		}
	}
}

// resume goes on from where a dead agent stopped.
func (m *Manager) resume(ctx context.Context, r *Record) {
	const why = "the agent was interrupted"
	if r.FromCopy && (r.Phase == Preparing || r.Phase == Stopping) {
		m.abandon(ctx, r, why+" before the rollback copy was back; nothing was started")
		return
	}
	switch r.Phase {
	case Preparing, Draining, Restoring:
		// The machine may be a new one with the old volume, and then nothing runs yet.
		m.firstStart(ctx)
	}
	switch r.Phase {
	case Preparing, Draining:
		m.close(ctx, r, false, why+" before the server was touched")
	case Stopping:
		if r.Kind == Restart {
			m.bringUp(ctx, r)
			return
		}
		m.revive(ctx, r, why+" while the server stopped; the old version runs")
	case Swapping:
		// The new version may run and be fine: look at it before going back.
		m.bringUp(ctx, r)
	case RollingBack:
		m.rollback(ctx, r, r.Detail)
	case Restoring:
		m.close(ctx, r, r.OK, r.Detail)
	default:
		m.close(ctx, r, false, why)
	}
}

// EnsureStarted starts the configured version when there is no container at all, as on a new machine. After that docker
// itself starts it at each boot. Call it after Recover; it returns when the server has a container.
func (m *Manager) EnsureStarted(ctx context.Context) {
	for ctx.Err() == nil {
		m.Wait() // an interrupted operation starts the server itself
		if m.Broken() {
			m.log.Error("nothing is started: " + errBroken.Error())
			return
		}
		if st, err := m.container.Inspect(ctx); err == nil && st.ID != "" {
			return
		}
		r := &Record{ID: rand.Text()[:16], Kind: FirstStart, Actor: "agent", Phase: Preparing, Began: time.Now().UTC()}
		if m.begin(r) {
			try, stop := context.WithCancel(ctx)
			m.mu.Lock()
			m.first = stop
			m.mu.Unlock()
			m.firstStart(try)
			stop()
			m.end()
		}
		// Again when an operation took its place, and that one left no container.
		select {
		case <-ctx.Done():
		case <-time.After(m.times.Retry):
		}
	}
}

// firstStart tries until a container is there: the network, the registry or the pack may come later than the agent.
func (m *Manager) firstStart(ctx context.Context) {
	for {
		st, err := m.container.Inspect(ctx)
		if err == nil && st.Running {
			return
		}
		if err == nil {
			var ref string
			if ref, err = m.container.Configured(); err == nil {
				err = m.container.Up(ctx, ref)
			}
		}
		if err == nil || ctx.Err() != nil {
			return
		}
		m.log.Error("the server could not be started; trying again", "error", err)
		m.mu.Lock()
		if m.current != nil {
			c := *m.current
			c.Detail = "the server could not be started, trying again: " + err.Error()
			m.current = &c
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(6 * m.times.Retry):
		}
	}
}
