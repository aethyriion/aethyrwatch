package images

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/limit"
	"github.com/aethyriion/aethyrwatch/panel/internal/store"
)

const (
	labelName  = "gg.aethyrwatch.release"
	currentTag = "current"
	accept     = "application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"
	maxBody    = 4 << 20
	lookEvery  = 5 * time.Minute
)

var digestForm = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Source is where images are published.
type Source interface {
	// Current gives the digest of the newest version.
	Current(ctx context.Context) (string, error)
	// Read gives an image's label and its size to download. An image without a label is no error.
	Read(ctx context.Context, digest string) (size int64, label string, err error)
}

// Problem is why no new version can be found, in words for an admin. Trying again does not help.
type Problem string

func (p Problem) Error() string { return string(p) }

// Registry reads a container registry: without a credential, or with one that may only read.
type Registry struct {
	HTTP        *http.Client
	base        string // https://ghcr.io
	name        string // owner/image
	user, token string // empty: a public image
}

// credentialHost is the only registry that gets the credential.
const credentialHost = "ghcr.io"

// NewRegistry takes a repository such as ghcr.io/owner/image. user and token are empty for a public one.
func NewRegistry(repository, user, token string) (*Registry, error) {
	host, name, ok := strings.Cut(repository, "/")
	if !ok || host == "" || name == "" || strings.ContainsAny(repository, "@:? ") {
		return nil, errors.New("IMAGE_REPOSITORY must look like ghcr.io/owner/image")
	}
	if token != "" && host != credentialHost {
		return nil, errors.New("REGISTRY_TOKEN is only for images on " + credentialHost)
	}
	return &Registry{HTTP: &http.Client{Timeout: 30 * time.Second, CheckRedirect: redirect}, base: "https://" + host, name: name, user: user, token: token}, nil
}

// redirect follows the registry to where it keeps its files, and sends no authorization there. Go drops it by itself for most
// hosts, but not for one below the registry's own. The credential goes to an address that is never followed: see pullToken.
func redirect(req *http.Request, via []*http.Request) error {
	first := via[0].URL
	switch {
	case len(via) >= 5:
		return errors.New("too many redirects")
	case strings.HasPrefix(via[0].Header.Get("Authorization"), "Basic "):
		return http.ErrUseLastResponse
	case first.Scheme == "https" && req.URL.Scheme != "https":
		return errors.New("a redirect to an address without https")
	case req.URL.Host != first.Host || req.URL.Scheme != first.Scheme:
		req.Header.Del("Authorization")
	}
	return nil
}

// refused says why the registry shows nothing.
func (r *Registry) refused(status int) error {
	switch {
	case status == http.StatusNotFound:
		return Problem("The registry shows no image " + r.name + " with the tag " + currentTag + ". Either none is published yet, or the panel may not see it.")
	case r.token == "":
		return Problem("The registry refuses to show the image " + r.name + " to everybody, and the panel has no credential for it. Set REGISTRY_USERNAME and REGISTRY_TOKEN, or make the image public.")
	}
	return Problem("The registry refuses the panel’s credential for the image " + r.name + ". REGISTRY_TOKEN may have expired, or may not read this package.")
}

func (r *Registry) do(ctx context.Context, method, path string) (http.Header, []byte, error) {
	token, err := r.pullToken(ctx)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, r.base+"/v2/"+r.name+path, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", accept)
	return r.send(req)
}

func (r *Registry) send(req *http.Request) (http.Header, []byte, error) {
	res, err := r.HTTP.Do(req)
	if err != nil {
		if e, ok := errors.AsType[*url.Error](err); ok {
			err = e.Err // the error itself has the address, and a signature can be in that
		}
		return nil, nil, fmt.Errorf("the registry does not answer: %w", err)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		if res.Request.URL.Host == req.URL.Host {
			return nil, nil, r.refused(res.StatusCode)
		}
	}
	if res.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("the registry answered %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err == nil && len(body) > maxBody {
		err = errors.New("the registry's answer is too large")
	}
	return res.Header, body, err
}

// pullToken gets a token that can only read this image, for a few minutes. Nothing else is sent the credential.
func (r *Registry) pullToken(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.base+"/token?"+url.Values{"scope": {"repository:" + r.name + ":pull"}}.Encode(), nil)
	if err != nil {
		return "", err
	}
	if r.token != "" {
		req.SetBasicAuth(r.user, r.token)
	}
	_, body, err := r.send(req)
	if err != nil {
		return "", err
	}
	var t struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(body, &t) != nil || t.Token == "" {
		return "", errors.New("the registry gave no token")
	}
	return t.Token, nil
}

// Current implements Source.
func (r *Registry) Current(ctx context.Context) (string, error) {
	h, _, err := r.do(ctx, http.MethodHead, "/manifests/"+currentTag)
	if err != nil {
		return "", err
	}
	d := h.Get("Docker-Content-Digest")
	if !digestForm.MatchString(d) {
		return "", errors.New("the registry gave no digest")
	}
	return d, nil
}

// content reads something by its digest, and checks that it is what the digest says.
func (r *Registry) content(ctx context.Context, path, digest string, into any) error {
	_, body, err := r.do(ctx, http.MethodGet, path+digest)
	if err != nil {
		return err
	}
	if h := sha256.Sum256(body); "sha256:"+hex.EncodeToString(h[:]) != digest {
		return errors.New("the registry's answer does not fit its digest")
	}
	return json.Unmarshal(body, into)
}

