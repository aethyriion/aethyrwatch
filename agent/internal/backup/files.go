// Package backup copies the game server's state: encrypted for the bucket, plain for a rollback on this machine.
package backup

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
)

// skipped are paths under /config that no copy holds: what the server makes again, what is game data and must not leave the
// machine, the replays and logs, and the token of the running server.
var skipped = []string{"local/cache", "local/collision", "local/replays", "local/client_profile.json", "local/admin.json", "logs"}

// notOffSite is left out of the encrypted backups too, but is in the copy for a rollback: the live sessions with their keys, and
// the addresses the accounts signed in from in the last 7 days. After a restore the players sign in again.
const notOffSite = "local/signon_sessions.json"

func skip(name string, also []string) bool {
	for _, s := range slices.Concat(skipped, also) {
		if name == s || strings.HasPrefix(name, s+"/") {
			return true
		}
	}
	return false
}

// maxFile is the largest file a copy takes. The server's own are far smaller. A larger one is left out and reported: if it ended the
// copy, a server in other hands could stop every backup and every update with one file.
const maxFile = 256 << 20

// writeTar writes the state under dir. The folder belongs to the game server's user, and the agent is root, so nothing outside
// dir is ever read: os.Root refuses links that lead out, and only regular files are taken.
func writeTar(dir string, w io.Writer, large func(name string, size int64), also ...string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tw := tar.NewWriter(w)
	files := 0
	err = fs.WalkDir(root.FS(), ".", func(name string, e fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist): // the server replaced it meanwhile
			return nil
		case err != nil:
			return err
		case name == ".":
			return nil
		case skip(name, also):
			if e.IsDir() {
				return fs.SkipDir
			}
			return nil
		case e.IsDir():
			info, err := e.Info()
			if err != nil {
				return ignoreMissing(err)
			}
			return tw.WriteHeader(header(name+"/", info, tar.TypeDir, 0))
		case !e.Type().IsRegular(), leftover(name):
			return nil
		}
		f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return ignoreMissing(err)
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		if info.Size() > maxFile {
			large(name, info.Size())
			return nil
		}
		if err := tw.WriteHeader(header(name, info, tar.TypeReg, info.Size())); err != nil {
			return err
		}
		files++
		// As long as the header says: what is added to a log meanwhile is in the next copy. The server replaces its other files
		// whole, so the one that is open here stays as it was.
		if _, err := io.CopyN(tw, f, info.Size()); err != nil {
			return fmt.Errorf("%s changed while it was read: %w", name, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if files == 0 {
		return errors.New("there is no state to copy: is the volume mounted?")
	}
	return tw.Close()
}

func ignoreMissing(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func header(name string, info fs.FileInfo, kind byte, size int64) *tar.Header {
	h := &tar.Header{Name: name, Typeflag: kind, Size: size, Mode: int64(info.Mode().Perm()), ModTime: info.ModTime()}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		h.Uid, h.Gid = int(st.Uid), int(st.Gid)
	}
	return h
}

// readTar puts the state in r back under dir: the files that are there now go first, except the skipped ones. It may run again
// after a crash. The server must not run.
func readTar(dir string, r io.Reader) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	err = fs.WalkDir(root.FS(), ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if skip(name, nil) {
			if e.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if e.IsDir() {
			return nil
		}
		if info, err := root.Lstat(name); err == nil && info.Mode().IsRegular() && info.Size() > maxFile {
			return nil // the copy does not have it, so it stays as it is
		}
		return ignoreMissing(root.Remove(name))
	})
	if err != nil {
		return err
	}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(h.Name)
		mode := os.FileMode(h.Mode) & 0o777
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.Mkdir(name, mode); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
		case tar.TypeReg:
			f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, tr)
			if err == nil {
				err = f.Sync()
			}
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s has an unknown type", h.Name)
		}
		if os.Geteuid() == 0 {
			if err := root.Lchown(name, h.Uid, h.Gid); err != nil {
				return err
			}
		}
	}
}
