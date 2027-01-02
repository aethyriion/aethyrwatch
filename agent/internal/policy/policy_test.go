package policy

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

func TestCheck(t *testing.T) {
	type m = map[string]string
	for _, c := range []struct {
		role Role
		act  string
		args m
		ok   bool
	}{
		{Moderator, "account.kick", m{"name": "Alpha"}, true},
		{Moderator, "match.end", m{"id": "1"}, true},
		{Admin, "account.kick", m{"name": "Alpha"}, true},
		{Moderator, "settings", nil, false},
		{Moderator, "log.tail", nil, false},
		{Moderator, "login.set", m{"limit": "0"}, false},
		{"", "players", nil, false},
		{"owner", "players", nil, false},
		{Admin, "setting.set", m{"name": "OW174_SIGNUP_CODE", "value": "x"}, true},
		{Admin, "setting.set", m{"name": "OW174_GOD_MODE", "value": "on"}, true},
		{Admin, "setting.set", m{"name": "OW174_GOD_MODE", "value": ""}, true},
		{Admin, "setting.set", m{"name": "OW174_GOD_MODE", "value": "yes"}, false},
		{Admin, "setting.set", m{"name": "OW174_REWIND_CAP", "value": "9999"}, false},
		{Moderator, "setting.set", m{"name": "OW174_GOD_MODE", "value": "on"}, false},
		{Admin, "setting.set", m{"name": "OW174_CLICK_CHECK", "value": "off"}, false},
		{Admin, "setting.set", m{"name": "OW174_WORKSHOP", "value": "/etc/passwd"}, false},
		{Admin, "setting.set", m{"name": "OW174_SIGNON_RELAYS", "value": "x"}, false},
		{Admin, "match.set", m{"players": "2"}, true},
		{Admin, "match.set", m{"card": "Queue", "players": "2"}, false},
		{Admin, "match.set", m{"card": "Queue", "players": "2", "fill": "off"}, true},
		{Moderator, "match.set", m{"players": "2"}, false},
		{Moderator, "teleport", m{"account": "Alpha", "at": "0,0,0"}, false},
		{Admin, "switch.set", m{"name": "OW174_SIGNUP_CODE", "value": "x"}, false},
		{Admin, "account.create", m{"name": "Alpha", "password": "x"}, false},
		{Admin, "account.password", m{"name": "Alpha", "password": "x"}, false},
		{Admin, "account.set", nil, false},
		{Admin, "addon.on", m{"name": "x"}, false},
		{Admin, "game.add", nil, false},
		{Admin, "account.ban", m{"name": "Alpha", "extra": "x"}, false},
		{Admin, "account.balance", m{"name": "Alpha", "level": "50", "boxes": "+5", "box_type": "0"}, true},
		{Admin, "account.balance", m{"name": "Alpha", "experience": "5"}, false},
		{Admin, "account.sr", m{"name": "Alpha", "queue": "tank", "sr": "2500"}, true},
		{Admin, "account.border", m{"name": "Alpha", "level": "off"}, true},
		{Admin, "account.give", m{"name": "Alpha", "items": "all"}, true},
		{Admin, "account.take", m{"name": "Alpha", "items": "all", "kind": "spray"}, true},
		{Moderator, "account.balance", m{"name": "Alpha", "level": "50"}, false},
		{Moderator, "account.sr", m{"name": "Alpha", "queue": "tank", "sr": "2500"}, false},
		{Moderator, "account.border", m{"name": "Alpha", "level": "off"}, false},
		{Moderator, "account.give", m{"name": "Alpha", "items": "all"}, false},
		{Moderator, "account.take", m{"name": "Alpha", "items": "all"}, false},
		{Moderator, "heroes", nil, false},
		{Admin, "level.all", m{"level": "50"}, true},
		{Admin, "sr.all", m{"queue": "all", "sr": "2500"}, true},
		{Moderator, "level.all", m{"level": "50"}, false},
		{Moderator, "sr.all", m{"queue": "all", "sr": "2500"}, false},
		{Admin, "account.say", m{"name": "Alpha", "text": "a\nb"}, false},
		{Admin, "account.say", m{"name": "Alpha", "text": string(make([]byte, 9000))}, false},
	} {
		if err := Check(c.role, c.act, c.args); (err == nil) != c.ok {
			t.Errorf("%s %s: %v", c.role, c.act, err)
		}
	}
	if a, m := len(Acts(Admin)), len(Acts(Moderator)); a != len(acts) || m >= a || m == 0 {
		t.Errorf("%d acts for admins, %d for moderators, %d in all", a, m, len(acts))
	}
}

// served reads the acts and their arguments from the descriptions in the server's source. The server itself refuses to start when one
// is missing there.
func served(t *testing.T) map[string][]string {
	files, _ := filepath.Glob("../../../server/internal/app/*.go")
	found := map[string][]string{}
	for _, name := range files {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		text := func(e ast.Expr) string {
			if l, ok := e.(*ast.BasicLit); ok && l.Kind == token.STRING {
				s, _ := strconv.Unquote(l.Value)
				return s
			}
			return ""
		}
		called := func(e ast.Expr, names ...string) *ast.CallExpr {
			if c, ok := e.(*ast.CallExpr); ok && len(c.Args) > 1 {
				if id, ok := c.Fun.(*ast.Ident); ok && slices.Contains(names, id.Name) {
					return c
				}
			}
			return nil
		}
		ast.Inspect(f, func(n ast.Node) bool { // the lists are []admin.ActDoc{act("name", "what it does", req("argument", ...), ...), ...}
			list, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			of, _ := list.Type.(*ast.ArrayType)
			if of == nil {
				return true
			}
			if s, ok := of.Elt.(*ast.SelectorExpr); !ok || s.Sel.Name != "ActDoc" {
				return true
			}
			for _, e := range list.Elts {
				c := called(e, "act")
				if c == nil {
					t.Errorf("%s: a description in another form", name)
					continue
				}
				args := []string{}
				for _, a := range c.Args[2:] {
					if d := called(a, "req", "opt"); d != nil {
						args = append(args, text(d.Args[0]))
					}
				}
				found[text(c.Args[0])] = args
			}
			return true
		})
	}
	if len(found) < 90 {
		t.Fatalf("only %d acts were found in the server's source: has its form changed?", len(found))
	}
	return found
}

// Every act of the server is allowed here or refused with a reason, and what is allowed exists.
func TestEveryActOfTheServerIsKnown(t *testing.T) {
	server := served(t)
	for name := range server {
		_, allowed := acts[name]
		if _, refused := Refused[name]; allowed == refused {
			t.Errorf("%s: allowed %v, refused %v. Put it on one of the two lists", name, allowed, refused)
		}
	}
	for name, a := range acts {
		args, ok := server[name]
		if !ok {
			t.Errorf("%s is allowed, and the server has no such act", name)
			continue
		}
		for _, arg := range a.args {
			if !slices.Contains(args, arg) {
				t.Errorf("%s has no argument %q, only %q", name, arg, args)
			}
		}
	}
	for name := range Refused {
		if _, ok := server[name]; !ok {
			t.Logf("%s is refused, and this version of the server has no such act", name) // it may come with the next import
		}
	}
}
