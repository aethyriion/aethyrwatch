package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aethyriion/aethyrwatch/panel/internal/auth"
	"github.com/aethyriion/aethyrwatch/panel/internal/config"
	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
	"github.com/aethyriion/aethyrwatch/panel/internal/images"
	"github.com/aethyriion/aethyrwatch/panel/internal/limit"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/testdb"
	"github.com/aethyriion/aethyrwatch/panel/internal/web"
)

// The blueprints know the panel by this address; the test's browser finds the test's panel there.
const realPanel = "https://panel.aethyrwatch.gg"

// authentik is a real one, which test-authentik.sh starts.
type authentik struct {
	t                    *testing.T
	url, token, password string
	users                map[string]string
}

// api does what an admin does on Authentik's own pages.
func (k *authentik) api(method, path string, body, into any) {
	k.t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(k.t.Context(), method, k.url+"/api/v3/"+path, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+k.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		k.t.Fatal(err)
	}
	defer res.Body.Close()
	answer, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 300 {
		k.t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, answer)
	}
	if into != nil {
		if err := json.Unmarshal(answer, into); err != nil {
			k.t.Fatal(err, string(answer))
		}
	}
}

type found struct {
	Results []struct {
		PK   any    `json:"pk"`
		Name string `json:"name"`
	} `json:"results"`
}

func (k *authentik) group(name, change, user string) {
	k.t.Helper()
	var g found
	k.api("GET", "core/groups/?name="+name, nil, &g)
	if len(g.Results) != 1 {
		k.t.Fatal("no group", name)
	}
	k.api("POST", fmt.Sprintf("core/groups/%v/%s_user/", g.Results[0].PK, change), map[string]any{"pk": json.Number(k.users[user])}, nil)
}

func (k *authentik) provider(change map[string]any) {
	k.t.Helper()
	var p found
	k.api("GET", "providers/oauth2/?name=panel", nil, &p)
	if len(p.Results) != 1 {
		k.t.Fatal("no provider")
	}
	k.api("PATCH", fmt.Sprintf("providers/oauth2/%v/", p.Results[0].PK), change, nil)
}

// user makes somebody with a second factor, which the blueprints ask for.
func (k *authentik) user(name, group string) {
	k.t.Helper()
	var u struct {
		PK json.Number `json:"pk"`
	}
	k.api("POST", "core/users/", map[string]any{"username": name, "name": name, "is_active": true}, &u)
	k.users[name] = u.PK.String()
	k.api("POST", "core/users/"+k.users[name]+"/set_password/", map[string]any{"password": k.password}, nil)
	k.group(group, "add", name)
	out, err := exec.CommandContext(k.t.Context(), "docker", "exec", os.Getenv("AK_NAME")+"-worker", "ak", "shell", "-c", `
from authentik.core.models import User
from authentik.stages.authenticator_static.models import StaticDevice, StaticToken
d = StaticDevice.objects.create(user=User.objects.get(username="`+name+`"), name="test", confirmed=True)
for n in range(9): StaticToken.objects.create(device=d, token="`+name+`%d" % n)`).CombinedOutput()
	if err != nil {
		k.t.Fatal(err, string(out))
	}
}

