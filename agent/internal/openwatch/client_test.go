package openwatch

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestAskBuild(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.ReadFull(c, make([]byte, 5))
		body := `{"lobby_port":13724,"version":"v1.0.8","commit":"abc","protocol":1}`
		_, _ = io.WriteString(c, "OWS3\x0a\x00"+string(byte(len(body)))+body)
	}()
	got, err := AskBuild(t.Context(), l.Addr().String())
	if err != nil || got != (Build{"v1.0.8", "abc", 1}) {
		t.Errorf("got %+v, %v", got, err)
	}
}

// admin.json belongs to the game server's user, who may not lead the root agent elsewhere with it.
func TestRefusesABadAdminFile(t *testing.T) {
	for name, make := range map[string]func(path string) error{
		"not there":        func(string) error { return nil },
		"a link":           func(p string) error { return os.Symlink("/etc/hostname", p) },
		"a foreign server": func(p string) error { return os.WriteFile(p, []byte(`{"address":"192.0.2.1:1","token":"x"}`), 0o600) },
	} {
		dir := t.TempDir()
		if err := make(filepath.Join(dir, "admin.json")); err != nil {
			t.Fatal(err)
		}
		if _, err := (&Client{Dir: dir, UID: os.Getuid()}).Call(context.Background(), "server.info", nil); err == nil {
			t.Errorf("%s was taken", name)
		} else if name == "not there" && !errors.Is(err, ErrNoServer) {
			t.Errorf("%s gave %v", name, err)
		}
	}
}

func TestOccupiedCountsPlayersInMatches(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	path := filepath.Join(t.TempDir(), "admin.json")
	if err := os.WriteFile(path, []byte(`{"address":"`+l.Addr().String()+`","token":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = c.Read(make([]byte, 1024))
		_, _ = io.WriteString(c, `{"ok":true,"result":{"matches":[{"players":[]},{"players":[{},{}]},{"players":[{}]}]}}`+"\n")
	}()
	c := &Client{Dir: filepath.Dir(path), UID: os.Getuid()}
	if matches, players, err := c.Occupied(t.Context()); err != nil || matches != 2 || players != 3 {
		t.Errorf("%d matches, %d players, %v", matches, players, err)
	}
}
