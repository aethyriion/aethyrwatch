// Package host runs the game server's container through the docker command. Every command line is fixed here: there is no
// shell, and nothing from the panel is part of one except a checked image digest and a checked account name.
package host

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// State is what docker says of the container.
type State struct {
	Image    string // as it was started: repository@sha256:...
	ID       string
	Running  bool
	Restarts int // how often docker started it again after it ended by itself
}

// Docker is the game server's container.
type Docker struct {
	Container   string // its name
	ComposeFile string
	ImageFile   string              // an env file with OPENWATCH_IMAGE=repository@sha256:... and OPENWATCH_PACK=<the pack's SHA-256>
	Repository  string              // the only repository an image may come from
	Packs       string              // a folder with one folder per data pack, named by the SHA-256 of its archive
	FetchPack   string              // the program that puts a pack there; its only argument is that SHA-256
	Keys        []ed25519.PublicKey // who may sign an image
	Verified    string              // a file with the images whose signature was good, one on each line
	Login       string              // a folder for docker's --config with a sign-in to the registry; it may be empty or missing
}

var digest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Ref makes the image reference of a digest.
func (d *Docker) Ref(sum string) (string, error) {
	if !digest.MatchString(sum) {
		return "", errors.New("the digest must be sha256: and 64 hex digits")
	}
	return d.Repository + "@" + sum, nil
}

func (d *Docker) checkRef(ref string) error {
	repo, sum, ok := strings.Cut(ref, "@")
	if !ok || repo != d.Repository || !digest.MatchString(sum) {
		return fmt.Errorf("the image %q is not a digest of %s", ref, d.Repository)
	}
	return nil
}

// Configured is the image the image file names, which is what docker starts next.
func (d *Docker) Configured() (string, error) {
	ref, _, err := d.configured()
	return ref, err
}

func (d *Docker) configured() (ref, pack string, err error) {
	raw, err := os.ReadFile(d.ImageFile)
	if err != nil {
		return "", "", err
	}
	for line := range strings.Lines(string(raw)) {
		switch key, value, _ := strings.Cut(strings.TrimSpace(line), "="); key {
		case "OPENWATCH_IMAGE":
			ref = value
		case "OPENWATCH_PACK":
			pack = value
		}
	}
	return ref, pack, d.checkRef(ref)
}

// Pull downloads an image and the data pack it needs, and refuses one whose pack does not fit. It also refuses a version below
// that of the image notBelow, or when either does not say its version; "" stands for no limit.
func (d *Docker) Pull(ctx context.Context, ref, notBelow string) error {
	if err := d.checkRef(ref); err != nil {
		return err
	}
	if notBelow != "" {
		if err := d.checkVersion(ctx, ref, notBelow); err != nil {
			return err
		}
	}
	_, err := d.ready(ctx, ref)
	return err
}

// Up makes ref the configured image and starts the container with it and the pack it needs.
func (d *Docker) Up(ctx context.Context, ref string) error {
	if err := d.checkRef(ref); err != nil {
		return err
	}
	pack, err := d.ready(ctx, ref)
	if err != nil {
		return err
	}
	if err := WriteFile(d.ImageFile, []byte("OPENWATCH_IMAGE="+ref+"\nOPENWATCH_PACK="+pack+"\n"), 0o600); err != nil {
		return err
	}
	// A compose that is killed while it replaces a container leaves a renamed one, and the next one then fails on the name. So
	// the old containers go first: all they hold is in the mounted folders.
	if st, err := d.Inspect(ctx); err != nil || !st.Running || st.Image != ref {
		out, err := run(ctx, 30*time.Second, nil, "container", "ls", "--all", "--quiet", "--filter", "name=^/([0-9a-f]+_)?"+d.Container+"$")
		if err != nil {
			return err
		}
		if ids := strings.Fields(string(out)); len(ids) > 0 {
			if _, err := run(ctx, 2*time.Minute, nil, append([]string{"container", "stop", "--time", "45"}, ids...)...); err != nil {
				return err
			}
			if _, err := run(ctx, time.Minute, nil, append([]string{"container", "rm"}, ids...)...); err != nil {
				return err
			}
		}
	}
	_, err = run(ctx, 5*time.Minute, nil, "compose", "--file", d.ComposeFile, "--env-file", d.ImageFile, "up", "--detach", "--no-build", "--quiet-pull")
	return err
}

