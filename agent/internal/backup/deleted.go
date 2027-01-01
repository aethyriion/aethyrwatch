package backup

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"regexp"
	"time"
)

// The server does not erase the profile of a deleted account: it renames profiles/<name>.json to
// profiles/<name>.json.removed-<UTC time> (server/internal/accounts/registry.go, Remove), whoever deletes it: the panel, an
// admin in the game or the command line. These patterns never match a live account, whose file ends in .json: a name has no dot
// (ValidName there).
var (
	removedProfile = regexp.MustCompile(`^[^./]+\.json\.removed-(\d{8}T\d{6}Z)$`)
	// halfWritten is what a server that died while it saved a file leaves (server/internal/fileutil, WriteAtomic). It can hold
	// a profile, or the password verifiers.
	halfWritten = regexp.MustCompile(`^[^/]+\.json\.\d+\.tmp$`)
)

// halfWrittenAge is when such a file is surely nobody's any more: the server is done with one in a moment.
const halfWrittenAge = time.Hour

func isRemovedProfile(name string) bool {
	dir, file := path.Split(name)
	m := removedProfile.FindStringSubmatch(file)
	if dir != "profiles/" || m == nil {
		return false
	}
	_, err := time.Parse(stamp, m[1])
	return err == nil
}

// leftover is a file that no copy holds.
func leftover(name string) bool {
	return isRemovedProfile(name) || halfWritten.MatchString(path.Base(name))
}

// EraseDeleted erases what the server leaves of deleted accounts. The files themselves say what is to do, so after a crash the
// next call goes on. It says how many files it erased.
func (s *Store) EraseDeleted() (int, error) {
	// The folder is the game server's: os.Root never follows a link out of it.
	root, err := os.OpenRoot(s.Config)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	erased := 0
	var failed error
	for _, dir := range []string{"profiles", "local"} {
		entries, err := fs.ReadDir(root.FS(), dir)
		if err != nil {
			failed = errors.Join(failed, ignoreMissing(err))
			continue
		}
		for _, e := range entries {
			name := dir + "/" + e.Name()
			if !e.Type().IsRegular() || !leftover(name) {
				continue
			}
			if !isRemovedProfile(name) {
				info, err := e.Info()
				if err != nil || time.Since(info.ModTime()) < halfWrittenAge {
					continue
				}
			}
			switch err := root.Remove(name); {
			case err == nil:
				erased++
			case !errors.Is(err, fs.ErrNotExist):
				// The path has the account's name, which belongs in no log.
				var pe *fs.PathError
				if errors.As(err, &pe) {
					err = pe.Err
				}
				failed = errors.Join(failed, err)
			}
		}
	}
	return erased, failed
}
