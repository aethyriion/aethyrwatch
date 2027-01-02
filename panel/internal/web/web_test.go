package web_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"github.com/aethyriion/aethyrwatch/panel/internal/auth"
	"github.com/aethyriion/aethyrwatch/panel/internal/config"
	"github.com/aethyriion/aethyrwatch/panel/internal/fake"
	"github.com/aethyriion/aethyrwatch/panel/internal/hub"
	"github.com/aethyriion/aethyrwatch/panel/internal/images"
	"github.com/aethyriion/aethyrwatch/panel/internal/limit"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
	"github.com/aethyriion/aethyrwatch/panel/internal/testdb"
	"github.com/aethyriion/aethyrwatch/panel/internal/web"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

const inviteCode = "magenta-otter-42"

type lines struct {
	sync.Mutex
	kept bytes.Buffer // no embedding: its ReadFrom would go past the lock
}

func (l *lines) Write(p []byte) (int, error) { l.Lock(); defer l.Unlock(); return l.kept.Write(p) }
func (l *lines) text() string                { l.Lock(); defer l.Unlock(); return l.kept.String() }

type tickets struct{}

func (tickets) Ticket(_ context.Context, server string, f wire.BackupFile) (wire.Ticket, error) {
	return wire.Ticket{URL: "https://store.example/" + server + "/" + f.Name}, nil
}

// panel is a whole panel with a database, a sign-in service and no server yet.
type panel struct {
	t        *testing.T
	url      string
	database string
	log      *lines
	hub      *hub.Hub
	web      *web.Server
	idp      *fake.IDP
	registry *fake.Registry
	internal http.Handler
}

func start(t *testing.T) *panel { return startWith(t, tickets{}) }

