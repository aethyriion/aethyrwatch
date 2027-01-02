package openwatch

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

const maxKept = 1 << 20

var errKept = errors.New("the settings that the server keeps cannot be read") // no cause: it could quote a secret

// Kept reads the settings as the server keeps them for its next start, by name. It writes them there before it answers
// setting.set. This is the only place that has the sign-up code: every act says "<set>" in its place.
func (c *Client) Kept() (map[string]string, error) {
	// The folder belongs to the game server's user, so a link there is never followed.
	f, err := os.OpenFile(filepath.Join(c.Dir, "operator.json"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errKept
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxKept {
		return nil, errKept
	}
	var file struct {
		Settings map[string]string `json:"settings"`
	}
	if json.NewDecoder(io.LimitReader(f, maxKept)).Decode(&file) != nil {
		return nil, errKept
	}
	return file.Settings, nil
}
