package backup

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"filippo.io/age"

	"github.com/aethyriion/aethyrwatch/agent/internal/host"
)

// keepLocal is how many encrypted backups stay on the volume. The bucket keeps the rest.
const keepLocal = 7

const (
	suffix = ".tar.gz.age"
	stamp  = "20060102T150405Z"
	done   = ".uploaded" // an empty file beside a backup that is in the bucket
)

// Ticket is where the panel lets one backup be put: a presigned URL. The game server holds no key of the bucket, so someone who
// takes it over can neither read nor delete the backups.
type Ticket struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	// Stored is the SHA-256 of the file that has this name in the bucket already. Then there is no address.
	Stored string `json:"stored"`
}

// Uploader asks the panel for a ticket.
type Uploader interface {
	Ticket(ctx context.Context, f File) (Ticket, error)
}

// File is one encrypted backup.
type File struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	SHA256  string    `json:"sha256"`
	Created time.Time `json:"created"`
}

// Store makes and keeps backups.
type Store struct {
	Server     string // the server's name, part of the file names
	Config     string // the folder mounted as /config
	Dir        string // where the encrypted files go
	Rollback   string // the plain copy an update may go back to; readable by root alone
	Recipient  string // the age public key. The private one is not on this machine.
	UploadHost string // the host suffix an upload may go to
	HTTP       *http.Client
	Log        *slog.Logger // nil: nothing is reported

	mu sync.Mutex
}

// large reports a file that no copy takes.
func (s *Store) large(name string, size int64) {
	if s.Log != nil {
		s.Log.Error("a file is too large for the backup, which was made without it", "file", name, "bytes", size)
	}
}

// ParseRecipient reads one age public key, of the classic kind (age1...) or the post-quantum kind (age1pq1...), which
// age-keygen makes by default since 1.4.
func ParseRecipient(key string) (age.Recipient, error) {
	list, err := age.ParseRecipients(strings.NewReader(key))
	if err != nil || len(list) != 1 {
		return nil, errors.New("the backup key is not one age public key")
	}
	return list[0], nil
}

