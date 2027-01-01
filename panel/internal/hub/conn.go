package hub

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

const (
	helloTimeout = 10 * time.Second
	readTimeout  = 45 * time.Second // a status comes every 10 s
	writeTimeout = 15 * time.Second
	requestLife  = 30 * time.Second // how late an agent may still begin a request
)

var (
	// ErrOffline means that the request was not sent.
	ErrOffline = errors.New("the server does not answer, so nothing was sent")
	// ErrUnknown means that the request was sent and its answer never came: it may have worked.
	ErrUnknown = errors.New("the result is not known")
	// ErrTooNew means that the agent speaks a newer protocol.
	ErrTooNew = errors.New("this agent is newer than the panel")
)

// AgentError is why an agent refused or failed.
type AgentError string

func (e AgentError) Error() string { return string(e) }

// conn is one agent's connection.
type conn struct {
	server   string
	use      *use
	ws       *websocket.Conn
	hello    wire.Hello
	reading  atomic.Bool // the lists are being read
	tickets  atomic.Bool // an upload is being prepared
	progress atomic.Bool // the players' progress is being read

	mu      sync.Mutex
	over    bool
	waiting map[string]chan wire.Response
}

// Connect is the agents' endpoint. An agent proves with its token which server it is; nothing else stands in front.
func (h *Hub) Connect(w http.ResponseWriter, r *http.Request) {
	name := r.Header.Get("X-Aethyrwatch-Server")
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	want := make([]byte, 32) // no token has this hash
	var used *use
	h.mu.Lock()
	if s := h.servers[name]; s != nil {
		want, used = s.TokenHash, s.use
	}
	h.mu.Unlock()
	if subtle.ConstantTimeCompare(store.Hash(token), want) != 1 || !bearer || len(token) < 32 {
		if !wire.ServerName.MatchString(name) {
			name = "(not a name)"
		}
		h.Log.Warn("an agent was refused", "server", name)
		http.Error(w, "the token is not this server's", http.StatusUnauthorized)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept has answered
	}
	defer ws.CloseNow()
	ws.SetReadLimit(wire.MaxFromAgent)
	ctx := context.WithoutCancel(r.Context())
	c := &conn{server: name, use: used, ws: ws, waiting: map[string]chan wire.Response{}}
	f, err := c.read(ctx, helloTimeout)
	if err != nil || f.Type != "hello" || json.Unmarshal(f.Data, &c.hello) != nil || c.hello.Server != name {
		h.warn(c.use, "an agent did not say hello", "server", name)
		return
	}
	c.hello.Agent = wire.Clip(c.hello.Agent, 40)

	h.mu.Lock()
	s := h.servers[name]
	if subtle.ConstantTimeCompare(store.Hash(token), s.TokenHash) != 1 { // replaced while the hello came
		h.mu.Unlock()
		return
	}
	old := s.conn
	s.conn, s.agent = c, c.hello
	h.mu.Unlock()
	if old != nil {
		old.end("a newer connection took over")
	}
	h.warn(c.use, "an agent connected", "server", name, "agent", c.hello.Agent, "protocol", c.hello.Protocol)
	err = h.serve(ctx, c)
	c.end("over")

	h.mu.Lock()
	if s.conn == c {
		s.conn = nil
	}
	h.mu.Unlock()
	h.warn(c.use, "an agent's connection ended", "server", name, "error", err)
	h.Tell()
}

// read gives the next message, when the agent's bytes of the time allow it. What an agent sends without being asked must be short:
// a longer one is thrown away unread, because it can also be a late answer that nobody waits for any more.
func (c *conn) read(ctx context.Context, wait time.Duration) (wire.Frame, error) {
	limited, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var f wire.Frame
	kind, r, err := c.ws.Reader(limited)
	if err != nil {
		return f, err
	}
	raw, err := io.ReadAll(io.LimitReader(r, wire.MaxUnasked+1))
	size, skip := int64(len(raw)), false
	if err == nil && size > wire.MaxUnasked {
		c.mu.Lock()
		skip = len(c.waiting) == 0
		c.mu.Unlock()
		var n int64
		if skip {
			n, err = io.Copy(io.Discard, r)
		} else {
			rest := bytes.NewBuffer(raw)
			n, err = rest.ReadFrom(r)
			raw = rest.Bytes()
		}
		size += n
	}
	if err == nil {
		err = pace(ctx, &c.use.bytes, float64(size), bytesRate)
	}
	if err != nil || skip {
		return f, err
	}
	if kind != websocket.MessageText || json.Unmarshal(raw, &f) != nil {
		return f, errors.New("that is no message")
	}
	if f.Type != "response" && len(raw) > wire.MaxUnasked {
		return wire.Frame{}, nil
	}
	return f, nil
}

