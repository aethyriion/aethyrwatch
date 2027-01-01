// Package images knows which version of the game server can be installed, and what it means to install it.
package images

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

// Label is what an image says about itself, in its label gg.aethyrwatch.release. agent/PROTOCOL.md describes it.
type Label struct {
	Schema  int      `json:"schema"`
	Version string   `json:"version"`
	Commit  string   `json:"commit"`
	From    string   `json:"from"`
	Changes []Change `json:"changes"`
	SignIn  struct {
		Magic    *string         `json:"magic"`
		Protocol *int            `json:"protocol"`
		Kinds    map[string]*int `json:"kinds"`
		Code     string          `json:"code"`
	} `json:"sign_in"`
	Pack struct {
		SHA256  string `json:"sha256"`
		Ready   bool   `json:"ready"`
		Problem string `json:"problem"`
	} `json:"pack"`
}

// Change is one thing that a new version changed.
type Change struct {
	Key    string `json:"key"`
	What   string `json:"what"`
	Result string `json:"result"` // changed or unknown
	Detail string `json:"detail"`
}

// ParseLabel reads a label. It returns nil for one that is missing or that this panel does not understand.
func ParseLabel(raw string) *Label {
	l := &Label{}
	if json.Unmarshal([]byte(raw), l) != nil || l.Schema != 1 || l.Version == "" {
		return nil
	}
	return l
}

// Image is a published version.
type Image struct {
	Digest string
	Size   int64  // to download, in bytes; 0 when it is not known
	Label  *Label // nil: it cannot be installed from the panel
}

// Version is the OpenWatch version in the image, or nothing when it does not say.
func (i *Image) Version() string {
	if i.Label != nil {
		return i.Label.Version
	}
	return ""
}

// Short gives the first seven digits of a digest, as in "a41f2c9". The panel calls an image by them, because several images can
// have the same OpenWatch version.
func Short(digest string) string {
	_, hex, ok := strings.Cut(digest, "sha256:")
	if !ok {
		return ""
	}
	return hex[:min(7, len(hex))]
}

// Digest gives the digest in an image's reference, or nothing.
func Digest(ref string) string {
	if _, d, ok := strings.Cut(ref, "@"); ok {
		return d
	}
	return ""
}

// What an update means for the launchers of the players.
const (
	LauncherKeep = "keep" // they keep it
	LauncherWarn = "warn" // it shows a version warning
	LauncherTry  = "try"  // the sign-in code changed: try it first
	LauncherNew  = "new"  // they need another one
)

// Update is what the panel tells an admin before an update.
type Update struct {
	Digest  string   `json:"digest"`
	ID      string   `json:"id"`      // the digest's start
	Version string   `json:"version"` // OpenWatch's
	OldID   string   `json:"old_id"`
	Running string   `json:"old_version"`
	Usable  bool     `json:"usable"`  // the panel understands the image's label
	Blocked string   `json:"blocked"` // why the update would not work: its data pack is missing
	Size    int64    `json:"size"`    // the image's, in bytes
	NewPack bool     `json:"new_pack"`
	Pack    string   `json:"pack"`     // the start of the new pack's hash
	OldPack string   `json:"old_pack"` // and of the running one's
	Same    bool     `json:"same"`     // the same OpenWatch version: only our packaging changed
	Skipped string   `json:"skipped"`  // the changes are listed from this version on, which is not the running one
	Changes []Change `json:"changes"`
	Failed  bool     `json:"failed"` // this server was updated to it before, and did not run after that

	Launcher string `json:"launcher"`
}

// Compare tells what going from old to next means. old can have no label: then nobody can say what its launcher needs.
func Compare(old, next *Image) *Update {
	u := &Update{Digest: next.Digest, ID: Short(next.Digest), Version: next.Version(), OldID: Short(old.Digest), Running: old.Version(),
		Size: next.Size, Launcher: LauncherNew, Changes: []Change{}}
	n, o := next.Label, old.Label
	if n == nil {
		return u
	}
	u.Usable, u.Pack = true, n.Pack.SHA256[:min(7, len(n.Pack.SHA256))]
	if !n.Pack.Ready {
		if u.Blocked = n.Pack.Problem; u.Blocked == "" {
			u.Blocked = "This version needs a data pack that is not made yet."
		}
	}
	if o == nil {
		u.Skipped, u.Changes = n.From, append(u.Changes, n.Changes...)
		return u
	}
	u.OldPack = o.Pack.SHA256[:min(7, len(o.Pack.SHA256))]
	u.NewPack = n.Pack.SHA256 != o.Pack.SHA256
	u.Launcher = launcher(o, n)
	if n.Version == o.Version {
		u.Same = true
		return u
	}
	u.Changes = append(u.Changes, n.Changes...)
	if n.From != o.Version {
		u.Skipped = n.From
		if u.Skipped == "" {
			u.Skipped = "an unknown version"
		}
	}
	return u
}

func launcher(o, n *Label) string {
	a, b := o.SignIn, n.SignIn
	known := func(l *Label) bool {
		s := l.SignIn
		if s.Magic == nil || s.Protocol == nil || s.Kinds == nil {
			return false
		}
		for _, v := range s.Kinds {
			if v == nil {
				return false
			}
		}
		return true
	}
	switch {
	case !known(o) || !known(n) || *a.Magic != *b.Magic || *a.Protocol != *b.Protocol || !reflect.DeepEqual(a.Kinds, b.Kinds):
		return LauncherNew
	case a.Code != b.Code || a.Code == "":
		return LauncherTry
	case minor(o.Version) != minor(n.Version):
		return LauncherWarn
	}
	return LauncherKeep
}

// older reports whether version a is lower than b. Both must look like "v1.0.8", else nobody can say.
func older(a, b string) bool {
	x, y := versionForm.FindStringSubmatch(a), versionForm.FindStringSubmatch(b)
	if x == nil || y == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m < n
		}
	}
	return false
}

var versionForm = regexp.MustCompile(`^v(\d{1,9})\.(\d{1,9})\.(\d{1,9})$`)

// minor gives "v1.0" of "v1.0.8".
func minor(version string) string {
	if parts := strings.SplitN(version, ".", 3); len(parts) >= 2 {
		return parts[0] + "." + parts[1]
	}
	return version
}