// Create writes one encrypted backup.
func (s *Store) Create() (File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	to, err := ParseRecipient(s.Recipient)
	if err != nil {
		return File{}, err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return File{}, err
	}
	f := s.unused(time.Now())
	tmp, err := os.CreateTemp(s.Dir, ".new-*")
	if err != nil {
		return File{}, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	hash := sha256.New()
	sealed, err := age.Encrypt(io.MultiWriter(tmp, hash), to)
	if err != nil {
		return File{}, err
	}
	zip := gzip.NewWriter(sealed)
	if err := writeTar(s.Config, zip, s.large, notOffSite); err != nil {
		return File{}, fmt.Errorf("copying the state: %w", err)
	}
	if err := errors.Join(zip.Close(), sealed.Close(), tmp.Sync()); err != nil {
		return File{}, err
	}
	info, err := tmp.Stat()
	if err != nil {
		return File{}, err
	}
	f.Size, f.SHA256 = info.Size(), hex.EncodeToString(hash.Sum(nil))
	// A link and not a rename: it fails when the name is taken, and never replaces a backup.
	if err := os.Link(tmp.Name(), filepath.Join(s.Dir, f.Name)); err != nil {
		return File{}, err
	}
	return f, errors.Join(host.SyncDir(s.Dir), s.prune())
}

// unused names a backup made now. The name counts in seconds, so a second one in the same second is named for the next free one.
func (s *Store) unused(now time.Time) File {
	for at := now.UTC().Truncate(time.Second); ; at = at.Add(time.Second) {
		f := File{Name: s.Server + "-" + at.Format(stamp) + suffix, Created: at}
		if _, err := os.Lstat(filepath.Join(s.Dir, f.Name)); errors.Is(err, os.ErrNotExist) {
			return f
		}
	}
}

// Upload puts one backup in the bucket. One that is there already, because the agent died before it could note it, counts as
// stored when it is the same file.
func (s *Store) Upload(ctx context.Context, f File, up Uploader) error {
	ticket, err := up.Ticket(ctx, f)
	if err != nil {
		return err
	}
	if ticket.Stored != "" {
		if f.SHA256 == "" || !strings.EqualFold(ticket.Stored, f.SHA256) {
			return errors.New("the bucket has another backup of that name, which stays as it is")
		}
		return s.note(f)
	}
	u, err := url.Parse(ticket.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || !strings.HasSuffix(u.Hostname(), "."+s.UploadHost) {
		return errors.New("the panel named an upload address that is not the backup store's")
	}
	file, err := os.Open(filepath.Join(s.Dir, f.Name))
	if err != nil {
		return err
	}
	defer file.Close()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, ticket.URL, file)
	if err != nil {
		return errors.New("the upload address is not valid")
	}
	req.ContentLength = f.Size
	for k, v := range ticket.Headers {
		req.Header.Set(k, v)
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		// The error of net/http quotes the address, and the signature in it is a secret.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("uploading the backup: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("uploading the backup: the store answered %s", resp.Status)
	}
	return s.note(f)
}

func (s *Store) note(f File) error {
	return host.WriteFile(filepath.Join(s.Dir, f.Name+done), nil, 0o600)
}

var fileName = regexp.MustCompile(`-(\d{8}T\d{6}Z)\.tar\.gz\.age$`)

// list gives the backups on the volume, the oldest first.
func (s *Store) list() ([]File, error) {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var files []File
	for _, e := range entries {
		m := fileName.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		at, perr := time.Parse(stamp, m[1])
		info, ierr := e.Info()
		if perr == nil && ierr == nil {
			files = append(files, File{Name: e.Name(), Size: info.Size(), Created: at})
		}
	}
	slices.SortFunc(files, func(a, b File) int { return a.Created.Compare(b.Created) })
	return files, err
}

func (s *Store) uploaded(f File) bool {
	_, err := os.Stat(filepath.Join(s.Dir, f.Name+done))
	return err == nil
}

// Newest gives the newest backup, and when the newest one that is in the bucket was made. A zero time means none.
func (s *Store) Newest() (made File, stored time.Time) {
	files, _ := s.list()
	for _, f := range files {
		made = f
		if s.uploaded(f) {
			stored = f.Created
		}
	}
	return made, stored
}

// Pending gives the newest backup when it is not in the bucket yet.
func (s *Store) Pending() (File, bool) {
	files, _ := s.list()
	if len(files) == 0 || s.uploaded(files[len(files)-1]) {
		return File{}, false
	}
	f := files[len(files)-1]
	raw, err := os.Open(filepath.Join(s.Dir, f.Name))
	if err != nil {
		return File{}, false
	}
	defer raw.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, raw); err != nil {
		return File{}, false
	}
	f.SHA256 = hex.EncodeToString(hash.Sum(nil))
	return f, true
}

func (s *Store) prune() error {
	files, err := s.list()
	for len(files) > keepLocal {
		err = errors.Join(err, os.Remove(filepath.Join(s.Dir, files[0].Name)))
		_ = os.Remove(filepath.Join(s.Dir, files[0].Name+done))
		files = files[1:]
	}
	return err
}

// Snapshot writes the plain copy an update may go back to. The server must not run.
func (s *Store) Snapshot() error {
	tmp, err := os.OpenFile(s.Rollback+".new", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer tmp.Close()
	if err := errors.Join(writeTar(s.Config, tmp, s.large), tmp.Sync()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), s.Rollback); err != nil {
		return err
	}
	return host.SyncDir(filepath.Dir(s.Rollback))
}

// Restore puts the plain copy back. The server must not run.
func (s *Store) Restore() error {
	f, err := os.Open(s.Rollback)
	if err != nil {
		return err
	}
	defer f.Close()
	return readTar(s.Config, f)
}

// DropSnapshot deletes the plain copy.
func (s *Store) DropSnapshot() error {
	_ = os.Remove(s.Rollback + ".new")
	return ignoreMissing(os.Remove(s.Rollback))
}
