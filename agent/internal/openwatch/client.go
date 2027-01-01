// Package openwatch talks to the admin surface of the OpenWatch server on this machine
// (server/docs/ADMIN-PROTOCOL.md): one JSON request and one JSON reply per loopback connection.
package openwatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	maxRequest  = 64 << 10
	maxReply    = 16 << 20
	dialTimeout = 5 * time.Second
	callTimeout = 60 * time.Second // some acts wait for a running match, and only one runs at a time
)

// ErrNoServer means that no server runs: there is no admin.json, or the port it names does not answer.
var ErrNoServer = errors.New("the OpenWatch server is not running")

// ActError is an error text the server itself gave. It is written for people.
type ActError struct{ Text string }

func (e *ActError) Error() string { return e.Text }

// Client calls the acts of the server whose admin.json is in Dir.
type Client struct {
	Dir string // the server's local/ folder
	UID int    // the user that must own admin.json; -1 accepts any
}

type addressFile struct {
	Address string `json:"address"`
	Token   string `json:"token"`
}

func (c *Client) address() (addressFile, error) {
	var file addressFile
	// The folder belongs to the game server's user, so a link there is never followed.
	f, err := os.OpenFile(filepath.Join(c.Dir, "admin.json"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return file, ErrNoServer
	}
	if err != nil {
		return file, errors.New("admin.json cannot be opened")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return file, errors.New("admin.json is not a regular file")
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && c.UID >= 0 && int(st.Uid) != c.UID {
		return file, fmt.Errorf("admin.json belongs to user %d, not %d", st.Uid, c.UID)
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4096))
	// The decoder's message could quote the token, so it is left out.
	if err != nil || json.Unmarshal(raw, &file) != nil {
		return file, errors.New("admin.json is damaged")
	}
	ap, err := netip.ParseAddrPort(file.Address)
	if err != nil || !ap.Addr().Unmap().IsLoopback() {
		return file, errors.New("admin.json does not name a loopback address")
	}
	return file, nil
}

// Call runs one act. The address and token change at each server start, so admin.json is read each time.
func (c *Client) Call(ctx context.Context, act string, args map[string]string) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	file, err := c.address()
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{"token": file.Token, "act": act, "args": args})
	if err != nil {
		return nil, err
	}
	if len(body) > maxRequest {
		return nil, errors.New("the request is over 64 KiB")
	}
	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(ctx, "tcp", file.Address)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrNoServer
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if _, err := conn.Write(append(body, '\n')); err != nil {
		return nil, errors.New("the server closed the admin connection")
	}
	var reply struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(conn, maxReply)).Decode(&reply); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("the server gave no valid reply")
	}
	if !reply.OK {
		if reply.Error == "" {
			reply.Error = "the act failed"
		}
		return nil, &ActError{reply.Error}
	}
	return reply.Result, nil
}

// Info is what the agent uses of server.info.
type Info struct {
	Version   string  `json:"version"`
	Started   string  `json:"started"`
	UptimeS   float64 `json:"uptime_s"`
	Matches   int     `json:"matches"`
	Players   int     `json:"players"`
	Searching int     `json:"searching"`
}

// Info calls server.info.
func (c *Client) Info(ctx context.Context) (Info, error) {
	return decode[Info](c.Call(ctx, "server.info", nil))
}

// Login is the reply of login and login.set. Limit 0 means no limit.
type Login struct {
	Limit    int `json:"limit"`
	SignedIn int `json:"signed_in"`
	Waiting  int `json:"waiting"`
}

// Login calls login.
func (c *Client) Login(ctx context.Context) (Login, error) {
	return decode[Login](c.Call(ctx, "login", nil))
}

// SetLogin calls login.set.
func (c *Client) SetLogin(ctx context.Context, limit int) (Login, error) {
	return decode[Login](c.Call(ctx, "login.set", map[string]string{"limit": fmt.Sprint(limit)}))
}

// Occupied counts the running matches that have a player in them, and the players in them.
func (c *Client) Occupied(ctx context.Context) (matches, players int, err error) {
	list, err := decode[struct {
		Matches []struct {
			Players []json.RawMessage `json:"players"`
		} `json:"matches"`
	}](c.Call(ctx, "matches", nil))
	for _, m := range list.Matches {
		if len(m.Players) > 0 {
			matches++
			players += len(m.Players)
		}
	}
	return matches, players, err
}

func decode[T any](raw json.RawMessage, err error) (T, error) {
	var v T
	if err != nil {
		return v, err
	}
	if json.Unmarshal(raw, &v) != nil {
		return v, errors.New("the server's reply has an unknown form")
	}
	return v, nil
}

// Notice shows every connected player a text.
func (c *Client) Notice(ctx context.Context, text string) error {
	_, err := c.Call(ctx, "notice.all", map[string]string{"text": text})
	return err
}

// Build is what the sign-in port tells every launcher before a sign-in. The stock launcher compares it with itself.
type Build struct {
	Release  string `json:"version"` // such as v1.0.8; empty when the image was built without one
	Commit   string `json:"commit"`
	Protocol int    `json:"protocol"`
}

// AskBuild reads it from the sign-in port at address, as a launcher does: "OWS3" and kind 10, answered by the same five bytes,
// a length (2 bytes) and JSON. See server/internal/signon/server_info.go.
func AskBuild(ctx context.Context, address string) (Build, error) {
	const hello = "OWS3\x0a"
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", address)
	if err != nil {
		return Build{}, err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	if _, err := io.WriteString(conn, hello); err != nil {
		return Build{}, err
	}
	head := make([]byte, len(hello)+2)
	if _, err := io.ReadFull(conn, head); err != nil {
		return Build{}, err
	}
	size := int(head[len(hello)])<<8 | int(head[len(hello)+1])
	if string(head[:len(hello)]) != hello || size > 4096 {
		return Build{}, errors.New("the sign-in port gave an unknown answer")
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(conn, raw); err != nil {
		return Build{}, err
	}
	var b Build
	return b, json.Unmarshal(raw, &b)
}
