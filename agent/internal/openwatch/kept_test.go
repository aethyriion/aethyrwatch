package openwatch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKept(t *testing.T) {
	dir := t.TempDir()
	c, file := &Client{Dir: dir, UID: -1}, filepath.Join(dir, "operator.json")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Kept(); err == nil {
		t.Error("a missing file was read")
	}
	write(file, `{"players_to_start":2,"settings":{"OW174_SIGNUP_CODE":"amber-fox-12345"}}`)
	if kept, err := c.Kept(); err != nil || kept["OW174_SIGNUP_CODE"] != "amber-fox-12345" {
		t.Errorf("got %v, %v", kept, err)
	}
	write(file, `{"settings":{"OW174_SIGNUP_CODE":"amber-fox-12345"`)
	if _, err := c.Kept(); err == nil || strings.Contains(err.Error(), "amber") {
		t.Errorf("a damaged file: %v", err)
	}
	write(file, strings.Repeat(" ", maxKept)+`{}`)
	if _, err := c.Kept(); err == nil {
		t.Error("a huge file was read")
	}
	// The game server's user must not have the agent, which is root, read another file.
	other := filepath.Join(t.TempDir(), "other.json")
	write(other, `{"settings":{"OW174_SIGNUP_CODE":"of-another-file"}}`)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, file); err != nil {
		t.Fatal(err)
	}
	if kept, err := c.Kept(); err == nil {
		t.Errorf("a link was followed: %v", kept)
	}
}