// Read implements Source.
func (r *Registry) Read(ctx context.Context, digest string) (int64, string, error) {
	type part struct {
		Digest string `json:"digest"`
		Size   int64  `json:"size"`
	}
	var manifest struct {
		Config part   `json:"config"`
		Layers []part `json:"layers"`
	}
	if !digestForm.MatchString(digest) {
		return 0, "", errors.New("that is not a digest")
	}
	if err := r.content(ctx, "/manifests/", digest, &manifest); err != nil {
		return 0, "", err
	}
	var config struct {
		Config struct {
			Labels map[string]string
		} `json:"config"`
	}
	if !digestForm.MatchString(manifest.Config.Digest) {
		return 0, "", errors.New("the image's manifest names no configuration")
	}
	if err := r.content(ctx, "/blobs/", manifest.Config.Digest, &config); err != nil {
		return 0, "", err
	}
	size := manifest.Config.Size
	for _, l := range manifest.Layers {
		size += l.Size
	}
	return size, config.Config.Labels[labelName], nil
}

// Watcher looks for new versions, and remembers every image it read.
type Watcher struct {
	Source  Source
	Store   *store.Store
	Log     *slog.Logger
	Changed func() // told when something new is known

	mu      sync.Mutex
	current string
	problem Problem // with the newest version; empty: none
	known   map[string]*Image
	wanted  map[string][]string // by server: the digests it named last and that are not known yet
	wake    chan struct{}       // a digest is wanted now
}

// NewWatcher makes a watcher. changed is told when something new is known.
func NewWatcher(source Source, s *store.Store, log *slog.Logger, changed func()) *Watcher {
	return &Watcher{Source: source, Store: s, Log: log, Changed: changed,
		known: map[string]*Image{}, wanted: map[string][]string{}, wake: make(chan struct{}, 1)}
}

// A server can name any digest. So each has room for a few, which only its own newer ones push out, and new ones do not make the
// panel ask the registry all the time.
const mostWanted = 3

var wakes = limit.Rate{Most: 10, Every: 30 * time.Second}

// Run looks every few minutes until ctx ends.
func (w *Watcher) Run(ctx context.Context) {
	var woken limit.Budget
	for {
		if err := w.Look(ctx); err != nil && ctx.Err() == nil {
			w.Log.Warn("the image registry cannot be read", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
			if wait := woken.Take(1, wakes); wait > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
		case <-time.After(lookEvery):
		}
	}
}

// Look asks for the newest version once, and reads the images that are not known yet.
func (w *Watcher) Look(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	digest, err := w.Source.Current(ctx)
	if err == nil {
		if _, err = w.read(ctx, digest); err == nil {
			w.mu.Lock()
			isNew := w.current != digest
			w.current = digest
			w.mu.Unlock()
			if isNew {
				w.Log.Info("a version is ready", "digest", digest)
				w.Changed()
			}
		}
	}
	w.note(err)
	w.mu.Lock()
	var wanted []string
	for _, list := range w.wanted {
		wanted = append(wanted, list...)
	}
	w.mu.Unlock()
	for _, d := range wanted {
		if _, err := w.read(ctx, d); err != nil {
			w.Log.Warn("an image that a server names cannot be read", "digest", d, "error", err)
			continue
		}
		w.Changed()
	}
	return err
}

// note keeps what an admin must do something about. Another failure says nothing about it, and the next look may go well.
func (w *Watcher) note(err error) {
	problem, is := errors.AsType[Problem](err)
	if err != nil && !is {
		return
	}
	w.mu.Lock()
	isNew := w.problem != problem
	w.problem = problem
	w.mu.Unlock()
	if isNew {
		w.Changed()
	}
}

// Problem says why no new version can be found, or nothing.
func (w *Watcher) Problem() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.problem)
}

func (w *Watcher) read(ctx context.Context, digest string) (*Image, error) {
	w.mu.Lock()
	i := w.known[digest]
	w.mu.Unlock()
	if i != nil {
		return i, nil
	}
	size, label, err := w.Store.Image(ctx, digest)
	if errors.Is(err, store.ErrNone) {
		if size, label, err = w.Source.Read(ctx, digest); err == nil {
			err = w.Store.SaveImage(ctx, digest, size, label)
		}
	}
	if err != nil {
		return nil, err
	}
	i = &Image{Digest: digest, Size: size, Label: ParseLabel(label)}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.known[digest] = i
	for server, list := range w.wanted {
		if list = slices.DeleteFunc(list, func(d string) bool { return d == digest }); len(list) == 0 {
			delete(w.wanted, server)
		} else {
			w.wanted[server] = list
		}
	}
	return i, nil
}

// Get gives an image that a server names. When it is not known yet, that is all it tells; the next look reads it.
func (w *Watcher) Get(server, digest string) *Image {
	w.mu.Lock()
	defer w.mu.Unlock()
	if i := w.known[digest]; i != nil {
		return i
	}
	if list := w.wanted[server]; digestForm.MatchString(digest) && !slices.Contains(list, digest) {
		w.wanted[server] = append(list[max(0, len(list)+1-mostWanted):len(list):len(list)], digest)
		select {
		case w.wake <- struct{}{}:
		default:
		}
	}
	return &Image{Digest: digest}
}

// Update gives what a server that runs digest can be updated to, or nil.
func (w *Watcher) Update(server, running string) *Update {
	if running == "" {
		return nil
	}
	old := w.Get(server, running)
	w.mu.Lock()
	next := w.known[w.current]
	w.mu.Unlock()
	if next == nil || next.Digest == running || older(next.Version(), old.Version()) { // the agent refuses an older one
		return nil
	}
	return Compare(old, next)
}
