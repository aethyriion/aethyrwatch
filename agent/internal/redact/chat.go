package redact

import (
	"encoding/json"
	"errors"
	"regexp"
)

// chat finds the lines of the server's log that tell who wrote, whispered or talked, to whom, or whom a player muted. The log never
// has the text itself. An account's name has no brackets, so no name can look like the start of such a line. alloy.alloy in
// infra/servers has the same expression for what goes to the central logs: change them together.
var chat = regexp.MustCompile(`(?i)\[(chat|whisper|voice)[\] ]|\] Whisper to an unknown player|used a blocked word, not delivered`)

// WithoutChat takes those lines out of a reply of log.tail: the privacy notice promises that they never leave the machine.
func WithoutChat(reply json.RawMessage) (json.RawMessage, error) {
	var log struct {
		Lines []struct {
			Time  string `json:"time"`
			Level string `json:"level"`
			Text  string `json:"text"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(reply, &log); err != nil {
		return nil, errors.New("the server's log is not in the form the agent knows, so it is not shown")
	}
	kept := log.Lines[:0]
	for _, line := range log.Lines {
		if !chat.MatchString(line.Text) {
			kept = append(kept, line)
		}
	}
	if log.Lines = kept; kept == nil {
		return json.RawMessage(`{"lines":[]}`), nil
	}
	return json.Marshal(log)
}
