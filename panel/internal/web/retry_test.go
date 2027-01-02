package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aethyriion/aethyrwatch/panel/internal/auth"
	"github.com/aethyriion/aethyrwatch/panel/internal/backups"
	"github.com/aethyriion/aethyrwatch/panel/internal/config"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// Catches: an agent that asks again for a stored backup and is not told which one is there, so that it never counts.
func TestBackupRetry(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("x-amz-meta-sha256", sum) }))
	defer store.Close()
	p := startWith(t, &backups.Bucket{Store: config.BackupStore{Endpoint: store.URL, Bucket: "backups", KeyID: "AKID", Key: "x"}, HTTP: store.Client(), Now: time.Now})
	token := auth.Random()
	if err := p.hub.Add(t.Context(), "chicago", "Chicago", token, false); err != nil {
		t.Fatal(err)
	}
	ws, _, err := websocket.Dial(t.Context(), "wss"+strings.TrimPrefix(p.url, "https")+"/api/agent/v1/connect", &websocket.DialOptions{HTTPClient: client(nil),
		HTTPHeader: http.Header{"X-Aethyrwatch-Server": {"chicago"}, "Authorization": {"Bearer " + token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	const name = "chicago-20261231T112000Z.tar.gz.age"
	for _, text := range []string{`{"type":"hello","data":{"protocol":1,"server":"chicago"}}`, `{"type":"upload_request","id":"` + name + `","data":{"name":"` + name + `","size":5,"sha256":"` + sum + `"}}`} {
		if err := ws.Write(t.Context(), websocket.MessageText, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		_, raw, err := ws.Read(ctx)
		if err != nil {
			t.Fatal("no answer:", err)
		}
		var f wire.Frame
		if json.Unmarshal(raw, &f) != nil || f.Type != "upload_ticket" {
			continue
		}
		if want := `{"error":"a backup of that name is stored already","stored":"` + sum + `"}`; f.ID != name || string(f.Data) != want {
			t.Errorf("the answer is %s %s", f.ID, f.Data)
		}
		return
	}
}