// signIn goes through Authentik's own sign-in as a browser does, up to the panel.
func (k *authentik) signIn(p *panel, name string, try int) *person {
	k.t.Helper()
	jar, _ := cookiejar.New(nil)
	c := client(jar)
	site, _ := url.Parse(p.url)
	c.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "panel.aethyrwatch.gg:443" {
			addr = site.Host
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	q := *p
	q.url = realPanel
	b := &person{p: &q, http: c}
	res, page := b.do("GET", realPanel+"/auth/login", "", nil)
	for range 12 {
		at := res.Request.URL
		if at.Host == "panel.aethyrwatch.gg" {
			if at.Path != "/" {
				k.t.Fatal("the panel refuses:", at.Path, page, p.log.text())
			}
			var me struct{ Name, Role, CSRF string }
			if _, text := b.do("GET", realPanel+"/api/me", "", nil); json.Unmarshal([]byte(text), &me) != nil || me.Name != name {
				k.t.Fatal(text)
			}
			b.csrf = me.CSRF
			return b
		}
		flow, ok := strings.CutPrefix(at.Path, "/if/flow/")
		if !ok {
			k.t.Fatal("not a flow:", at, res.StatusCode, page)
		}
		executor := k.url + "/api/v3/flows/executor/" + flow + "?query=" + url.QueryEscape(at.RawQuery)
		_, text := b.do("GET", executor, "", nil)
		for range 8 {
			var stage struct {
				Component string `json:"component"`
				To        string `json:"to"`
			}
			_ = json.Unmarshal([]byte(text), &stage)
			if stage.Component == "xak-flow-redirect" {
				to, err := at.Parse(stage.To)
				if err != nil {
					k.t.Fatal(err)
				}
				res, page = b.do("GET", to.String(), "", nil)
				break
			}
			answer := map[string]any{"component": stage.Component}
			switch stage.Component {
			case "ak-stage-identification":
				answer["uid_field"] = name
				answer["password"] = k.password
			case "ak-stage-password":
				answer["password"] = k.password
			case "ak-stage-authenticator-validate":
				answer["code"] = fmt.Sprint(name, try)
			case "ak-stage-user-login":
				answer["remember_me"] = false
			default:
				k.t.Fatal("an unknown stage:", text)
			}
			raw, _ := json.Marshal(answer)
			csrf := ""
			for _, c := range jar.Cookies(at) {
				if c.Name == "authentik_csrf" {
					csrf = c.Value
				}
			}
			_, text = b.do("POST", executor, string(raw), map[string]string{"Content-Type": "application/json", "X-authentik-CSRF": csrf, "Referer": at.String()})
		}
	}
	k.t.Fatal("the sign-in does not end:", res.Request.URL, page)
	return nil
}

// Catches: an Authentik, or blueprints, with which the check of signed-in staff does not work.
func TestRealAuthentik(t *testing.T) {
	k := &authentik{t: t, url: os.Getenv("AK_URL"), token: os.Getenv("AK_TOKEN"), password: os.Getenv("AK_PASSWORD"), users: map[string]string{}}
	if k.url == "" {
		t.Skip("test-authentik.sh runs it")
	}
	issuer := k.url + "/application/o/panel/"
	for end := time.Now().Add(8 * time.Minute); ; time.Sleep(2 * time.Second) {
		res, err := http.Get(issuer + ".well-known/openid-configuration")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(end) {
			t.Fatal("the blueprints made no client for the panel")
		}
	}

	p := &panel{t: t, database: testdb.New(t), log: &lines{}}
	log := slog.New(slog.NewTextHandler(p.log, nil))
	db, err := store.Open(t.Context(), p.database, []byte("a key for the tests, of 32 bytes or more"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	c := &config.Config{PanelURL: realPanel, SiteOrigin: "https://site.example", Issuer: issuer, ClientID: "panel", ClientSecret: config.Secret(os.Getenv("PANEL_SECRET")), Location: time.UTC}
	if p.hub, err = hub.New(t.Context(), db, tickets{}, log, time.UTC); err != nil {
		t.Fatal(err)
	}
	p.hub.Images = images.NewWatcher(nil, db, log, p.hub.Tell)
	p.web = &web.Server{Config: c, Store: db, Hub: p.hub, Images: p.hub.Images, Log: log, Files: fstest.MapFS{"index.html": {Data: []byte("<html></html>")}},
		Auth: &auth.Auth{Config: c, Store: db, Log: log, Tries: &limit.Limiter{PerMinute: 1000}, Pause: time.Nanosecond}}
	h, err := p.web.Handler()
	if err != nil {
		t.Fatal(err)
	}
	site := httptest.NewUnstartedServer(h)
	site.EnableHTTP2 = false
	site.StartTLS()
	t.Cleanup(site.Close)
	p.url = site.URL

	k.user("mira", "admins")
	k.user("ivo", "moderators")
	code := func(b *person, path string) int { t.Helper(); n, _ := b.get(path); return n }

	// How long a session lasts, with the lifetime that the blueprints give a token.
	life := func() time.Duration {
		t.Helper()
		conn, err := pgx.Connect(t.Context(), p.database)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(context.Background())
		var d time.Duration
		if err := conn.QueryRow(t.Context(), `SELECT max(expires) - now() FROM sessions`).Scan(&d); err != nil {
			t.Fatal(err)
		}
		return d.Round(time.Minute)
	}
	k.signIn(p, "mira", 0)
	t.Log("a session with the blueprints as they are lasts", life())
	k.provider(map[string]any{"access_token_validity": "hours=12", "logout_method": "backchannel", "logout_uri": os.Getenv("SINK_URL")})
	mira := k.signIn(p, "mira", 1)
	if d := life(); d != 12*time.Hour {
		t.Error("a session with tokens of 12 hours lasts", d)
	}

	p.older("6 minutes")
	if n := code(mira, "/api/audit"); n != 200 {
		t.Fatal("an admin who is still one:", n, p.log.text())
	}
	stream := mira.stream()
	k.group("admins", "remove", "mira")
	k.group("moderators", "add", "mira")
	if n := code(mira, "/api/audit"); n != 200 {
		t.Error("asked again too early:", n)
	}
	p.older("6 minutes")
	if n := code(mira, "/api/audit"); n != 403 {
		t.Error("an admin who is a moderator now:", n)
	}
	p.closes(stream, 4403)
	if n := code(mira, "/api/me"); n != 200 {
		t.Error("a moderator who was an admin:", n)
	}
	stream = mira.stream()
	k.group("moderators", "remove", "mira")
	p.older("6 minutes")
	if n := code(mira, "/api/me"); n != 401 {
		t.Error("somebody in no group:", n)
	}
	p.closes(stream, 4401)

	ivo := k.signIn(p, "ivo", 0)
	stream = ivo.stream()
	k.api("PATCH", "core/users/"+k.users["ivo"]+"/", map[string]any{"is_active": false}, nil)
	p.older("6 minutes")
	if n := code(ivo, "/api/me"); n != 401 {
		t.Error("a disabled user:", n)
	}
	p.closes(stream, 4401)

	// An admin ends a person's session in Authentik: the panel hears it at once.
	k.api("PATCH", "core/users/"+k.users["ivo"]+"/", map[string]any{"is_active": true}, nil)
	ivo = k.signIn(p, "ivo", 1)
	stream = ivo.stream()
	// Its call about the disabled user can be late. That one is about another session, and must not end this one.
	p.until("Authentik says that the disabled user's session ended", func() bool { return len(k.sink()) > 0 })
	relay := func(calls []string) {
		t.Helper()
		for _, said := range calls {
			res, text := ivo.do("POST", realPanel+"/auth/backchannel-logout", said, map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
			if res.StatusCode != 200 {
				t.Error("the panel refuses Authentik's sign-out:", res.StatusCode, text, p.log.text())
			}
		}
	}
	old := k.sink()
	relay(old)
	if n := code(ivo, "/api/me"); n != 200 {
		t.Error("the call about another session ended this one:", n)
	}
	k.end("ivo")
	p.until("Authentik says that the session ended", func() bool { return len(k.sink()) > len(old) })
	relay(k.sink()[len(old):])
	p.closes(stream, 4401)
	if n := code(ivo, "/api/me"); n != 401 {
		t.Error("a session that was ended in Authentik:", n)
	}

	// Without the call, the check finds it as well.
	k.group("admins", "add", "mira")
	mira = k.signIn(p, "mira", 2)
	k.end("mira")
	p.older("6 minutes")
	if n := code(mira, "/api/me"); n != 401 {
		t.Error("a session that was ended in Authentik, with no call:", n)
	}

	// An outage: the server hangs.
	mira = k.signIn(p, "mira", 3)
	docker := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), "docker", args...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	docker("pause", os.Getenv("AK_NAME")+"-server")
	p.older("20 minutes")
	began := time.Now()
	if n := code(mira, "/api/audit"); n != 200 {
		t.Error("an admin in a short outage:", n)
	}
	t.Log("a request while Authentik hangs took", time.Since(began).Round(time.Millisecond))
	p.older("11 minutes")
	if n := code(mira, "/api/me"); n != 401 {
		t.Error("an admin in a long outage:", n)
	}
	docker("unpause", os.Getenv("AK_NAME")+"-server")
	p.until("the session goes on after the outage", func() bool { return code(mira, "/api/audit") == 200 })
	for _, s := range []string{k.password, k.token, os.Getenv("PANEL_SECRET"), "eyJ"} {
		if strings.Contains(p.log.text(), s) {
			t.Error("a secret or a token is in the log")
		}
	}
}

// end ends somebody's sessions in Authentik.
func (k *authentik) end(name string) {
	k.t.Helper()
	var sessions struct {
		Results []struct {
			UUID string `json:"uuid"`
		} `json:"results"`
	}
	k.api("GET", "core/authenticated_sessions/?user__username="+name, nil, &sessions)
	if len(sessions.Results) == 0 {
		k.t.Fatal("no session of", name)
	}
	for _, s := range sessions.Results {
		k.api("DELETE", "core/authenticated_sessions/"+s.UUID+"/", nil, nil)
	}
}

// sink gives the sign-outs that Authentik has sent.
func (k *authentik) sink() []string {
	k.t.Helper()
	res, err := http.Get(os.Getenv("SINK_URL"))
	if err != nil {
		k.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return strings.Fields(string(raw))
}
