package web_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/auth"
	"github.com/aethyriion/aethyrwatch/panel/internal/backups"
	"github.com/aethyriion/aethyrwatch/panel/internal/config"
	"github.com/aethyriion/aethyrwatch/panel/internal/fake"
	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
)

// docker is what the agent finds as "docker": a container that is a few files in $WORLD.
const docker = `#!/usr/bin/env bash
set -eu
cd "$WORLD"
image() { sed -n 's/^OPENWATCH_IMAGE=//p' "$1"; }
case "$*" in
  "container ls"*) [ -e running ] && echo 0123456789abcdef || true ;;
  "container inspect"*) echo "$(cat running) 0123456789abcdef true 0" ;;
  "pull"*":sig-"*) ;;
  "image inspect"*":sig-"*) last="${!#}"; cat "signature-${last##*:sig-}" ;;
  "image inspect"*) cat label ;;
  "image rm"*) ;;
  "container stop"* | "stop"*) rm -f running ;;
  "container rm"*) ;;
  "compose"*) image agent/image.env > running; date +%s%N > started ;;
  "exec"*"account create"*) read -r password; echo "$password" > password ;;
  *) echo "no such command: $*" >&2; exit 1 ;;
esac
`

// bucket keeps what is uploaded, and takes only what the panel's ticket allows.
type bucket struct {
	sync.Mutex
	files map[string][]byte
}

func (b *bucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.Lock()
	defer b.Unlock()
	_, there := b.files[r.URL.Path]
	switch {
	case r.Method == http.MethodHead && !there:
		w.WriteHeader(http.StatusNotFound)
	case r.Method == http.MethodPut && r.URL.Query().Get("X-Amz-Signature") != "" && r.Header.Get("If-None-Match") == "*" && !there:
		raw, _ := io.ReadAll(r.Body)
		if sum := sha256.Sum256(raw); r.Header.Get("x-amz-meta-sha256") != hex.EncodeToString(sum[:]) {
			w.WriteHeader(http.StatusBadRequest) // the agent did not send the ticket's headers
			return
		}
		b.files[r.URL.Path] = raw
	case r.Method != http.MethodHead:
		w.WriteHeader(http.StatusPreconditionFailed)
	}
}

