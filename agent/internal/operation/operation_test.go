package operation

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aethyriion/aethyrwatch/agent/internal/host"
	"github.com/aethyriion/aethyrwatch/agent/internal/openwatch"
)

const (
	oldRef = "repo@sha256:old"
	newRef = "repo@sha256:new"
)

// world is a game server with its admin surface on a real loopback port, its container and its files. It outlives the agent.
type world struct {
	t   *testing.T
	dir string // holds admin.json

	mu        sync.Mutex
	image     string // the configured one
	running   bool
	started   int
	limit     int
	occupied  int // matches with players
	state     string
	snapshot  string
	bad       map[string]string // image -> how it is broken: "down" or "loop"
	limits    []int             // each login.set
	notices   []string
	calls     []string // container and state steps, in order
	token     string
	noPersist int // this many login.set answers say that the limit is not kept

	hang   string        // the step at which the agent dies: it never returns
	hung   chan struct{} // closed when that happens
	failAt string        // the step that fails

	notBelow string // the image that the last pull had to be no older than

	noContainer bool // a new machine: there is no container until the first start
}

func newWorld(t *testing.T, limit int) *world {
	w := &world{t: t, dir: t.TempDir(), image: oldRef, limit: limit, state: "v1", bad: map[string]string{}, hung: make(chan struct{})}
	w.start()
	return w
}

// start gives the server a new port and token, as each real start does.
func (w *world) start() {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		w.t.Fatal(err)
	}
	w.started++
	w.running = true
	w.token = "token" + strconv.Itoa(w.started)
	raw, _ := json.Marshal(map[string]string{"address": l.Addr().String(), "token": w.token})
	if err := os.WriteFile(filepath.Join(w.dir, "admin.json"), raw, 0o600); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { l.Close() })
	go func(token string) {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			w.answer(c, token)
		}
	}(w.token)
}

func (w *world) answer(c net.Conn, token string) {
	defer c.Close()
	var req struct {
		Token, Act string
		Args       map[string]string
	}
	if json.NewDecoder(c).Decode(&req) != nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	reply := func(v any) { _ = json.NewEncoder(c).Encode(map[string]any{"ok": true, "result": v}) }
	fail := func(s string) { _ = json.NewEncoder(c).Encode(map[string]any{"ok": false, "error": s}) }
	if !w.running || token != w.token || w.bad[w.image] == "down" {
		return
	}
	if req.Token != token {
		fail("refused")
		return
	}
	switch req.Act {
	case "server.info":
		if w.bad[w.image] == "loop" {
			w.started++
		}
		reply(map[string]any{"started": strconv.Itoa(w.started)})
	case "login":
		reply(map[string]int{"limit": w.limit})
	case "login.set":
		w.limit, _ = strconv.Atoi(req.Args["limit"])
		w.limits = append(w.limits, w.limit)
		if w.noPersist > 0 && w.limit != blockLimit {
			w.noPersist--
			fail("set, but not kept for the next start: disk full")
			return
		}
		reply(map[string]int{"limit": w.limit})
	case "matches":
		list := []any{map[string]any{"players": []any{}}} // an empty match never counts
		for range w.occupied {
			list = append(list, map[string]any{"players": []any{map[string]string{"account": "Alpha"}}})
		}
		reply(map[string]any{"matches": list})
	case "notice.all":
		w.notices = append(w.notices, req.Args["text"])
		reply(map[string]int{"players": 1})
	default:
		fail("no such act")
	}
}

// at notes a step, and dies or fails there when the test wants that.
func (w *world) at(step string) error {
	w.mu.Lock()
	w.calls = append(w.calls, step)
	hang, fail := w.hang == step, w.failAt == step
	if hang {
		w.hang = ""
	}
	w.mu.Unlock()
	if hang {
		close(w.hung)
		select {} // as after kill -9: nothing of this agent runs on
	}
	if fail {
		return errors.New(step + " failed")
	}
	return nil
}

