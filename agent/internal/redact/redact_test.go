package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

const code = "magenta-otter-42"

func TestJSONShapes(t *testing.T) {
	for name, in := range map[string]string{
		"settings":   `{"settings":[{"name":"OW174_SIGNUP_CODE","value":"` + code + `","changed":true}]}`,
		"switches":   `[{"name":"OW174_SIGNUP_CODE","value":"` + code + `"}]`,
		"changes":    `{"login_limit":5,"settings":[{"value":"` + code + `","name":"ow174_signup_code"}]}`,
		"set reply":  `{"name":"OW174_SIGNUP_CODE","value":"` + code + `","message":"set to ` + code + `"}`,
		"audit":      `{"entries":[{"seq":1,"act":"switch.set","args":{"name":"OW174_SIGNUP_CODE","value":"` + code + `"}}]}`,
		"log":        `{"lines":[{"time":"12:00:01.250","text":"admin: setting.set done name=\"OW174_SIGNUP_CODE\" value=\"` + code + `\""}]}`,
		"value 1st":  `{"text":"value=\"x\" OW174_GAME_RELAYS=` + code + `"}`,
		"as a key":   `{"OW174_SIGNUP_CODE":"` + code + `"}`,
		"as a list":  `{"OW174_SIGNON_RELAYS":["` + code + `"]}`,
		"unreadable": `{"value":"` + code,
	} {
		out := string(new(Redactor).JSON(json.RawMessage(in)))
		if strings.Contains(out, code) {
			t.Errorf("%s: the code is still there: %s", name, out)
		}
		if name != "unreadable" && !json.Valid([]byte(out)) {
			t.Errorf("%s: not JSON: %s", name, out)
		}
	}
}

func TestValuesAloneAndOldOnes(t *testing.T) {
	var r Redactor
	r.Learn(code, "")
	r.Learn("relay-a.example:13726, relay-b.example:13726")
	for _, in := range []string{"a player tried " + code, "from relay-b.example:13726", "x" + code + "y"} {
		if out := r.Text(in); !strings.Contains(out, Mark) {
			t.Errorf("%q came out as %q", in, out)
		}
	}
}

func TestKeepsTheRest(t *testing.T) {
	var r Redactor
	r.Learn(code)
	in := `{"n":12345678901234567890,"settings":[{"name":"OW174_CHAT_BLOCK","value":"word"},{"name":"OW174_SIGNUP_CODE","value":""}]}`
	if out := string(r.JSON(json.RawMessage(in))); out != in {
		t.Errorf("changed %s to %s", in, out)
	}
}