// This runs the agent's own program, built from ../agent as it is, against the panel. Only docker, the game server and the bucket
// are stand-ins. Catches: the two sides of agent/PROTOCOL.md drifting apart.
func TestRealAgent(t *testing.T) {
	if testing.Short() {
		t.Skip("the agent's own waits make this take over a minute")
	}
	source, err := filepath.Abs("../../../agent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(source, "go.mod")); err != nil {
		t.Skip("the agent's source is not beside the panel")
	}
	dir := t.TempDir()
	at := func(parts ...string) string { return filepath.Join(append([]string{dir}, parts...)...) }
	build := exec.Command("go", "build", "-o", at("agent-program"), "./cmd/aethyrwatch-agent")
	build.Dir = source
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}

	files := &bucket{files: map[string][]byte{}}
	r2 := httptest.NewTLSServer(files)
	defer r2.Close()
	p := startWith(t, &backups.Bucket{Store: config.BackupStore{Endpoint: r2.URL, Bucket: "backups", KeyID: "AKID", Key: "bucket-key-hidden"}, HTTP: r2.Client(), Now: time.Now})
	token := auth.Random()
	if err := p.hub.Add(t.Context(), "chicago", "Chicago", token, false); err != nil {
		t.Fatal(err)
	}

	// The game server: the fake agent's acts, behind OpenWatch's admin port.
	game := fake.NewAgent("", "", "chicago", 37, 2, 60, 10, 10, 6, 5)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serveAct(c, game, at("started"))
		}
	}()

	pack := strings.Repeat("ab", 32)
	label := `{"schema":1,"version":"v1.0.9","pack":{"sha256":"` + pack + `","ready":true,"needs":{"format":1,"decoders":[8],"inputs":"x","rig":1,"collision":1,"navigation":1,"profile":1,"build":1}}}`
	// The workflow's signature (agent/PROTOCOL.md, "Images"). The agent wants one even though docker has the image.
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	next := fake.Digest("b7d03e1")
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(private, []byte("aethyrwatch image v1\n"+fake.Image("b7d03e1")+"\n")))
	conf, _ := json.Marshal(map[string]any{"server": "chicago", "panel_url": "wss" + strings.TrimPrefix(p.url, "https") + "/api/agent/v1/connect", "token_file": at("token"), "volume": dir,
		"compose_file": at("compose.yaml"), "image_repository": "ghcr.io/aethyriion/aethyrwatch-server", "backup_host": "0.0.1", "server_uid": os.Getuid(), "packs": at("packs"), "fetch_pack": "/bin/false",
		"image_keys":       []string{base64.StdEncoding.EncodeToString(public)},
		"backup_recipient": "age1fh3xmg8vcspa853sk6gg0zcwjxyjpkx9e0alx8kml9nl3vu4jsfq6xkkz3"})
	address, _ := json.Marshal(map[string]string{"address": l.Addr().String(), "token": "x"})
	roots := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r2.Certificate().Raw})
	for name, text := range map[string]string{
		"bin/docker": docker, "agent.json": string(conf), "token": token, "roots.pem": string(roots), "label": label, "signature-" + strings.TrimPrefix(next, "sha256:"): signature,
		"config/local/admin.json": string(address), "config/local/accounts.json": "[]", "config/local/operator.json": `{"settings":{"OW174_SIGNUP_CODE":"` + inviteCode + `"}}`, "config/logs/openwatch.log": "",
		"agent/image.env": "OPENWATCH_IMAGE=" + fake.Image("a41f2c9") + "\nOPENWATCH_PACK=" + pack + "\n", "running": fake.Image("a41f2c9"), "started": "1",
		"packs/" + pack + "/pack/pack.json":             `{"format":1,"build":1,"rigVersion":1,"collisionVersion":1,"navigationVersion":1,"graphs":"graphs-1-d8-x.json.gz","models":"models.gz"}`,
		"packs/" + pack + "/client_profile.json":        `{"version":1}`,
		"packs/" + pack + "/pack/graphs-1-d8-x.json.gz": "x", "packs/" + pack + "/pack/models.gz": "x",
	} {
		if err := os.MkdirAll(filepath.Dir(at(name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at(name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(at("token"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out lines
	agent := exec.Command(at("agent-program"), "-config", at("agent.json"))
	agent.Env = append(os.Environ(), "PATH="+at("bin")+":"+os.Getenv("PATH"), "WORLD="+dir, "SSL_CERT_FILE="+at("roots.pem"))
	agent.Stdout, agent.Stderr = &out, &out
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = agent.Process.Kill()
		_ = agent.Wait()
		if t.Failed() {
			t.Log("the agent says:\n" + out.text())
		}
	}()
	_, forget := p.hub.Watch()
	defer forget()
	until := func(what string, limit time.Duration, ok func(v *hub.View) bool) {
		t.Helper()
		for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if v := p.view("chicago"); v != nil && ok(v) {
				return
			}
		}
		v, _ := json.Marshal(p.view("chicago"))
		t.Fatalf("waited in vain until %s: %s\nthe agent says:\n%s", what, v, out.text())
	}
	until("the server is known", 30*time.Second, func(v *hub.View) bool {
		return v.State == hub.Live && v.Players == 37 && v.Limit == 60 && len(v.PlayerList) == 37 && len(v.MatchList) == 4 && v.Accounts != nil && v.Update != nil && v.Machine.CPUs > 0
	})

	mira, ivo := p.signIn("mira"), p.signIn("ivo")
	good := func(b *person, path, body string) string {
		t.Helper()
		code, text := b.post("/api/servers/chicago/"+path, body)
		if code != 200 {
			t.Errorf("%s: %d %s\n%s", path, code, text, out.text())
		}
		return text
	}
	// Every action a moderator has, and what an admin has besides, against the agent's own list of roles and arguments.
	good(ivo, "actions/kick", `{"name":"kesk"}`)
	good(ivo, "actions/silence", `{"name":"orrin","until":"7d","reason":"x"}`)
	good(ivo, "actions/unsilence", `{"name":"orrin"}`)
	good(ivo, "actions/suspend", `{"name":"tamsin","until":"30d","reason":"x"}`)
	good(ivo, "actions/unsuspend", `{"name":"tamsin"}`)
	good(ivo, "actions/ban", `{"name":"vael","reason":"x"}`)
	good(ivo, "actions/unban", `{"name":"vael"}`)
	good(ivo, "actions/end-match", fmt.Sprintf(`{"id":%q}`, p.view("chicago").MatchList[2].ID))
	good(mira, "actions/rename", `{"name":"pike","to":"Other"}`)
	good(mira, "actions/game-admin", `{"name":"pike","on":true}`)
	good(mira, "actions/delete-account", `{"name":"junob"}`)
	good(mira, "actions/create-account", `{"name":"fresh","password":"correct horse battery"}`)
	good(mira, "actions/limit", `{"limit":50}`)
	good(mira, "actions/matches-per-core", `{"value":"1.25"}`)
	good(mira, "actions/chat-block", `{"value":"a b"}`)
	good(mira, "actions/event", `{"event":"Event A"}`)
	good(mira, "actions/announce", `{"text":"hello"}`)
	if raw, _ := os.ReadFile(at("password")); string(raw) != "correct horse battery\n" {
		t.Errorf("the server got the password %q", raw)
	}
	if text := good(mira, "invite", `{}`); !strings.Contains(text, inviteCode) {
		t.Error(text)
	}
	if code, text := mira.get("/api/servers/chicago/settings"); code != 200 || !strings.Contains(text, `"code_set":true`) || strings.Contains(text, inviteCode) {
		t.Error(code, text)
	}
	if code, text := mira.post("/api/servers/chicago/log", `{}`); code != 200 || !strings.Contains(text, "the lobby listens") {
		t.Error(code, text)
	}
	good(mira, "actions/backup", `{}`)
	until("the backup is reported", 15*time.Second, func(v *hub.View) bool { return v.Backup.Stored != nil })
	files.Lock()
	for name, raw := range files.files {
		if !strings.HasPrefix(name, "/backups/servers/chicago/chicago-") || !bytes.HasPrefix(raw, []byte("age-encryption.org")) {
			sum := sha256.Sum256(raw)
			t.Errorf("the bucket has %s, %s", name, hex.EncodeToString(sum[:]))
		}
	}
	if len(files.files) != 1 {
		t.Errorf("%d files are in the bucket", len(files.files))
	}
	files.Unlock()

	// An update that waits for matches, cancelled; the limit comes back.
	update := `{"digest":"` + next + `"}`
	time.Sleep(1100 * time.Millisecond) // a backup's name has the second in it
	good(mira, "actions/update", update)
	until("the update waits", 30*time.Second, func(v *hub.View) bool {
		return v.Operation != nil && v.Operation.Waiting > 0 && v.Operation.Deadline != nil
	})
	good(mira, "actions/cancel", `{}`)
	until("the update is cancelled", 30*time.Second, func(v *hub.View) bool { return v.Operation == nil && v.Last != nil && !v.Last.OK && v.Limit == 50 })

	// The matches end, and the update goes through.
	for _, m := range p.view("chicago").MatchList {
		good(mira, "actions/end-match", fmt.Sprintf(`{"id":%q}`, m.ID))
	}
	time.Sleep(1100 * time.Millisecond)
	good(mira, "actions/update", update)
	until("the update is finished", 3*time.Minute, func(v *hub.View) bool { return v.Operation == nil && v.Last != nil && v.Last.OK && v.Limit == 50 })
	last := p.view("chicago").Last
	var steps []string
	for _, s := range last.Steps {
		steps = append(steps, s.Key)
	}
	if got := strings.Join(steps, " "); got != "download backup hold swap check open" {
		t.Errorf("the steps are %q", got)
	}
	until("the new version is reported", 15*time.Second, func(v *hub.View) bool { return v.Version == "b7d03e1" && v.Update == nil })

	_ = agent.Process.Kill()
	until("the server is offline", 5*time.Second, func(v *hub.View) bool { return v.State == hub.Offline })
	if text := p.log.text() + out.text(); strings.Contains(text, inviteCode) || strings.Contains(text, token) || strings.Contains(text, "correct horse") || strings.Contains(text, "bucket-key-hidden") || strings.Contains(text, "X-Amz-Signature") {
		t.Error("a secret is in a log")
	}
}

func serveAct(c net.Conn, game *fake.Agent, started string) {
	defer c.Close()
	var req struct {
		Token, Act string
		Args       map[string]string
	}
	if json.NewDecoder(c).Decode(&req) != nil || req.Token != "x" {
		return
	}
	res, err := game.Admin(req.Act, req.Args)
	if err != nil {
		_ = json.NewEncoder(c).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if m, ok := res.(json.RawMessage); ok && req.Act == "server.info" {
		var info map[string]any
		_ = json.Unmarshal(m, &info)
		raw, _ := os.ReadFile(started)
		info["started"] = strings.TrimSpace(string(raw))
		res = info
	}
	_ = json.NewEncoder(c).Encode(map[string]any{"ok": true, "result": res})
}
