package fake

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// Digest makes a digest that begins with a short name.
func Digest(id string) string { return "sha256:" + id + strings.Repeat("0", 64-len(id)) }

// Image gives the reference of a server image.
func Image(id string) string { return "ghcr.io/aethyriion/aethyrwatch-server@" + Digest(id) }

const signIn = `"sign_in":{"magic":"OWS3","protocol":1,"kinds":{"kindSignIn":1},"code":"c1"}`

// Labels are the versions there are, by the start of their digest.
var Labels = map[string]string{
	"90ce1d4": `{"schema":1,"version":"v1.0.7","commit":null,"from":"v1.0.6","changes":[],` + signIn + `,"pack":{"sha256":"5be1a02","ready":true,"problem":null}}`,
	"a41f2c9": `{"schema":1,"version":"v1.0.8","commit":null,"from":"v1.0.7","changes":[],` + signIn + `,"pack":{"sha256":"5be1a02","ready":true,"problem":null}}`,
	"b7d03e1": `{"schema":1,"version":"v1.0.9","commit":null,"from":"v1.0.8","changes":[
		{"key":"switches","what":"Switches","result":"changed","detail":"new: OW174_REJOIN_WAIT"},
		{"key":"texts","what":"Texts that the server sends","result":"changed","detail":"2 changed"},
		{"key":"acts","what":"Admin acts","result":"unknown","detail":"could not tell"}],` + signIn + `,"pack":{"sha256":"5be1a02","ready":true,"problem":null}}`,
	"c52e8f0": `{"schema":1,"version":"v1.1.0","commit":null,"from":"v1.0.8","changes":[
		{"key":"sign_in","what":"Sign-in protocol (OWS3)","result":"changed","detail":"protocol: 1 -> 2"},
		{"key":"acts","what":"Admin acts","result":"changed","detail":"new: card.copy"}],
		"sign_in":{"magic":"OWS3","protocol":2,"kinds":{"kindSignIn":1},"code":"c2"},"pack":{"sha256":"8c20d9f","ready":true,"problem":null}}`,
	"e90d17b": `{"schema":1,"version":"v1.2.0","commit":null,"from":"v1.0.8","changes":[
		{"key":"pack","what":"Data pack format","result":"changed","detail":"format: 1 -> 2"},
		{"key":"ports","what":"Ports","result":"unknown","detail":"could not tell"}],` + signIn + `,"pack":{"sha256":null,"ready":false,"problem":"The server reads format 2, and no pack of that format is made yet."}}`,
}

// Registry is a place where images are published.
type Registry struct {
	mu      sync.Mutex
	newest  string
	problem error
}

// Publish makes an image the newest one.
func (r *Registry) Publish(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.newest, r.problem = id, nil
}

// Refuse makes every look for a new version fail.
func (r *Registry) Refuse(problem error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.problem = problem
}

// Current implements images.Source.
func (r *Registry) Current(context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.problem != nil {
		return "", r.problem
	}
	if r.newest == "" {
		return "", errors.New("nothing is published")
	}
	return Digest(r.newest), nil
}

// Read implements images.Source.
func (r *Registry) Read(_ context.Context, digest string) (int64, string, error) {
	return 412_000_000, Labels[strings.TrimPrefix(digest, "sha256:")[:7]], nil
}