// Stop ends the server and waits for it: it gets 45 s, more than its own 30 s for its matches. A missing container is fine.
func (d *Docker) Stop(ctx context.Context) error {
	st, err := d.Inspect(ctx)
	if err != nil || !st.Running {
		return err
	}
	_, err = run(ctx, 2*time.Minute, nil, "stop", "--time", "45", d.Container)
	return err
}

// Inspect reads the container's state. No container is an empty State, not an error.
func (d *Docker) Inspect(ctx context.Context) (State, error) {
	out, err := run(ctx, 30*time.Second, nil, "container", "ls", "--all", "--quiet", "--no-trunc", "--filter", "name=^/"+d.Container+"$")
	id := strings.TrimSpace(string(out))
	if err != nil || id == "" {
		return State{}, err
	}
	out, err = run(ctx, 30*time.Second, nil, "container", "inspect", "--format", "{{.Config.Image}} {{.Id}} {{.State.Running}} {{.RestartCount}}", id)
	if err != nil {
		if strings.Contains(err.Error(), "No such container") {
			return State{}, nil // it went between the two questions
		}
		return State{}, err
	}
	f := strings.Fields(string(out))
	if len(f) != 4 {
		return State{}, errors.New("docker inspect gave an unknown form")
	}
	restarts, err := strconv.Atoi(f[3])
	return State{Image: f[0], ID: f[1], Running: f[2] == "true", Restarts: restarts}, err
}

var (
	newName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{2,11}$`)
	oldName = regexp.MustCompile(`^[^\s\x00-\x1f-][^\x00-\x1f]{0,63}$`) // accounts from before the rule keep their names
)

// SetPassword makes an account, or changes its password, with the server's own command inside the container. The password goes
// through standard input: a command line is readable by every process of the machine. The server gets only a verifier.
func (d *Docker) SetPassword(ctx context.Context, name string, password []byte, create bool) error {
	command, rule := "password", oldName
	if create {
		command, rule = "create", newName
	}
	if !rule.MatchString(name) {
		return errors.New("the account name must be 3 to 12 letters and digits, a letter first")
	}
	if len(password) == 0 || len(password) > 1024 || bytes.ContainsAny(password, "\r\n\x00") {
		return errors.New("the password must be one line of 1 to 1024 bytes")
	}
	input := append(append(make([]byte, 0, len(password)+1), password...), '\n')
	defer clear(input)
	_, err := run(ctx, time.Minute, bytes.NewReader(input), "exec", "--interactive", d.Container,
		"/app/OpenWatchServer", "__docker-entry", "account", command, name, "--password-stdin")
	return err
}

// run runs docker. Its error holds docker's last words, never the arguments or the input.
func run(ctx context.Context, limit time.Duration, stdin io.Reader, args ...string) ([]byte, error) {
	out, err := command(ctx, limit, stdin, "docker", args...)
	if err != nil {
		return nil, fmt.Errorf("docker %s: %w", args[0], err)
	}
	return out, nil
}

func command(ctx context.Context, limit time.Duration, stdin io.Reader, program string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Stdin = stdin
	cmd.WaitDelay = 5 * time.Second
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		text := strings.TrimSpace(errs.String())
		if len(text) > 500 {
			text = text[len(text)-500:]
		}
		return nil, fmt.Errorf("%w: %s", err, text)
	}
	return out.Bytes(), nil
}

// WriteFile replaces a file so that a crash leaves the old one or the new one, never a half.
func WriteFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		if err = f.Chmod(mode); err == nil {
			err = f.Sync()
		}
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return SyncDir(filepath.Dir(path))
}

// Lock makes sure that only one agent works on dir. The lock ends with the process.
func Lock(dir string) error {
	f, err := os.OpenFile(filepath.Join(dir, "agent.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return fmt.Errorf("another agent works on %s: %w", dir, err)
	}
	locks = append(locks, f) // keep it open
	return nil
}

var locks []*os.File

// SyncDir makes a rename or a removal in dir survive a power cut.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
