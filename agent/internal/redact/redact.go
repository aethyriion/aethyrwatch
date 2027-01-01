// Package redact takes the operator's secrets out of everything the agent sends.
//
// OpenWatch shows three switches in full in settings, switches and changes, and writes their values in its log and its
// audit log. They are found in three ways: by the shape of a reply, by the switch's name in a text, and by the value itself.
package redact

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
	"sync"
)

// Mark replaces a secret.
const Mark = "[redacted]"

// Secrets are the switches whose values are secret.
var Secrets = []string{"OW174_SIGNUP_CODE", "OW174_SIGNON_RELAYS", "OW174_GAME_RELAYS"}

// minValue is the shortest value that is searched for in texts: a shorter one would blot out ordinary words.
const minValue = 4

// IsSecret reports whether name is a secret switch, in any letter case and with spaces round it.
func IsSecret(name string) bool {
	name = strings.TrimSpace(name)
	for _, s := range Secrets {
		if strings.EqualFold(s, name) {
			return true
		}
	}
	return false
}

// Redactor remembers the values it was told of, also old ones: a log still holds those.
type Redactor struct {
	mu     sync.RWMutex
	values []string // the longest first, so that a value inside another leaves no rest
}

// Learn adds secret values.
func (r *Redactor) Learn(values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range values {
		// A relay list is one value of several addresses; each may also be logged alone.
		for _, part := range append(strings.FieldsFunc(v, func(c rune) bool { return c == ',' || c == ' ' || c == ';' }), strings.TrimSpace(v)) {
			if len(part) >= minValue && !contains(r.values, part) {
				r.values = append(r.values, part)
			}
		}
	}
	sort.Slice(r.values, func(i, j int) bool { return len(r.values[i]) > len(r.values[j]) })
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// Text redacts a text. When it names a secret switch, everything after the name goes, because the value follows it.
func (r *Redactor) Text(s string) string {
	upper := strings.ToUpper(s)
	for _, name := range Secrets {
		if i := strings.Index(upper, name); i >= 0 && len(upper) == len(s) {
			if end := i + len(name); strings.Trim(s[end:], "\"' .:,") != "" {
				s, upper = s[:end]+" "+Mark, upper[:end]+" "+strings.ToUpper(Mark)
			}
		} else if i >= 0 { // the upper case of some letters has another length: no safe cut
			return Mark
		}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, v := range r.values {
		s = strings.ReplaceAll(s, v, Mark)
	}
	return s
}

// JSON redacts a JSON document. One that cannot be read is replaced whole.
func (r *Redactor) JSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return json.RawMessage(`"` + Mark + `"`)
	}
	out, err := json.Marshal(r.walk(v))
	if err != nil {
		return json.RawMessage(`"` + Mark + `"`)
	}
	return out
}

func (r *Redactor) walk(v any) any {
	switch v := v.(type) {
	case string:
		return r.Text(v)
	case []any:
		for i := range v {
			v[i] = r.walk(v[i])
		}
		return v
	case map[string]any:
		named := false
		for _, inner := range v {
			if s, ok := inner.(string); ok && IsSecret(s) {
				named = true // an object about a secret switch
			}
		}
		out := make(map[string]any, len(v))
		for k, inner := range v {
			s, isText := inner.(string)
			switch {
			case IsSecret(k):
				out[k] = hide(inner)
			case named && (k == "value" || k == "message" || k == "default"):
				out[k] = hide(inner)
			case named && isText && IsSecret(s):
				out[k] = s
			default:
				out[k] = r.walk(inner)
			}
		}
		return out
	}
	return v
}

// hide keeps "not set" apart from "set": only the value is secret.
func hide(v any) any {
	if s, ok := v.(string); v == nil || ok && s == "" {
		return v
	}
	return Mark
}
