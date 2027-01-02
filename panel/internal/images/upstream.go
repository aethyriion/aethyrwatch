package images

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Upstream knows whether a new OpenWatch version waits in a pull request, which .github/workflows/upstream.yml keeps. It asks
// GitHub without a sign-in, so the repository must be public. A nil one knows nothing.
type Upstream struct {
	HTTP *http.Client
	url  string

	mu      sync.Mutex
	version string
}

const (
	importBranch = "import/openwatch"
	askEvery     = 15 * time.Minute // GitHub answers 60 times an hour without a sign-in
)

var (
	repositoryForm = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)
	titleForm      = regexp.MustCompile(`\bv\d{1,6}\.\d{1,6}\.\d{1,6}$`)
)

// NewUpstream takes owner/name, or nothing for nil.
func NewUpstream(repository string) (*Upstream, error) {
	if repository == "" {
		return nil, nil
	}
	if !repositoryForm.MatchString(repository) {
		return nil, errors.New("SOURCE_REPOSITORY must look like owner/name")
	}
	owner, _, _ := strings.Cut(repository, "/")
	// The owner before the branch keeps out a fork's branch of the same name.
	query := url.Values{"state": {"open"}, "base": {"main"}, "head": {owner + ":" + importBranch}, "per_page": {"1"}}
	return &Upstream{HTTP: &http.Client{Timeout: 30 * time.Second}, url: "https://api.github.com/repos/" + repository + "/pulls?" + query.Encode()}, nil
}

// Run asks until ctx ends.
func (u *Upstream) Run(ctx context.Context, log *slog.Logger) {
	if u == nil {
		return
	}
	for {
		if err := u.Look(ctx); err != nil && ctx.Err() == nil {
			log.Warn("GitHub does not say whether an import is open", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(askEvery):
		}
	}
}

// Look asks once. What it knew stays when GitHub does not answer.
func (u *Upstream) Look(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "aethyrwatch-panel")
	res, err := u.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("it answered %d", res.StatusCode)
	}
	var open []struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&open); err != nil {
		return err
	}
	version := ""
	if len(open) > 0 {
		version = titleForm.FindString(open[0].Title)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.version = version
	return nil
}

// Version is the one that waits, or nothing.
func (u *Upstream) Version() string {
	if u == nil {
		return ""
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.version
}