func (w *world) Ref(d string) (string, error) { return "repo@sha256:" + d, nil }
func (w *world) Configured() (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.image, nil
}
func (w *world) Pull(_ context.Context, ref, notBelow string) error {
	w.mu.Lock()
	w.notBelow = notBelow
	w.mu.Unlock()
	return w.at("pull")
}
func (w *world) Up(_ context.Context, ref string) error {
	w.mu.Lock()
	if w.state == "half" {
		w.t.Errorf("%s was started on half-restored files", ref)
	}
	if !w.running || w.image != ref {
		w.image = ref
		if ref == newRef {
			w.state = "v2" // the new version changes the files at its start
		}
		w.start()
	}
	w.mu.Unlock()
	return w.at("up " + ref)
}
func (w *world) Stop(context.Context) error {
	w.mu.Lock()
	w.running = false
	w.mu.Unlock()
	return w.at("stop")
}
func (w *world) Inspect(context.Context) (host.State, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.noContainer && !w.running {
		return host.State{}, nil
	}
	return host.State{Image: w.image, ID: "c" + strconv.Itoa(w.started), Running: w.running}, nil
}
func (w *world) Backup(context.Context) error { return w.at("backup") }
func (w *world) Snapshot() error {
	w.mu.Lock()
	w.snapshot = w.state
	w.mu.Unlock()
	return w.at("snapshot")
}
func (w *world) Restore() error {
	w.mu.Lock()
	if w.running {
		w.t.Error("the state was put back under a running server")
	}
	if w.snapshot == "" {
		w.t.Error("there is no copy to put back")
	}
	w.state = "half"
	w.mu.Unlock()
	if err := w.at("restore"); err != nil {
		return err
	}
	w.mu.Lock()
	w.state = w.snapshot
	w.mu.Unlock()
	return nil
}
func (w *world) DropSnapshot() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.snapshot = ""
	return nil
}

var quick = Times{Drain: 400 * time.Millisecond, Poll: 5 * time.Millisecond, Start: 250 * time.Millisecond, Steady: 30 * time.Millisecond, Retry: 5 * time.Millisecond}

// agent starts an agent on the journal in dir, as systemd does after a crash.
func agent(t *testing.T, w *world, dir string) *Manager {
	t.Helper()
	m := New(dir, &openwatch.Client{Dir: w.dir, UID: os.Getuid()}, w, w, quick, slog.New(slog.NewTextHandler(io.Discard, nil)), func(Record) {})
	if err := m.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	return m
}

func (w *world) expect(m *Manager, image, state string, limit int, ok bool) {
	w.t.Helper()
	m.Wait()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.image != image || w.state != state || !w.running {
		w.t.Errorf("runs %s with state %s, running %v; want %s with %s", w.image, w.state, w.running, image, state)
	}
	if w.limit != limit {
		w.t.Errorf("the sign-in limit is %d, want %d (set to %v)", w.limit, limit, w.limits)
	}
	current, last := m.Status()
	if current != nil || last == nil || last.OK != ok || last.Phase != Finished {
		w.t.Errorf("the operation ended as %+v, running %+v; want ok=%v", last, current, ok)
	}
	if j, err := m.files.load(m.files.journal); err != nil || j != nil {
		w.t.Errorf("the journal still holds %+v, %v", j, err)
	}
}