func (h *Hub) serve(ctx context.Context, c *conn) error {
	for {
		f, err := c.read(ctx, readTimeout)
		if err != nil {
			return err
		}
		asked := false
		if c.hello.Protocol != wire.Protocol {
			// Only that it is there is known. Its messages may mean something else.
			h.mu.Lock()
			h.servers[c.server].StatusAt = time.Now()
			h.mu.Unlock()
			if err := pace(ctx, &c.use.messages, 1, messageRate); err != nil {
				return err
			}
			continue
		}
		switch f.Type {
		case "status":
			st := &wire.Status{}
			if json.Unmarshal(f.Data, st) != nil {
				return errors.New("the status is not valid")
			}
			st.Trim()
			h.took(ctx, c, st)
		case "operation":
			op := &wire.Operation{}
			if json.Unmarshal(f.Data, op) != nil {
				return errors.New("the operation is not valid")
			}
			op.Trim()
			h.mu.Lock()
			if s := h.servers[c.server]; s.conn == c && s.Status != nil {
				st := *s.Status // the status itself may be in use elsewhere
				if st.Operation = op; op.Phase == wire.Finished {
					st.Operation, st.LastOperation = nil, op
				}
				s.Status = &st
			}
			h.mu.Unlock()
			h.operation(ctx, c.server, op)
			h.Tell()
		case "upload_request":
			if c.tickets.CompareAndSwap(false, true) {
				go func() {
					defer c.tickets.Store(false)
					h.ticket(ctx, c, f)
				}()
			}
		case "response":
			var res wire.Response
			if json.Unmarshal(f.Data, &res) != nil {
				return errors.New("the response is not valid")
			}
			c.mu.Lock()
			ch := c.waiting[f.ID]
			delete(c.waiting, f.ID)
			c.mu.Unlock()
			if asked = ch != nil; asked {
				res.Error = wire.Clip(res.Error, 1000)
				ch <- res
			}
		}
		// Other types are from a newer agent.
		if !asked {
			if err := pace(ctx, &c.use.messages, 1, messageRate); err != nil {
				return err
			}
		}
	}
}

func (h *Hub) ticket(ctx context.Context, c *conn, f wire.Frame) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var file wire.BackupFile
	var t wire.Ticket
	back := func() {}
	err := json.Unmarshal(f.Data, &file)
	if err == nil && f.ID != file.Name {
		err = errors.New("the request names two files")
	}
	if err == nil {
		back, err = h.upload(ctx, c, file.Name)
	}
	if err == nil {
		t, err = h.Tickets.Ticket(ctx, c.server, file)
	}
	if err == nil {
		err = h.Store.SaveBackup(ctx, c.server, file)
	}
	if err != nil {
		back() // nothing new can be stored
		h.warn(c.use, "a backup got no upload address", "server", c.server, "error", err, "same", t.Stored != "" && strings.EqualFold(t.Stored, file.SHA256))
		t = wire.Ticket{Error: err.Error(), Stored: t.Stored}
	}
	_ = c.write(ctx, "upload_ticket", f.ID, t)
}

func (c *conn) write(ctx context.Context, kind, id string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	msg, err := json.Marshal(wire.Frame{Type: kind, ID: id, Data: raw})
	if err != nil {
		return err
	}
	if len(msg) > wire.MaxToAgent {
		return errors.New("the message is too large")
	}
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageText, msg)
}

// end closes the connection. Whoever waits for an answer learns that none will come.
func (c *conn) end(why string) {
	c.mu.Lock()
	if !c.over {
		c.over = true
		for _, ch := range c.waiting {
			close(ch)
		}
		c.waiting = nil
	}
	c.mu.Unlock()
	go c.ws.Close(websocket.StatusNormalClosure, why)
}

// do sends one request and waits for its answer. It never sends anything twice.
func (c *conn) do(ctx context.Context, action string, by wire.Actor, args any, wait time.Duration) (wire.Response, error) {
	if c.hello.Protocol != wire.Protocol {
		return wire.Response{}, ErrTooNew
	}
	id, ch := rand.Text(), make(chan wire.Response, 1)
	c.mu.Lock()
	if c.over {
		c.mu.Unlock()
		return wire.Response{}, ErrOffline
	}
	c.waiting[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiting, id)
		c.mu.Unlock()
	}()
	// The times of two machines differ a little: the agent accepts up to 5 minutes ahead.
	if err := c.write(ctx, "request", id, wire.Request{Action: action, Actor: by, Expires: time.Now().Add(requestLife).UTC(), Args: args}); err != nil {
		return wire.Response{}, ErrUnknown // a part of it may have gone out
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	select {
	case res, ok := <-ch:
		if !ok {
			return res, ErrUnknown
		}
		if !res.OK {
			return res, AgentError(res.Error)
		}
		if len(res.Result) > longest(action, args) {
			return wire.Response{}, AgentError("the server's answer is too long")
		}
		return res, nil
	case <-ctx.Done():
		return wire.Response{}, ErrUnknown
	}
}

// Do asks a server's agent for something in a staff member's name.
func (h *Hub) Do(ctx context.Context, server, action string, by wire.Actor, args any, wait time.Duration) (wire.Response, error) {
	h.mu.Lock()
	s := h.servers[server]
	var c *conn
	if s != nil && (s.answers(time.Now()) || s.conn != nil && s.conn.hello.Protocol != wire.Protocol) {
		c = s.conn
	}
	if c != nil && action == "backup" {
		s.manual++
		defer func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			s.manual--
		}()
	}
	h.mu.Unlock()
	if c == nil {
		return wire.Response{}, ErrOffline
	}
	if action == "backup" || action == "server.update" {
		c.use.owe()
	}
	return c.do(ctx, action, by, args, wait)
}
