package redact

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestWithoutChat(t *testing.T) {
	gone := []string{"[lobby #7 Mira] [chat #2] Mira: 12 characters", "[lobby #7 Mira] [whisper] Mira -> Alpha: 3 characters", "[lobby #7 Mira] [chat] Squelched Alpha",
		"[lobby #7 Mira] [voice] Mira talks in channel 3 (kind 1) of its team", "[lobby #7 Mira] [<<<] Whisper to an unknown player",
		"[lobby #7 Mira] [group] Mira used a blocked word, not delivered"}
	stay := []string{"the lobby listens", "[lobby #8 xWhisperx] [MM] queued", "[lobby #8 chat] [<<<] Login as 'chat' (account 0x1)",
		"[tunnel] The server takes no voice through the SSH tunnel (an older host): voice chat stays off"}
	type line struct {
		Time  string `json:"time"`
		Level string `json:"level"`
		Text  string `json:"text"`
	}
	var in struct {
		Lines []line `json:"lines"`
	}
	for _, text := range append(append([]string{}, gone...), stay...) {
		in.Lines = append(in.Lines, line{"18:00:00.000", "info", text})
	}
	raw, _ := json.Marshal(in)
	out, err := WithoutChat(raw)
	if err != nil {
		t.Fatal(err)
	}
	in.Lines = nil
	if err := json.Unmarshal(out, &in); err != nil || len(in.Lines) != len(stay) {
		t.Fatalf("%v %s", err, out)
	}
	for i, l := range in.Lines {
		if l != (line{"18:00:00.000", "info", stay[i]}) {
			t.Errorf("%+v", l)
		}
	}
	if out, err := WithoutChat(json.RawMessage(`{"lines":null}`)); err != nil || string(out) != `{"lines":[]}` {
		t.Errorf("%s %v", out, err)
	}
	if out, err := WithoutChat(json.RawMessage(`"[chat] odd"`)); err == nil {
		t.Errorf("an unknown form was passed on: %s", out)
	}
}

// An update of the server may write such a line in another way. Then it would leave the machine, and nobody would notice.
func TestEveryChatLineOfTheServerIsKnown(t *testing.T) {
	call := regexp.MustCompile(`(?:Logf|Infof|Warnf|logf|warnf)\("([^"]*)"`)
	word := regexp.MustCompile(`(?i)chat|whisper|squelch|silence[d ]|talks|blocked word`)
	files, err := filepath.Glob("../../../server/internal/lobby/handlers/*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("the server's handlers are not there: ", err)
	}
	found := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range call.FindAllStringSubmatch(string(raw), -1) {
			if !word.MatchString(m[1]) || strings.HasPrefix(m[1], "[custom] Lobby fields:") { // a lobby's settings, and whether it has voice chat
				continue
			}
			found++
			if !chat.MatchString(m[1]) {
				t.Errorf("%s logs %q: does it tell who talks to whom? Then chat.go and alloy.alloy must know it", filepath.Base(f), m[1])
			}
		}
	}
	if found < 10 {
		t.Errorf("only %d lines about chat were found: this test does not see them any more", found)
	}
	// The central logs follow the same rule.
	raw, err := os.ReadFile("../../../infra/servers/modules/server/files/alloy.alloy")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"`+strings.ReplaceAll(chat.String(), `\`, `\\`)+`"`) {
		t.Error("alloy.alloy drops other lines than the agent")
	}
}