func TestUpdate(t *testing.T) {
	w := newWorld(t, 150)
	w.occupied = 2
	m := agent(t, w, t.TempDir())
	if _, err := m.Start(t.Context(), Update, "new", "mira", false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(t.Context(), Restart, "", "mira", true); !errors.Is(err, ErrBusy) {
		t.Errorf("a second operation: %v", err)
	}
	w.mu.Lock()
	for end := time.Now().Add(5 * time.Second); (w.limit != blockLimit || len(w.notices) == 0) && time.Now().Before(end); w.mu.Lock() {
		w.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	if w.limit != blockLimit || w.image != oldRef || len(w.notices) == 0 {
		t.Errorf("while matches run: limit %d, image %s, notices %v", w.limit, w.image, w.notices)
	}
	w.occupied = 0
	w.mu.Unlock()
	w.expect(m, newRef, "v2", 150, true)
	want := []string{"pull", "backup", "stop", "snapshot", "up " + newRef}
	if !slices.Equal(w.calls, want) {
		t.Errorf("the steps were %v, want %v", w.calls, want)
	}
}

func TestNoLimitComesBackAsNoLimit(t *testing.T) {
	w := newWorld(t, 0)
	m := agent(t, w, t.TempDir())
	if _, err := m.Start(t.Context(), Update, "new", "s", false); err != nil {
		t.Fatal(err)
	}
	w.expect(m, newRef, "v2", 0, true)
	if !slices.Equal(w.limits, []int{blockLimit, 0}) {
		t.Errorf("the limit went %v", w.limits)
	}
}

func TestDrainEndsWithItsTime(t *testing.T) {
	w := newWorld(t, 10)
	w.occupied = 1
	m := agent(t, w, t.TempDir())
	began := time.Now()
	if _, err := m.Start(t.Context(), Update, "new", "s", false); err != nil {
		t.Fatal(err)
	}
	w.expect(m, newRef, "v2", 10, true)
	if d := time.Since(began); d < quick.Drain {
		t.Errorf("waited %s only", d)
	}
	if len(w.notices) < 3 {
		t.Errorf("the notices were %v", w.notices)
	}
}

func TestBadVersionsRollBack(t *testing.T) {
	for _, how := range []string{"down", "loop"} {
		t.Run(how, func(t *testing.T) {
			w := newWorld(t, 150)
			w.bad[newRef] = how
			m := agent(t, w, t.TempDir())
			if _, err := m.Start(t.Context(), Update, "new", "s", false); err != nil {
				t.Fatal(err)
			}
			w.expect(m, oldRef, "v1", 150, false)
			if _, last := m.Status(); !strings.HasPrefix(last.Detail, "rolled back") {
				t.Errorf("detail: %s", last.Detail)
			}
		})
	}
}

func TestFailedStepsLeaveTheOldVersion(t *testing.T) {
	for _, step := range []string{"pull", "backup", "stop", "snapshot", "up " + newRef} {
		t.Run(step, func(t *testing.T) {
			w := newWorld(t, 150)
			w.failAt = step
			m := agent(t, w, t.TempDir())
			if _, err := m.Start(t.Context(), Update, "new", "s", false); err != nil {
				t.Fatal(err)
			}
			w.expect(m, oldRef, "v1", 150, false)
			if (step == "pull" || step == "backup") && (w.started != 1 || len(w.limits) > 0) {
				t.Error("the server was touched")
			}
		})
	}
}

// The agent dies at each step; the next start must leave a running server, its accounts and the operator's limit.
func TestCrashMidway(t *testing.T) {
	for _, c := range []struct {
		step, image, state string
		ok                 bool
	}{
		{"pull", oldRef, "v1", false},
		{"backup", oldRef, "v1", false},
		{"stop", oldRef, "v1", false},
		{"snapshot", oldRef, "v1", false},
		{"up " + newRef, newRef, "v2", true}, // it is healthy, so it stays
	} {
		t.Run(c.step, func(t *testing.T) {
			w, dir := newWorld(t, 150), t.TempDir()
			w.hang = c.step
			if _, err := agent(t, w, dir).Start(t.Context(), Update, "new", "s", false); err != nil {
				t.Fatal(err)
			}
			<-w.hung
			w.expect(agent(t, w, dir), c.image, c.state, 150, c.ok)
		})
	}
}

func TestCrashWhileWaitingForMatches(t *testing.T) {
	w, dir := newWorld(t, 150), t.TempDir()
	w.occupied = 1
	ctx, kill := context.WithCancel(t.Context())
	first := agent(t, w, dir)
	if _, err := first.Start(ctx, Update, "new", "s", false); err != nil {
		t.Fatal(err)
	}
	for blocked := false; !blocked; time.Sleep(time.Millisecond) {
		w.mu.Lock()
		blocked = w.limit == blockLimit
		w.mu.Unlock()
	}
	kill()
	first.Wait()
	w.mu.Lock()
	if w.limit != blockLimit {
		t.Fatal("the dying agent gave the limit back itself; this test wants the next one to")
	}
	w.mu.Unlock()
	w.expect(agent(t, w, dir), oldRef, "v1", 150, false)
}

func TestCrashDuringRollback(t *testing.T) {
	for _, step := range []string{"restore", "up " + oldRef} {
		t.Run(step, func(t *testing.T) {
			w, dir := newWorld(t, 150), t.TempDir()
			w.bad[newRef], w.hang = "down", step
			if _, err := agent(t, w, dir).Start(t.Context(), Update, "new", "s", false); err != nil {
				t.Fatal(err)
			}
			<-w.hung
			w.expect(agent(t, w, dir), oldRef, "v1", 150, false)
		})
	}
}

// The server gives no answer when the agent comes back: the limit must wait for it, not be forgotten.
func TestLimitWaitsForTheServer(t *testing.T) {
	w, dir := newWorld(t, blockLimit), t.TempDir()
	w.bad[oldRef] = "down"
	r := &Record{ID: "x", Kind: Restart, Phase: Restoring, OldImage: oldRef, NewImage: oldRef, LimitSaved: true, Limit: 150, OK: true}
	f := files{journal: filepath.Join(dir, "operation.json")}
	if err := f.save(f.journal, r); err != nil {
		t.Fatal(err)
	}
	m := agent(t, w, dir)
	time.Sleep(50 * time.Millisecond)
	if !m.Busy() {
		t.Fatal("the agent gave up")
	}
	w.mu.Lock()
	delete(w.bad, oldRef)
	w.mu.Unlock()
	w.expect(m, oldRef, "v1", 150, true)
}

// The machine was replaced in the middle of an operation: the volume has the journal, but no container runs.
func TestNewMachineWithAnOldJournal(t *testing.T) {
	for _, phase := range []Phase{Preparing, Draining, Stopping, Swapping, Restoring} {
		t.Run(string(phase), func(t *testing.T) {
			w, dir := newWorld(t, blockLimit), t.TempDir()
			w.running, w.snapshot = false, "v1"
			r := &Record{ID: "x", Kind: Update, Phase: phase, OldImage: oldRef, NewImage: newRef, LimitSaved: true, Limit: 150}
			f := files{journal: filepath.Join(dir, "operation.json")}
			if err := f.save(f.journal, r); err != nil {
				t.Fatal(err)
			}
			if phase == Swapping {
				w.expect(agent(t, w, dir), newRef, "v2", 150, true)
			} else {
				w.expect(agent(t, w, dir), oldRef, "v1", 150, false)
			}
		})
	}
}

func TestLimitIsSetAgainWhenItWasNotKept(t *testing.T) {
	w := newWorld(t, 150)
	w.noPersist = 2
	m := agent(t, w, t.TempDir())
	if _, err := m.Start(t.Context(), Restart, "", "s", false); err != nil {
		t.Fatal(err)
	}
	w.expect(m, oldRef, "v1", 150, true)
	if !slices.Equal(w.limits, []int{blockLimit, 150, 150, 150}) {
		t.Errorf("the limit went %v", w.limits)
	}
}

func TestSomeoneElsesLimitStays(t *testing.T) {
	w := newWorld(t, 150)
	w.occupied = 1
	m := agent(t, w, t.TempDir())
	if _, err := m.Start(t.Context(), Restart, "", "s", false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	w.mu.Lock()
	w.limit, w.occupied = 80, 0
	w.mu.Unlock()
	w.expect(m, oldRef, "v1", 80, true)
}

func TestCancel(t *testing.T) {
	w := newWorld(t, 150)
	w.occupied = 1
	m := agent(t, w, t.TempDir())
	if m.Cancel() == nil {
		t.Error("cancelled nothing")
	}
	if _, err := m.Start(t.Context(), Update, "new", "s", false); err != nil {
		t.Fatal(err)
	}
	for m.Cancel() != nil {
		time.Sleep(time.Millisecond)
	}
	w.expect(m, oldRef, "v1", 150, false)
	if w.started != 1 {
		t.Error("the server was restarted")
	}
}

func TestUpdateCuresADeadServer(t *testing.T) {
	w := newWorld(t, 0)
	w.bad[oldRef] = "down"
	w.mu.Lock()
	w.running = false
	_ = os.Remove(filepath.Join(w.dir, "admin.json"))
	w.mu.Unlock()
	m := agent(t, w, t.TempDir())
	if _, err := m.Start(t.Context(), Update, "new", "s", false); err != nil {
		t.Fatal(err)
	}
	w.expect(m, newRef, "v2", 0, true)
}

func TestUnreadableJournalBlocksOperations(t *testing.T) {
	w, dir := newWorld(t, 150), t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "operation.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := New(dir, &openwatch.Client{Dir: w.dir, UID: -1}, w, w, quick, slog.New(slog.NewTextHandler(io.Discard, nil)), func(Record) {})
	if m.Recover(t.Context()) == nil {
		t.Error("the journal passed")
	}
	if _, err := m.Start(t.Context(), Restart, "", "s", true); err == nil {
		t.Error("an operation would overwrite the journal")
	}
}

// An image whose data pack does not fit fails in Pull: nobody is held back, warned or thrown out for it.
func TestAPackThatDoesNotFitTouchesNobody(t *testing.T) {
	w := newWorld(t, 150)
	w.failAt, w.occupied = "pull", 3
	m := agent(t, w, t.TempDir())
	if _, err := m.Start(t.Context(), Update, "new", "x", false); err != nil {
		t.Fatal(err)
	}
	m.Wait()
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.limits) != 0 || len(w.notices) != 0 || !slices.Equal(w.calls, []string{"pull"}) || !w.running {
		t.Errorf("limits %v, notices %v, calls %v", w.limits, w.notices, w.calls)
	}
}

func TestFirstStartRetries(t *testing.T) {
	w := newWorld(t, 0)
	w.running, w.noContainer, w.failAt = false, true, "up "+oldRef
	m := agent(t, w, t.TempDir())
	go func() {
		time.Sleep(50 * time.Millisecond)
		w.mu.Lock()
		w.failAt = ""
		w.mu.Unlock()
	}()
	m.EnsureStarted(t.Context())
	if st, _ := w.Inspect(t.Context()); !st.Running || m.Busy() {
		t.Error("the server does not run")
	}
	n := len(w.calls)
	m.EnsureStarted(t.Context())
	if len(w.calls) != n {
		t.Error("a server that has a container was started again")
	}
}

// broken checks what a failed rollback must leave: an operation that is over, nothing running, the copy and the limit.
func (w *world) broken(m *Manager) {
	w.t.Helper()
	m.Wait()
	current, last := m.Status()
	if current != nil || last == nil || last.OK || !last.RollbackFailed || !last.LimitSaved || last.Limit != 150 {
		w.t.Errorf("the operation ended as %+v, running %+v", last, current)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.running || w.snapshot != "v1" {
		w.t.Errorf("running %v, copy %q; want nothing running and the copy", w.running, w.snapshot)
	}
}

// An update whose new version is broken, and whose rollback cannot put the files back.
func failedRollback(t *testing.T) (*world, string, *Manager) {
	w, dir := newWorld(t, 150), t.TempDir()
	w.bad[newRef], w.failAt = "down", "restore"
	m := agent(t, w, dir)
	if _, err := m.Start(t.Context(), Update, "new", "s", false); err != nil {
		t.Fatal(err)
	}
	w.broken(m)
	return w, dir, m
}

func (w *world) fix() { w.mu.Lock(); w.failAt = ""; w.mu.Unlock() }

func TestAFailedRollbackEnds(t *testing.T) {
	w, dir, m := failedRollback(t)
	if _, err := m.Start(t.Context(), Restart, "", "s", true); err == nil {
		t.Error("a restart would start the damaged files")
	}
	// Nothing starts by itself: not now, not after the agent's next start, and not on a new machine.
	w.noContainer = true
	before := len(w.calls)
	m = agent(t, w, dir)
	m.EnsureStarted(t.Context())
	w.broken(m)
	if len(w.calls) != before {
		t.Errorf("these ran: %v", w.calls[before:])
	}

	// A version that fails at each step leaves everything for the next try.
	for _, step := range []string{"pull", "stop", "restore"} {
		w.mu.Lock()
		w.failAt = step
		w.mu.Unlock()
		if _, err := m.Start(t.Context(), Update, "fixed", "s", false); err != nil {
			t.Fatal(err)
		}
		w.broken(m)
	}
	// A bad one goes back to the OLD version, which now works.
	w.fix()
	if _, err := m.Start(t.Context(), Update, "new", "s", false); err != nil {
		t.Fatal(err)
	}
	w.expect(m, oldRef, "v1", 150, false)
	if m.Broken() {
		t.Error("still broken after a healthy rollback")
	}
}

func TestAFixedVersionCuresAFailedRollback(t *testing.T) {
	w, _, m := failedRollback(t)
	w.fix()
	before := len(w.calls)
	if _, err := m.Start(t.Context(), Update, "fixed", "s", false); err != nil {
		t.Fatal(err)
	}
	w.expect(m, "repo@sha256:fixed", "v1", 150, true)
	want := []string{"pull", "stop", "restore", "up repo@sha256:fixed"} // no backup of damaged files, and no new copy over the good one
	if !slices.Equal(w.calls[before:], want) || w.snapshot != "" {
		t.Errorf("the steps were %v, want %v; copy %q", w.calls[before:], want, w.snapshot)
	}
	if w.notBelow != oldRef {
		t.Errorf("the fixed version could be older than %q", w.notBelow)
	}
}

// The status names the version that the copy is from, and that one may be installed although it is older.
func TestBackToThePreviousVersion(t *testing.T) {
	w, dir, m := failedRollback(t)
	if _, err := m.Start(t.Context(), Update, "fixed", "s", false); err != nil { // one more that fails
		t.Fatal(err)
	}
	w.broken(m)
	w.fix()
	m = agent(t, w, dir)
	_, last := m.Status()
	if last.OldImage != oldRef {
		t.Fatalf("the previous version is %q", last.OldImage)
	}
	w.notBelow = "x"
	if _, err := m.Start(t.Context(), Update, "old", "s", false); err != nil {
		t.Fatal(err)
	}
	w.expect(m, oldRef, "v1", 150, true)
	if w.notBelow != "" {
		t.Errorf("the previous version had to be no older than %q", w.notBelow)
	}
}

// The agent dies in the update that follows a failed rollback.
func TestCrashWhileCuringAFailedRollback(t *testing.T) {
	for _, step := range []string{"pull", "stop", "restore", "up repo@sha256:fixed"} {
		t.Run(step, func(t *testing.T) {
			w, dir, m := failedRollback(t)
			w.fix()
			w.mu.Lock()
			w.hang = step
			w.mu.Unlock()
			if _, err := m.Start(t.Context(), Update, "fixed", "s", false); err != nil {
				t.Fatal(err)
			}
			<-w.hung
			m = agent(t, w, dir)
			m.EnsureStarted(t.Context())
			if !strings.HasPrefix(step, "up") {
				w.broken(m)
				if _, err := m.Start(t.Context(), Update, "fixed", "s", false); err != nil {
					t.Fatal(err)
				}
			}
			w.expect(m, "repo@sha256:fixed", "v1", 150, true)
		})
	}
}

// It died between writing the last record and deleting the journal: the rollback is not run a second time.
func TestCrashAtTheEndOfAFailedRollback(t *testing.T) {
	w, dir, m := failedRollback(t)
	_, last := m.Status()
	last.Phase = RollingBack
	if err := m.files.save(m.files.journal, last); err != nil {
		t.Fatal(err)
	}
	before := len(w.calls)
	w.broken(agent(t, w, dir))
	if len(w.calls) != before {
		t.Errorf("these ran: %v", w.calls[before:])
	}
}

// A person repaired the files and started the server: from then on it is an ordinary server with its own state.
func TestARepairByHandCounts(t *testing.T) {
	w, dir, m := failedRollback(t)
	w.fix()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go m.KeepLimit(ctx)
	w.mu.Lock()
	w.image, w.state, w.limit, w.bad[oldRef] = oldRef, "repaired", blockLimit, "loop"
	w.start()
	w.mu.Unlock()
	// It answers, but starts over and over: that is no repair, whatever happens to the agent.
	time.Sleep(20 * quick.Steady)
	if !m.Broken() || w.snapshot != "v1" || len(w.limits) != 1 {
		t.Errorf("a server that crashes counts as repaired: copy %q, limits %v", w.snapshot, w.limits)
	}
	if !agent(t, w, dir).Broken() {
		t.Error("the agent's next start forgot that the rollback failed")
	}
	if _, err := m.Start(t.Context(), Restart, "", "s", true); err == nil {
		t.Error("a restart was taken, and its end would delete the copy")
	}
	w.mu.Lock()
	delete(w.bad, oldRef)
	w.mu.Unlock()
	for limit := 0; limit != 150; time.Sleep(time.Millisecond) {
		w.mu.Lock()
		limit = w.limit
		w.mu.Unlock()
	}
	if m.Broken() || agent(t, w, dir).Broken() {
		t.Error("still broken after the full check")
	}
	w.failAt = "up " + newRef
	if _, err := m.Start(t.Context(), Update, "new", "s", false); err != nil {
		t.Fatal(err)
	}
	w.expect(m, oldRef, "repaired", 150, false)
}

// A server that does not come back after a restart must not keep the operation open either.
func TestADeadServerDoesNotBlockTheNextUpdate(t *testing.T) {
	w := newWorld(t, 150)
	m := agent(t, w, t.TempDir())
	w.bad[oldRef] = "down"
	if _, err := m.Start(t.Context(), Restart, "", "s", true); err != nil {
		t.Fatal(err)
	}
	m.Wait()
	if _, err := m.Start(t.Context(), Update, "new", "s", false); err != nil {
		t.Fatal(err)
	}
	w.expect(m, newRef, "v2", 150, true)
}

// The configured version cannot start at all on a new machine. Another one may replace it.
func TestAnUpdateReplacesAFirstStart(t *testing.T) {
	w := newWorld(t, 150)
	w.running, w.noContainer, w.failAt = false, true, "up "+oldRef
	m := agent(t, w, t.TempDir())
	done := make(chan struct{})
	go func() { defer close(done); m.EnsureStarted(t.Context()) }()
	for !m.Busy() {
		time.Sleep(time.Millisecond)
	}
	if _, err := m.Start(t.Context(), Update, "new", "s", false); err != nil {
		t.Fatal(err)
	}
	w.expect(m, newRef, "v2", 150, true)
	<-done
}