func startWith(t *testing.T, uploads hub.Tickets) *panel {
	t.Helper()
	p := &panel{t: t, database: testdb.New(t), log: &lines{}, registry: &fake.Registry{}}
	log := slog.New(slog.NewTextHandler(p.log, nil))
	db, err := store.Open(t.Context(), p.database, []byte("a key for the tests, of 32 bytes or more"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	idp := httptest.NewUnstartedServer(nil)
	p.idp = fake.NewIDP("http://" + idp.Listener.Addr().String())
	idp.Config.Handler = p.idp
	idp.Start()
	t.Cleanup(idp.Close)

	// Secure cookies need https, as in production.
	site := httptest.NewUnstartedServer(nil)
	site.EnableHTTP2 = false
	site.StartTLS()
	t.Cleanup(site.Close)
	p.url = site.URL
	c := &config.Config{PanelURL: site.URL, SiteOrigin: "https://site.example", Issuer: p.idp.Issuer, ClientID: p.idp.ClientID, ClientSecret: config.Secret(p.idp.ClientSecret), Location: time.UTC}
	if p.hub, err = hub.New(t.Context(), db, uploads, log, time.UTC); err != nil {
		t.Fatal(err)
	}
	p.registry.Publish("b7d03e1")
	p.hub.Images = images.NewWatcher(p.registry, db, log, p.hub.Tell)
	p.web = &web.Server{Config: c, Store: db, Hub: p.hub, Images: p.hub.Images, Log: log, Auth: &auth.Auth{Config: c, Store: db, Log: log, Tries: &limit.Limiter{PerMinute: 1000}, Pause: time.Nanosecond},
		Files: fstest.MapFS{"index.html": {Data: []byte("<html><script>start()</script></html>")}, "_app/immutable/x.js": {Data: []byte("x")}}}
	h, err := p.web.Handler()
	if err != nil {
		t.Fatal(err)
	}
	site.Config.Handler = h
	p.internal = web.Internal(p.hub, db)
	ctx, stop := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { p.hub.Run(ctx) })
	wg.Go(func() { p.hub.Images.Run(ctx) })
	t.Cleanup(func() { stop(); wg.Wait() })
	return p
}

// agent connects a pretended server and waits until the panel knows it well.
func (p *panel) agent(name string) *fake.Agent {
	p.t.Helper()
	token := auth.Random()
	if err := p.hub.Add(p.t.Context(), name, strings.ToUpper(name[:1])+name[1:], token, false); err != nil {
		p.t.Fatal(err)
	}
	a := fake.NewAgent("wss"+strings.TrimPrefix(p.url, "https")+"/api/agent/v1/connect", token, name, 37, 2, 60, 10, 10, 6, 5)
	a.Every, a.Pace = 100*time.Millisecond, 100*time.Millisecond
	a.HTTP = client(nil)
	ctx, stop := context.WithCancel(p.t.Context())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	p.t.Cleanup(func() { stop(); <-done })
	_, forget := p.hub.Watch()
	p.t.Cleanup(forget)
	p.until("the server is known", func() bool {
		v := p.view(name)
		return v != nil && v.State == hub.Live && v.PlayerList != nil && v.Accounts != nil && v.Update != nil
	})
	return a
}

func (p *panel) view(name string) *hub.View {
	for _, v := range p.hub.Views(wire.Admin) {
		if v.Name == name {
			return &v
		}
	}
	return nil
}

func (p *panel) until(what string, ok func() bool) {
	p.t.Helper()
	p.within(20*time.Second, what, ok)
}

func (p *panel) within(limit time.Duration, what string, ok func() bool) {
	p.t.Helper()
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	p.t.Fatalf("waited in vain until %s\n%s", what, p.log.text())
}

func client(jar http.CookieJar) *http.Client {
	return &http.Client{Jar: jar, Transport: insecure.Clone(), CheckRedirect: func(r *http.Request, _ []*http.Request) error {
		return nil
	}}
}

// person is a browser.
type person struct {
	p    *panel
	http *http.Client
	csrf string
}

func (p *panel) signIn(who string) *person {
	p.t.Helper()
	jar, _ := cookiejar.New(nil)
	b := &person{p: p, http: client(jar)}
	if who == "" {
		return b
	}
	res, page := b.do("GET", p.url+"/auth/login", "", nil)
	if res.StatusCode != 200 || !strings.Contains(page, "Development sign-in") {
		p.t.Fatal("no sign-in page", res.StatusCode, page)
	}
	res, page = b.do("GET", res.Request.URL.String()+"&as="+who, "", nil)
	if res.Request.URL.Path != "/" {
		p.t.Fatal(who, "is not signed in:", res.StatusCode, page)
	}
	var me struct{ Name, Role, CSRF string }
	if _, text := b.do("GET", p.url+"/api/me", "", nil); json.Unmarshal([]byte(text), &me) != nil || me.Name != who {
		p.t.Fatal(text)
	}
	b.csrf = me.CSRF
	return b
}

var named = regexp.MustCompile(`/api/(servers|tokens)/([a-z0-9-]+)`)

// do sends a request. The tests write a server's name in an address, and the panel gets its ID.
func (b *person) do(method, address, body string, headers map[string]string) (*http.Response, string) {
	b.p.t.Helper()
	return b.send(method, named.ReplaceAllStringFunc(address, func(s string) string {
		part := named.FindStringSubmatch(s)
		return "/api/" + part[1] + "/" + b.p.id(part[2])
	}), body, headers)
}

// id gives the ID of a server, and the name itself when there is no such server.
func (p *panel) id(name string) string {
	for _, v := range p.hub.Tokens() {
		if v.Name == name {
			return v.ID
		}
	}
	return name
}

func (b *person) send(method, address, body string, headers map[string]string) (*http.Response, string) {
	b.p.t.Helper()
	req, err := http.NewRequest(method, address, strings.NewReader(body))
	if err != nil {
		b.p.t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := b.http.Do(req)
	if err != nil {
		b.p.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res, string(raw)
}

func (b *person) ours() map[string]string {
	return map[string]string{"Origin": b.p.url, "Content-Type": "application/json", "X-CSRF-Token": b.csrf}
}

func (b *person) post(path, body string) (int, string) {
	b.p.t.Helper()
	res, text := b.do("POST", b.p.url+path, body, b.ours())
	return res.StatusCode, text
}

func (b *person) get(path string) (int, string) {
	b.p.t.Helper()
	res, text := b.do("GET", b.p.url+path, "", nil)
	return res.StatusCode, text
}

// everyone lists who may use each route. A route that is added without a line here fails the test.
var everyone = map[string]struct {
	role wire.Role
	body string
}{
	"GET /api/me":                                            {role: wire.Moderator},
	"GET /api/live":                                          {role: wire.Moderator},
	"POST /api/logout":                                       {role: wire.Moderator, body: `{}`},
	"GET /api/servers/{server}/accounts":                     {role: wire.Moderator},
	"GET /api/servers/{server}/suspects":                     {role: wire.Moderator},
	"GET /api/servers/{server}/accounts/{name}/avoids":       {role: wire.Moderator},
	"GET /api/servers/{server}/accounts/{name}/items/{hero}": {role: wire.Admin},
	"GET /api/servers/{server}/matches/{match}":              {role: wire.Moderator},
	"GET /api/servers/{server}/matches/{match}/tools":        {role: wire.Admin},
	"GET /api/servers/{server}/switches":                     {role: wire.Admin},
	"GET /api/servers/{server}/game-audit":                   {role: wire.Admin},
	"GET /api/servers/{server}/player-options":               {role: wire.Admin},
	"GET /api/servers/{server}/settings":                     {role: wire.Admin},

	"GET /api/servers/{server}/queues":        {role: wire.Admin},
	"GET /api/servers/{server}/queues/{card}": {role: wire.Admin},
	"GET /api/servers/{server}/arcade":        {role: wire.Admin},
	"GET /api/servers/{server}/season":        {role: wire.Admin},
	"GET /api/servers/{server}/rewards":       {role: wire.Admin},
	"GET /api/servers/{server}/changes":       {role: wire.Admin},

	"GET /api/servers/{server}/accounts/{name}/profile": {role: wire.Admin},

	"POST /api/servers/{server}/log":      {role: wire.Admin, body: `{}`},
	"POST /api/servers/{server}/invite":   {role: wire.Admin, body: `{}`},
	"POST /api/images/look":               {role: wire.Admin, body: `{}`},
	"GET /api/audit":                      {role: wire.Admin},
	"POST /api/audit/verify":              {role: wire.Admin, body: `{}`},
	"GET /api/tokens":                     {role: wire.Admin},
	"POST /api/tokens":                    {role: wire.Admin, body: `{"name":"tokyo","label":"Tokyo"}`},
	"POST /api/tokens/{server}":           {role: wire.Admin, body: `{}`},
	"POST /api/tokens/{server}/details":   {role: wire.Admin, body: `{"public":true}`},
	"POST /api/servers/{server}/actions/": {},

	"kick":             {role: wire.Moderator, body: `{"name":"kesk"}`},
	"silence":          {role: wire.Moderator, body: `{"name":"orrin","until":"7d","reason":"x"}`},
	"unsilence":        {role: wire.Moderator, body: `{"name":"orrin"}`},
	"suspend":          {role: wire.Moderator, body: `{"name":"tamsin","until":"7d","reason":"x"}`},
	"unsuspend":        {role: wire.Moderator, body: `{"name":"tamsin"}`},
	"ban":              {role: wire.Moderator, body: `{"name":"vael","reason":"x"}`},
	"unban":            {role: wire.Moderator, body: `{"name":"vael"}`},
	"end-match":        {role: wire.Moderator, body: `{"id":"%s"}`},
	"message":          {role: wire.Moderator, body: `{"name":"pike","kind":"notice","text":"hello"}`},
	"letter":           {role: wire.Moderator, body: `{"name":"pike","kind":"chat"}`},
	"unavoid":          {role: wire.Moderator, body: `{"name":"pike"}`},
	"ban-addresses":    {role: wire.Admin, body: `{"name":"halden","reason":"x"}`},
	"ban-address":      {role: wire.Admin, body: `{"name":"bracken","value":"203.0.113.9"}`},
	"challenge":        {role: wire.Admin, body: `{"name":"pike","value":"off"}`},
	"greet":            {role: wire.Admin, body: `{"name":"pike"}`},
	"item":             {role: wire.Admin, body: `{"name":"pike","value":"0x0250000000000001","on":true}`},
	"side":             {role: wire.Admin, body: `{"name":"pike","value":"attack"}`},
	"test-ban":         {role: wire.Admin, body: `{"name":"pike"}`},
	"level-all":        {role: wire.Admin, body: `{"level":50,"to":"Chicago"}`},
	"rank-all":         {role: wire.Admin, body: `{"queue":"all","sr":2500,"to":"Chicago"}`},
	"switch":           {role: wire.Admin, body: `{"kind":"OW174_FOG","value":"on"}`},
	"signins-clear":    {role: wire.Admin, body: `{}`},
	"bot-add":          {role: wire.Admin, body: `{"name":"%s","hero":"0x02E0000000000001","value":"enemy"}`},
	"bot-change":       {role: wire.Admin, body: `{"name":"kesk","bot":"0x00000101","kind":"hurt","percent":50}`},
	"bot-move":         {role: wire.Admin, body: `{"name":"kesk","bot":"0x00000101","at":"1,2,3"}`},
	"bot-press":        {role: wire.Admin, body: `{"name":"kesk","bot":"0x00000101","kind":"fire","seconds":1}`},
	"bots-remove":      {role: wire.Admin, body: `{"name":"kesk"}`},
	"player-hero":      {role: wire.Admin, body: `{"name":"kesk","hero":"0x02E0000000000001"}`},
	"player-move":      {role: wire.Admin, body: `{"name":"kesk","at":"1,2,3"}`},
	"player-face":      {role: wire.Admin, body: `{"name":"kesk","at":"1,2,3"}`},
	"player-heal":      {role: wire.Admin, body: `{"name":"kesk","percent":100}`},
	"player-ult":       {role: wire.Admin, body: `{"name":"kesk","percent":100}`},
	"player-cooldowns": {role: wire.Admin, body: `{"name":"kesk"}`},
	"time-left":        {role: wire.Admin, body: `{"name":"kesk","seconds":60}`},
	"join-match":       {role: wire.Admin, body: `{"name":"kesk","to":"pike","team":1}`},
	"start":            {role: wire.Admin, body: `{"name":"pike","map":"practice"}`},
	"rename":           {role: wire.Admin, body: `{"name":"pike","to":"Other"}`},
	"game-admin":       {role: wire.Admin, body: `{"name":"pike","on":true}`},
	"delete-account":   {role: wire.Admin, body: `{"name":"sable"}`},
	"create-account":   {role: wire.Admin, body: `{"name":"fresh","password":"a long password"}`},
	"password":         {role: wire.Admin, body: `{"name":"junob","password":"a long password"}`},
	"balance":          {role: wire.Admin, body: `{"name":"pike","level":50}`},
	"boxes":            {role: wire.Admin, body: `{"name":"pike","boxes":5,"box_type":7}`},
	"rank":             {role: wire.Admin, body: `{"name":"pike","queue":"all","sr":2500}`},
	"border":           {role: wire.Admin, body: `{"name":"pike","value":"off"}`},
	"items":            {role: wire.Admin, body: `{"name":"pike","hero":"Hero A","kind":"skin","on":true}`},
	"player-event":     {role: wire.Admin, body: `{"name":"pike","event":"off"}`},
	"comp-suspend":     {role: wire.Admin, body: `{"name":"pike","until":"season"}`},
	"comp-unsuspend":   {role: wire.Admin, body: `{"name":"pike"}`},
	"players-to-start": {role: wire.Admin, body: `{"players":2}`},
	"queue-maps":       {role: wire.Admin, body: `{"card":"0x0630000000000001","map":"all","on":true}`},
	"queue-only":       {role: wire.Admin, body: `{"card":"0x0630000000000001","map":"0x0800000000000001"}`},
	"queue-reset":      {role: wire.Admin, body: `{"card":"0x0630000000000001"}`},
	"force-map":        {role: wire.Admin, body: `{"map":"none"}`},
	"arcade-slot":      {role: wire.Admin, body: `{"slot":1,"card":"none"}`},
	"arcade-reset":     {role: wire.Admin, body: `{}`},
	"season":           {role: wire.Admin, body: `{"season":31}`},
	"economy":          {role: wire.Admin, body: `{"xp":2}`},
	"reward-create":    {role: wire.Admin, body: `{"code":"WELCOME","per_account":1,"credits":100}`},
	"reward-revoke":    {role: wire.Admin, body: `{"code":"OLD-CODE"}`},
	"limit":            {role: wire.Admin, body: `{"limit":50}`},
	"matches-per-core": {role: wire.Admin, body: `{"value":"1.25"}`},
	"chat-block":       {role: wire.Admin, body: `{"value":"a b"}`},
	"chat-stars":       {role: wire.Admin, body: `{"value":""}`},
	"replace-invite":   {role: wire.Admin, body: `{"value":"cyan-heron-77"}`},
	"event":            {role: wire.Admin, body: `{"event":"off"}`},
	"announce":         {role: wire.Admin, body: `{"text":"hello"}`},
	"backup":           {role: wire.Admin, body: `{}`},
	"restart":          {role: wire.Admin, body: `{"now":true}`},
	"update":           {role: wire.Admin, body: `{"digest":"` + fake.Digest("b7d03e1") + `"}`},
	"cancel":           {role: wire.Admin, body: `{}`},
}

// Catches: a route that lets somebody through who may not use it, for every route there is.
func TestEveryRouteAndRole(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	a.Stuck()
	routes := p.web.Routes()
	seen := map[string]bool{}
	people := map[string]*person{"nobody": p.signIn(""), "moderator": p.signIn("ivo"), "admin": p.signIn("mira")}
	kept := func() int { return len(a.Asked("")) }

	try := func(pattern string, who string) (int, string) {
		method, path, _ := strings.Cut(pattern, " ")
		key, body := pattern, everyone[pattern].body
		if name, ok := strings.CutPrefix(pattern, "POST /api/servers/{server}/actions/"); ok {
			key, body = name, everyone[name].body
			if name == "bot-add" { // whoever is still in a match by now
				list := p.view("chicago").PlayerList
				body = fmt.Sprintf(body, list[slices.IndexFunc(list, func(v hub.Player) bool { return v.Match != "" })].Account)
			}
			if name == "end-match" {
				body = fmt.Sprintf(body, p.view("chicago").MatchList[0].ID)
			}
		}
		if _, ok := everyone[key]; !ok {
			t.Fatalf("the route %q is not in this test's table", pattern)
		}
		seen[key] = true
		server := "chicago"
		if strings.HasPrefix(path, "/api/tokens/") {
			server = "tokyo"
		}
		b := people[who]
		if pattern == "POST /api/logout" && who != "nobody" {
			b = p.signIn(map[string]string{"moderator": "ivo", "admin": "mira"}[who])
		}
		res, text := b.do(method, p.url+strings.NewReplacer("{server}", server, "{name}", "pike", "{card}", "0x0630000000000001", "{hero}", "none", "{match}", fmt.Sprintf("%016X-%016X", 2, 0xA1)).Replace(path), body, b.ours())
		return res.StatusCode, text
	}
	role := func(pattern string) wire.Role {
		if name, ok := strings.CutPrefix(pattern, "POST /api/servers/{server}/actions/"); ok {
			return everyone[name].role
		}
		return everyone[pattern].role
	}

	for _, r := range routes {
		before := kept()
		if code, text := try(r, "nobody"); code != 401 {
			t.Errorf("%s with no session: %d %s", r, code, text)
		}
		code, text := try(r, "moderator")
		if role(r) == wire.Admin && code != 403 {
			t.Errorf("%s as a moderator: %d %s", r, code, text)
		}
		if role(r) == wire.Moderator && code >= 400 && r != "GET /api/live" {
			t.Errorf("%s as a moderator: %d %s", r, code, text)
		}
		if role(r) == wire.Admin {
			for _, q := range a.Asked("")[before:] {
				if q.Actor.Name == "ivo" {
					t.Errorf("%s: the agent was asked for a moderator: %+v", r, q)
				}
			}
		}
	}
	// The admin may do all of it. What changes the server for good comes last.
	last := []string{"tokens/{server}", "tokens/{server}/details", "actions/cancel", "actions/update", "actions/restart"}
	place := func(r string) int {
		return slices.IndexFunc(last, func(s string) bool { return strings.HasSuffix(r, s) })
	}
	slices.SortStableFunc(routes, func(x, y string) int { return place(x) - place(y) })
	for _, r := range routes {
		if strings.HasSuffix(r, "actions/cancel") || strings.HasSuffix(r, "actions/restart") {
			continue // an operation of its own below
		}
		if code, text := try(r, "admin"); code >= 400 && r != "GET /api/live" {
			t.Errorf("%s as an admin: %d %s", r, code, text)
		}
	}
	p.until("the update waits for matches", func() bool { o := p.view("chicago").Operation; return o != nil && o.Waiting > 0 })
	for _, name := range []string{"cancel", "restart"} {
		if code, text := people["admin"].post("/api/servers/chicago/actions/"+name, everyone[name].body); code != 200 {
			t.Errorf("%s as an admin: %d %s", name, code, text)
		}
		p.until("the operation is over", func() bool { return p.view("chicago").State == hub.Live })
	}
	for key := range everyone {
		if !seen[key] && !strings.HasSuffix(key, "/") {
			t.Errorf("%s is in the table and not in the panel", key)
		}
	}
}

// Catches: a change that another site makes in the name of a signed-in admin.
func TestForgedRequests(t *testing.T) {
	p := start(t)
	p.agent("chicago")
	mira := p.signIn("mira")
	path := p.url + "/api/servers/chicago/actions/kick"
	for name, change := range map[string]func(map[string]string){
		"no token":        func(h map[string]string) { delete(h, "X-CSRF-Token") },
		"a wrong token":   func(h map[string]string) { h["X-CSRF-Token"] = "x" },
		"no origin":       func(h map[string]string) { delete(h, "Origin") },
		"another origin":  func(h map[string]string) { h["Origin"] = "https://evil.example" },
		"the public site": func(h map[string]string) { h["Origin"] = "https://site.example" },
	} {
		h := mira.ours()
		change(h)
		if res, _ := mira.do("POST", path, `{"name":"kesk"}`, h); res.StatusCode != 403 {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	h := mira.ours()
	h["Content-Type"] = "text/plain"
	if res, _ := mira.do("POST", path, `{"name":"kesk"}`, h); res.StatusCode != 415 {
		t.Error("a form's content type:", res.StatusCode)
	}
	for _, origin := range []string{"", "https://evil.example"} {
		opts := &websocket.DialOptions{HTTPClient: mira.http, HTTPHeader: http.Header{}}
		if origin != "" {
			opts.HTTPHeader.Set("Origin", origin)
		}
		if ws, _, err := websocket.Dial(t.Context(), "wss"+strings.TrimPrefix(p.url, "https")+"/api/live", opts); err == nil {
			ws.CloseNow()
			t.Errorf("the live stream opens for the origin %q", origin)
		}
	}
}

func TestSignIn(t *testing.T) {
	p := start(t)
	cookies := func(b *person) map[string]*http.Cookie {
		m := map[string]*http.Cookie{}
		u, _ := url.Parse(p.url)
		for _, c := range b.http.Jar.Cookies(u) {
			m[c.Name] = c
		}
		return m
	}
	authorize := func(b *person) string {
		res, _ := b.do("GET", p.url+"/auth/login", "", nil)
		return res.Request.URL.String()
	}
	// callback signs in up to the point where the browser would come back, and gives that address.
	callback := func(b *person, who string) string {
		c := *b.http
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		res, err := c.Get(authorize(b) + "&as=" + who)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.Header.Get("Location")
	}
	signedIn := func(b *person) bool { code, _ := b.get("/api/me"); return code == 200 }

	b := p.signIn("")
	if res, text := b.do("GET", callback(b, "guest"), "", nil); res.StatusCode != 403 || !strings.Contains(text, "Only staff") || signedIn(b) {
		t.Error("somebody in neither group:", res.StatusCode, text)
	}
	b = p.signIn("")
	good := callback(b, "mira")
	if res, _ := b.do("GET", strings.Replace(good, "state=", "state=x", 1), "", nil); res.StatusCode != 400 || signedIn(b) {
		t.Error("a wrong state was taken")
	}
	b = p.signIn("")
	if res, _ := b.do("GET", good, "", nil); res.StatusCode != 400 || signedIn(b) {
		t.Error("somebody else's callback was taken")
	}
	authorize(b)
	if res, _ := b.do("GET", good, "", nil); res.StatusCode != 400 || signedIn(b) {
		t.Error("a callback of another sign-in was taken")
	}
	p.idp.Nonce = "not the one"
	b = p.signIn("")
	if res, _ := b.do("GET", callback(b, "mira"), "", nil); res.StatusCode != 400 || signedIn(b) {
		t.Error("a token with a wrong nonce was taken")
	}
	p.idp.Nonce = ""
	// A code that is used without the verifier it was asked for with: somebody else's code, or a stolen one.
	b = p.signIn("")
	good = callback(b, "mira")
	site, _ := url.Parse(p.url)
	login := cookies(b)["__Host-panel_login"]
	parts := strings.Split(login.Value, ".")
	wrong := strings.Join([]string{parts[0], parts[1], oauth2.GenerateVerifier()}, ".")
	b.http.Jar.SetCookies(site, []*http.Cookie{{Name: login.Name, Value: wrong, Path: "/", Secure: true}})
	if res, _ := b.do("GET", good, "", nil); res.StatusCode != 400 || signedIn(b) {
		t.Error("a code was taken with a wrong PKCE verifier:", res.StatusCode)
	}
	if !strings.Contains(p.log.text(), "the provider refused the code: invalid_grant") {
		t.Error("it was not the verifier that was refused:", p.log.text())
	}
	b = p.signIn("")
	good = callback(b, "mira")
	res, err := (&http.Client{Transport: b.http.Transport, Jar: b.http.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(good)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	for _, c := range res.Cookies() {
		if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || !strings.HasPrefix(c.Name, "__Host-") || c.Path != "/" || c.Domain != "" {
			t.Errorf("the cookie %s is not guarded: %s", c.Name, c)
		}
	}
	if !signedIn(b) {
		t.Fatal("a right sign-in was refused")
	}
	if c := cookies(b); len(c) != 1 {
		t.Error("the sign-in's cookie stays:", c)
	}
	// The stolen database has no cookie in it.
	db, err := pgx.Connect(t.Context(), p.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	var row string
	if err := db.QueryRow(t.Context(), `SELECT sessions::text FROM sessions`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	for _, c := range cookies(b) {
		if strings.Contains(row, c.Value) {
			t.Error("the database has the session's cookie")
		}
	}
	// Signing out ends it on the server, not only in the browser.
	mira := p.signIn("mira")
	stolen := cookies(mira)
	if code, text := mira.post("/api/logout", `{}`); code != 200 || !strings.Contains(text, "/end") {
		t.Error(code, text)
	}
	thief := p.signIn("")
	for _, c := range stolen {
		if res, _ := thief.do("GET", p.url+"/api/me", "", map[string]string{"Cookie": c.Name + "=" + c.Value}); res.StatusCode != 401 {
			t.Error("a signed-out cookie still works")
		}
	}
}

// Catches: the invite code, a password or a token anywhere but in the one answer that is for it.
func TestSecretsStaySecret(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira, ivo := p.signIn("mira"), p.signIn("ivo")
	stream := &lines{}
	for _, b := range []*person{mira, ivo} {
		ws, _, err := websocket.Dial(t.Context(), "wss"+strings.TrimPrefix(p.url, "https")+"/api/live", &websocket.DialOptions{HTTPClient: b.http, HTTPHeader: http.Header{"Origin": {p.url}}})
		if err != nil {
			t.Fatal(err)
		}
		ws.SetReadLimit(1 << 20)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				_, raw, err := ws.Read(t.Context())
				if err != nil {
					return
				}
				_, _ = stream.Write(raw)
			}
		}()
		t.Cleanup(func() { ws.CloseNow(); <-done })
	}
	res, text := mira.do("POST", p.url+"/api/servers/chicago/invite", `{}`, mira.ours())
	if res.StatusCode != 200 || !strings.Contains(text, inviteCode) || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal(res.StatusCode, text, res.Header)
	}
	if code, text := ivo.post("/api/servers/chicago/invite", `{}`); code != 403 || strings.Contains(text, inviteCode) {
		t.Error("a moderator got to the code:", code, text)
	}
	const replaced, password = "cyan-heron-77", "correct horse battery"
	for action, body := range map[string]string{"replace-invite": `{"value":"` + replaced + `"}`, "create-account": `{"name":"fresh","password":"` + password + `"}`} {
		if code, text := mira.post("/api/servers/chicago/actions/"+action, body); code != 200 || strings.Contains(text, replaced) || strings.Contains(text, password) {
			t.Error(action, code, text)
		}
	}
	_, made := mira.post("/api/tokens", `{"name":"tokyo","label":"Tokyo"}`)
	var token struct{ Token string }
	if err := json.Unmarshal([]byte(made), &token); err != nil || len(token.Token) < 32 {
		t.Fatal(made)
	}
	if got := a.Asked("secrets.read"); len(got) != 1 || got[0].Actor != (wire.Actor{Name: "mira", Role: wire.Admin}) {
		t.Errorf("the agent was asked %+v", got)
	}
	time.Sleep(300 * time.Millisecond)

	everything := map[string]string{"log": p.log.text(), "live stream": stream.text()}
	for _, path := range []string{"/api/audit", "/api/servers/chicago/settings", "/api/tokens", "/api/public/status", "/api/servers/chicago/accounts"} {
		_, everything[path] = mira.get(path)
	}
	db, err := pgx.Connect(t.Context(), p.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	for _, table := range []string{"audit", "servers", "sessions", "operations", "backups", "gains", "images"} {
		var all string
		if err := db.QueryRow(t.Context(), `SELECT coalesce(string_agg(x::text, ' '), '') FROM `+table+` x`).Scan(&all); err != nil {
			t.Fatal(err)
		}
		everything["table "+table] = all
	}
	secrets := map[string]string{"invite code": inviteCode, "new invite code": replaced, "password": password, "token": token.Token, "client secret": p.idp.ClientSecret}
	for i, access := range p.idp.Tokens() {
		secrets[fmt.Sprint("access token ", i)] = access
	}
	if len(secrets) < 7 {
		t.Fatal("there are no access tokens to look for")
	}
	for where, text := range everything {
		for name, secret := range secrets {
			if strings.Contains(text, secret) || strings.Contains(text, hex.EncodeToString([]byte(secret))) {
				t.Errorf("the %s is in the %s", name, where)
			}
		}
	}
	if !strings.Contains(everything["/api/audit"], "Showed the invite code") {
		t.Error("the audit log does not say that the code was shown")
	}
	if !strings.Contains(stream.text(), `"kesk"`) {
		t.Error("the live stream was not looked at")
	}
}

// Catches: a figure for admins in what a moderator's browser gets.
func TestModeratorsView(t *testing.T) {
	p := start(t)
	p.agent("chicago")
	raw, _ := json.Marshal(p.hub.Views(wire.Moderator))
	for _, key := range []string{`"machine"`, `"backup"`, `"update"`, `"error"`, `"last_operation"`, "steal", "disk"} {
		if strings.Contains(string(raw), key) {
			t.Errorf("a moderator gets %s", key)
		}
	}
}

// Catches: a server whose address changes with its name, and two servers of one name that are taken for each other.
func TestServerIDs(t *testing.T) {
	p := start(t)
	p.agent("chicago")
	p.agent("chicago-2")
	mira, ivo, id := p.signIn("mira"), p.signIn("ivo"), p.id("chicago")
	get := func(server string) int {
		res, _ := mira.send("GET", p.url+"/api/servers/"+server+"/accounts", "", nil)
		return res.StatusCode
	}
	if v := p.view("chicago"); v.ID != id || id == p.id("chicago-2") || get(id) != 200 {
		t.Fatalf("the ID is %q, the view has %q", id, v.ID)
	}
	for _, other := range []string{"chicago", "Chicago", strings.ToUpper(id) + "0", "nowhere"} {
		if code := get(other); code != 404 {
			t.Errorf("%s: %d", other, code)
		}
	}
	for _, body := range []string{`{}`, `{"label":""}`, `{"label":"a\nb"}`, `{"label":"` + strings.Repeat("a", 41) + `"}`, `{"label":"A","public":true}`, `{"name":"other"}`, `{"id":"other"}`} {
		if code, text := mira.post("/api/tokens/chicago/details", body); code != 400 {
			t.Errorf("%s: %d %s", body, code, text)
		}
	}
	if code, _ := ivo.post("/api/tokens/chicago/details", `{"label":"Ours"}`); code != 403 {
		t.Error("a moderator renamed a server:", code)
	}
	if code, text := mira.post("/api/tokens/chicago/details", `{"label":"Chicago-2"}`); code != 200 { // as the other one
		t.Fatal(code, text)
	}
	if v := p.view("chicago"); v.Label != "Chicago-2" || v.ID != id || get(id) != 200 {
		t.Errorf("%q, %q", v.Label, v.ID)
	}
	if _, text := mira.get("/api/audit"); !strings.Contains(text, "Renamed the server to Chicago-2") {
		t.Error(text)
	}
}

// Catches: alerts, an offer to update or a place in the players' history for a server that is deleted after some hours.
func TestTemporaryServer(t *testing.T) {
	p := start(t)
	p.agent("chicago")
	mira := p.signIn("mira")
	if code, text := mira.post("/api/tokens", `{"name":"test","label":"Test","temporary":true}`); code != 200 {
		t.Fatal(code, text)
	}
	for _, v := range p.hub.Tokens() {
		if v.Temporary != (v.Name == "test") {
			t.Errorf("%+v", v)
		}
	}
	metrics := func() string {
		w := httptest.NewRecorder()
		p.internal.ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
		return w.Body.String()
	}
	if strings.Contains(metrics(), `server="test"`) {
		t.Error("a temporary server has figures, which set off alerts")
	}
	if code, text := mira.post("/api/tokens/chicago/details", `{"temporary":true}`); code != 200 {
		t.Fatal(code, text)
	}
	if v := p.view("chicago"); v == nil || !v.Temporary || v.Update != nil || strings.Contains(metrics(), `server="chicago"`) {
		t.Errorf("%+v", v)
	}
	if code, text := mira.post("/api/servers/chicago/actions/kick", `{"name":"kesk"}`); code != 200 {
		t.Error("it cannot be managed:", code, text)
	}
}

// Catches: the "<set>" of an agent from before 0.4.1 shown as the invite code.
func TestMaskedInvite(t *testing.T) {
	p := start(t)
	p.agent("chicago").Masked = true
	mira := p.signIn("mira")
	if code, text := mira.post("/api/servers/chicago/invite", `{}`); code < 400 || strings.Contains(text, "set>") || !strings.Contains(text, "Replace it") {
		t.Error(code, text)
	}
}

func TestPublicStatus(t *testing.T) {
	p := start(t)
	p.agent("chicago")
	p.agent("staging")
	visitor, mira := p.signIn(""), p.signIn("mira")
	// Nobody sees a server that an admin did not put there, whatever its agent does.
	for path, want := range map[string]int{"": 200, "/chicago": 404} {
		if res, text := visitor.do("GET", p.url+"/api/public/status"+path, "", nil); res.StatusCode != want || strings.Contains(text, "hicago") {
			t.Error(path, res.StatusCode, text)
		}
	}
	for path, want := range map[string]int{"chicago": 200, "nowhere": 404} {
		if code, text := mira.post("/api/tokens/"+path+"/details", `{"public":true}`); code != want {
			t.Error(path, code, text)
		}
	}
	if code, _ := mira.post("/api/tokens/chicago/details", `{}`); code != 400 {
		t.Error("nothing was said, and something was done:", code)
	}
	if err := p.hub.Add(t.Context(), "hidden", "Never connected", auth.Random(), false); err != nil {
		t.Fatal(err)
	}
	b := p.signIn("")
	res, text := b.do("GET", p.url+"/api/public/status", "", map[string]string{"Origin": "https://evil.example"})
	if want := `{"servers":[{"name":"Chicago","live":true,"players":37,"matches":4,"version":"v1.0.8","updated":null}]}`; text != want {
		t.Errorf("%s\nwant %s", text, want)
	}
	// The page of one server asks for that server alone.
	if _, text := b.do("GET", p.url+"/api/public/status/chicago", "", nil); text != `{"name":"Chicago","live":true,"players":37,"matches":4,"version":"v1.0.8","updated":null}` {
		t.Error(text)
	}
	for _, name := range []string{"hidden", "staging", "nowhere"} {
		if res, text := b.do("GET", p.url+"/api/public/status/"+name, "", nil); res.StatusCode != 404 || strings.Contains(text, "Never") {
			t.Error(name, res.StatusCode, text)
		}
	}
	h := res.Header
	if h.Get("Access-Control-Allow-Origin") != "https://site.example" || h.Get("Cache-Control") != "public, max-age=15" || h.Get("Set-Cookie") != "" || h.Get("Access-Control-Allow-Credentials") != "" {
		t.Error(h)
	}
	if code, text := mira.post("/api/tokens/chicago/details", `{"public":false}`); code != 200 {
		t.Error(code, text)
	}
	if _, text := b.do("GET", p.url+"/api/public/status", "", nil); text != `{"servers":[]}` {
		t.Error("it is still there:", text)
	}
	if _, text := mira.get("/api/audit"); !strings.Contains(text, "Put the server on the public page") || !strings.Contains(text, "Took the server off the public page") {
		t.Error(text)
	}
	for range 200 {
		res, _ = b.do("GET", p.url+"/api/public/status", "", nil)
	}
	if res.StatusCode != 429 {
		t.Error("there is no limit")
	}
}

func TestPages(t *testing.T) {
	p := start(t)
	b := p.signIn("")
	for path, want := range map[string]int{"/": 200, "/servers/chicago": 200, "/_app/immutable/x.js": 200, "/missing.js": 404, "/api/nothing": 404, "/../../etc/passwd": 200, "/healthz": 200, "/metrics": 200} {
		res, text := b.do("GET", p.url+path, "", nil)
		if res.StatusCode != want {
			t.Errorf("%s: %d", path, res.StatusCode)
		}
		csp := res.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") || strings.Contains(csp, "http") {
			t.Errorf("%s: the policy is %q", path, csp)
		}
		if strings.Contains(text, "aethyrwatch_") || strings.Contains(text, "root:") {
			t.Errorf("%s shows what it must not", path)
		}
	}
	if res, _ := b.do("POST", p.url+"/", "", nil); res.StatusCode != 405 {
		t.Error(res.StatusCode)
	}
}

func TestInternalPort(t *testing.T) {
	p := start(t)
	p.agent("chicago")
	if err := p.hub.Add(t.Context(), "silent", "Silent", auth.Random(), false); err != nil {
		t.Fatal(err)
	}
	get := func(path string) string {
		w := httptest.NewRecorder()
		p.internal.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Errorf("%s: %d", path, w.Code)
		}
		return w.Body.String()
	}
	get("/healthz")
	get("/readyz")
	text := get("/metrics")
	for _, name := range []string{"agent_connected", "server_up", "players", "matches", "searching", "signed_in", "waiting", "login_limit", "ticks_total", "ticks_skipped_total", "matches_refused_total",
		"host_cpu_percent", "host_steal_percent", "host_load1", "host_memory_total_bytes", "host_memory_available_bytes", "server_memory_bytes", "disk_total_bytes", "disk_free_bytes",
		"backup_stored_age_seconds", "operation_running"} {
		if !strings.Contains(text, "\naethyrwatch_"+name+`{server="chicago"} `) {
			t.Errorf("there is no %s", name)
		}
	}
	for _, want := range []string{`aethyrwatch_server_info{server="chicago",release="v1.0.8",commit=""} 1`, `aethyrwatch_agent_connected{server="silent"} 0`, "# TYPE aethyrwatch_ticks_total counter", "# TYPE aethyrwatch_players gauge",
		`aethyrwatch_host_memory_total_bytes{server="chicago"} 1.6e+10`} {
		if !strings.Contains(text, want) {
			t.Errorf("there is no %s", want)
		}
	}
	if strings.Contains(text, "import_open") {
		t.Error("an import is open that nobody looked for")
	}
	// Catches: news in Discord of an update that is not there, or none of one that is.
	if ready := strings.Contains(text, `aethyrwatch_update_ready{server="chicago",release="`); ready != (p.view("chicago").Update != nil) {
		t.Errorf("update_ready is %t", ready)
	}
	if strings.Count(text, `server="silent"`) != 1 {
		t.Error("a silent server has more than one figure")
	}
}

func TestAgentEndpoint(t *testing.T) {
	p := start(t)
	good := auth.Random()
	other := auth.Random()
	for name, token := range map[string]string{"chicago": good, "frankfurt": other} {
		if err := p.hub.Add(t.Context(), name, name, token, false); err != nil {
			t.Fatal(err)
		}
	}
	dial := func(server, token string) (*websocket.Conn, int) {
		h := http.Header{"X-Aethyrwatch-Server": {server}}
		if token != "" {
			h.Set("Authorization", "Bearer "+token)
		}
		ws, res, err := websocket.Dial(t.Context(), "wss"+strings.TrimPrefix(p.url, "https")+"/api/agent/v1/connect", &websocket.DialOptions{HTTPClient: client(nil), HTTPHeader: h})
		if err != nil {
			return nil, res.StatusCode
		}
		t.Cleanup(func() { ws.CloseNow() })
		return ws, 101
	}
	for name, try := range map[string][2]string{"no token": {"chicago", ""}, "a wrong one": {"chicago", auth.Random()}, "another server's": {"chicago", other}, "an unknown server": {"tokyo", good}, "no server": {"", good}} {
		if _, code := dial(try[0], try[1]); code != 401 {
			t.Errorf("%s: %d", name, code)
		}
	}
	send := func(ws *websocket.Conn, text string) {
		if err := ws.Write(t.Context(), websocket.MessageText, []byte(text)); err != nil {
			t.Error(err)
		}
	}
	closed := func(ws *websocket.Conn) bool {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		_, _, err := ws.Read(ctx)
		return err != nil && ctx.Err() == nil
	}
	first, _ := dial("chicago", good)
	send(first, `{"type":"hello","data":{"protocol":1,"server":"chicago"}}`)
	send(first, `{"type":"status","data":{"server":{"up":true,"players":3}}}`)
	p.until("the first agent is there", func() bool { v := p.view("chicago"); return v != nil && v.State == hub.Live })
	second, _ := dial("chicago", good)
	send(second, `{"type":"hello","data":{"protocol":1,"server":"chicago"}}`)
	if !closed(first) {
		t.Error("two connections for one server")
	}
	send(second, `{"type":"something from a newer agent","data":1}`)
	send(second, `{"type":"status","data":{"server":{"up":true,"players":4}}}`)
	p.until("the second agent is heard", func() bool { return p.view("chicago").Players == 4 })
	// A new token ends the old one's connection.
	if err := p.hub.Rotate(t.Context(), "chicago", auth.Random()); err != nil {
		t.Fatal(err)
	}
	if !closed(second) {
		t.Error("the old token's connection goes on")
	}
	if _, code := dial("chicago", good); code != 401 {
		t.Error("the old token still works")
	}
	if v := p.view("chicago"); v.State != hub.Offline || v.Players != 4 {
		t.Errorf("the last known values are gone: %+v", v)
	}
	for name, text := range map[string]string{"another server's name": `{"type":"hello","data":{"protocol":1,"server":"chicago"}}`, "no hello": `{"type":"status","data":{}}`, "no message": `x`} {
		ws, _ := dial("frankfurt", other)
		send(ws, text)
		if !closed(ws) {
			t.Error(name, "was taken")
		}
	}
	ws, _ := dial("frankfurt", other)
	send(ws, `{"type":"hello","data":{"protocol":1,"server":"frankfurt"}}`)
	_ = ws.Write(t.Context(), websocket.MessageText, bytes.Repeat([]byte("x"), wire.MaxFromAgent+1))
	if !closed(ws) {
		t.Error("a message without a limit was taken")
	}
	if strings.Contains(p.log.text(), good) || strings.Contains(p.log.text(), other) {
		t.Error("a token is in the log")
	}
}

// Catches: a lost answer shown as a failure or tried again, and an entry without a result.
func TestLostAnswer(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira := p.signIn("mira")
	a.Drop("account.kick")
	code, text := mira.post("/api/servers/chicago/actions/kick", `{"name":"kesk"}`)
	if code != 504 || !strings.Contains(text, "not known") {
		t.Error(code, text)
	}
	time.Sleep(time.Second) // the agent is back
	n := 0
	for _, r := range a.Asked("act") {
		if raw, _ := r.Args.(json.RawMessage); strings.Contains(string(raw), "account.kick") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the kick was sent %d times", n)
	}
	if _, text := mira.get("/api/audit"); !strings.Contains(text, `"text":"Kicked kesk","detail":"the result is not known","result":"unknown"`) {
		t.Error(text)
	}
}

func TestOffline(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira := p.signIn("mira")
	a.Token = "gone"
	a.Drop("")
	p.until("the server is offline", func() bool { return p.view("chicago").State == hub.Offline })
	if code, text := mira.post("/api/servers/chicago/actions/kick", `{"name":"kesk"}`); code != 503 || !strings.Contains(text, "nothing was sent") {
		t.Error(code, text)
	}
	if v := p.view("chicago"); v.Players != 37 || v.Machine.CPUs != 8 {
		t.Error("the last known values are gone")
	}
	if err := p.hub.Describe(t.Context(), "chicago", store.Describe{Public: new(true)}); err != nil {
		t.Fatal(err)
	}
	if pub := p.hub.Public(""); pub[0].Live || pub[0].Players != nil {
		t.Errorf("%+v", pub)
	}
}

func TestInput(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira := p.signIn("mira")
	before := len(a.Asked("act"))
	for action, bodies := range map[string][]string{
		"kick":             {``, `{}`, `{"name":""}`, `{"name":"a\nb"}`, `{"name":"a","more":1}`, `[]`, `{"name":"` + strings.Repeat("a", 65) + `"}`, `{"name":"` + strings.Repeat("a", 20<<10) + `"}`},
		"suspend":          {`{"name":"a"}`, `{"name":"a","until":"permanent"}`, `{"name":"a","until":"0d"}`, `{"name":"a","until":"1d2h"}`, `{"name":"a","until":"-1d"}`},
		"silence":          {`{"name":"a","until":"forever"}`, `{"name":"a","until":"1d","reason":"` + strings.Repeat("a", 501) + `"}`},
		"end-match":        {`{"id":"1"}`, `{}`},
		"rename":           {`{"name":"a","to":"1abc"}`, `{"name":"a","to":"ab"}`},
		"create-account":   {`{"name":"abc","password":"short"}`, `{"name":"a b c","password":"long enough"}`},
		"limit":            {`{"limit":-1}`, `{"limit":1.5}`, `{"limit":100001}`},
		"matches-per-core": {`{"value":"3"}`, `{"value":""}`},
		"replace-invite":   {`{"value":""}`, `{"value":"with space"}`, `{"value":"short"}`},
		"announce":         {`{"text":" "}`, `{"text":"a\nb"}`, `{"text":"` + strings.Repeat("ü", 513) + `"}`},
		"event":            {`{}`},
		"update":           {`{}`, `{"digest":"` + fake.Digest("a41f2c9") + `"}`},
		"cancel":           {`{}`},
		"balance":          {`{"name":"a"}`, `{"level":5}`, `{"name":"a","level":0}`, `{"name":"a","level":10000}`, `{"name":"a","credits":-1}`, `{"name":"a","credits":2147483648}`, `{"name":"a","level":"5"}`, `{"name":"a","level":5,"comp_points":-1}`},
		"boxes":            {`{"name":"a"}`, `{"name":"a","boxes":1001}`, `{"name":"a","boxes":-1001}`, `{"name":"a","boxes":1,"box_type":8}`},
		"rank":             {`{"name":"a","queue":"tank"}`, `{"name":"a","queue":"tank","sr":5001}`, `{"name":"a","queue":"flex","sr":5}`, `{"name":"a","sr":5}`},
		"border":           {`{"name":"a"}`, `{"name":"a","value":"0"}`, `{"name":"a","value":"x"}`},
		"items":            {`{}`, `{"name":"a","kind":"everything"}`, `{"name":"a","hero":"a\nb"}`},
		"player-event":     {`{"name":"a"}`, `{"event":"off"}`},
		"comp-suspend":     {`{"name":"a"}`, `{"name":"a","until":"permanent"}`},
	} {
		for _, body := range bodies {
			if code, text := mira.post("/api/servers/chicago/actions/"+action, body); code != 400 {
				t.Errorf("%s %.60s: %d %s", action, body, code, text)
			}
		}
	}
	for _, r := range a.Asked("act")[before:] {
		if r.Actor.Name == "mira" {
			t.Errorf("the agent was asked %+v", r)
		}
	}
	if code, _ := mira.post("/api/servers/nowhere/actions/kick", `{"name":"a"}`); code != 404 {
		t.Error("an unknown server:", code)
	}
}

// Catches: an update that the summary forbids, sent all the same.
func TestUpdateRules(t *testing.T) {
	p := start(t)
	a := p.agent("chicago")
	mira := p.signIn("mira")
	try := func(id, more string) (int, string) {
		p.registry.Publish(id)
		if code, text := mira.post("/api/images/look", `{}`); code != 200 {
			t.Fatal(text)
		}
		return mira.post("/api/servers/chicago/actions/update", `{"digest":"`+fake.Digest(id)+`"`+more+`}`)
	}
	if code, text := try("e90d17b", `,"launcher":true`); code != 400 || !strings.Contains(text, "data pack") {
		t.Error("blocked:", code, text)
	}
	if code, text := try("0000000", `,"launcher":true`); code != 400 || !strings.Contains(text, "cannot be installed") {
		t.Error("no label:", code, text)
	}
	if code, text := try("c52e8f0", ``); code != 400 || !strings.Contains(text, "launcher") {
		t.Error("a new launcher, not confirmed:", code, text)
	}
	if len(a.Asked("server.update")) != 0 {
		t.Fatal("the agent was asked")
	}
	if code, text := try("c52e8f0", `,"launcher":true`); code != 200 {
		t.Error("a new launcher, confirmed:", code, text)
	}
	p.until("the update is over", func() bool { return p.view("chicago").Last != nil })
	v := p.view("chicago")
	var keys []string
	for _, s := range v.Last.Steps {
		keys = append(keys, s.Key)
	}
	if got := strings.Join(keys, " "); got != "download backup hold wait swap check open" || !v.Last.OK || v.Last.New != "c52e8f0" || v.Last.Matches != 4 {
		t.Errorf("%s %+v", got, v.Last)
	}
	// Everybody went home: that is an empty list, and not one that is unknown.
	p.until("nobody is there", func() bool {
		v := p.view("chicago")
		return v.PlayerList != nil && len(v.PlayerList) == 0 && v.Players == 0
	})
	p.until("the audit log has its end", func() bool {
		_, text := mira.get("/api/audit?who=agent")
		return strings.Contains(text, "Update to c52e8f0 finished")
	})
	if err := p.hub.Describe(t.Context(), "chicago", store.Describe{Public: new(true)}); err != nil {
		t.Fatal(err)
	}
	if pub := p.hub.Public(""); pub[0].Updated == nil {
		t.Error("the public page has no date")
	}
}
