package wire_test

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// heap is how much memory read keeps, in MiB. What read gives back counts.
func heap(read func() any) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	kept := read()
	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(kept)
	return (max(after.HeapAlloc, before.HeapAlloc) - before.HeapAlloc) >> 20
}

// Catches: one answer of a game server that somebody took over, which takes more memory than the panel may have (128 MiB). Nobody
// has to click anything for it: the panel asks by itself.
func TestPlayersFitInMemory(t *testing.T) {
	one := `{"account":"a%d","ratings":{"a":1},"season_high":{"a":1},"matches":{"a":1},"wins":{"a":1},"skill":{"a":1}},`
	full := strings.Repeat(`"qp:%d":1,`, 200)
	for name, list := range map[string]string{
		"many small players": strings.Repeat(one, 8<<20/len(one)),
		"maps with too much": strings.Repeat(`{"ratings":{`+full+`"a":1},"wins":{`+full+`"a":1}},`, 8<<20/(2*len(full)+40)),
	} {
		raw := []byte(`{"unread":0,"players":[` + list + `{}]}`)
		var p wire.Players
		if got := heap(func() any { _ = json.Unmarshal(raw, &p); return &p }); got > 24 { // before Trim: the peak is what counts
			t.Errorf("%s: %d MiB of memory for %d MiB of text", name, got, len(raw)>>20)
		}
		runtime.KeepAlive(raw)
	}
}

// Catches: figures of a real server that are lost, and a history that a hostile one fills with long names.
func TestQueues(t *testing.T) {
	var p wire.Players
	real := `{"tank":1,"damage":2,"support":3,"open":4,"ctf":5,"lucio":6,"qp":7,"qp:tank":8,"qp:damage":9,"qp:support":10}`
	if err := json.Unmarshal([]byte(`{"unread":0,"players":[{"account":"a","ratings":`+real+`,"wins":null,"matches":{"`+strings.Repeat("x", 60)+`":1,"tank":2}}]}`), &p); err != nil {
		t.Fatal(err)
	}
	if !p.Trim() {
		t.Error("the list is whole")
	}
	v := p.Players[0]
	if len(v.Ratings) != 10 || v.Ratings["qp:support"] != 10 || v.Ratings["lucio"] != 6 {
		t.Errorf("ratings: %v", v.Ratings)
	}
	if fmt.Sprint(v.Matches) != "map[tank:2]" {
		t.Errorf("matches: %v", v.Matches)
	}
	// As before: an empty figure is {} in the history, or every player would get a new entry.
	if raw, _ := json.Marshal(v.Stats); !strings.Contains(string(raw), `"season_high":{},`) || !strings.Contains(string(raw), `"wins":{},"skill":{}`) {
		t.Errorf("%s", raw)
	}
	for _, bad := range []string{`{"players":[{"ratings":[]}]}`, `{"players":[{"ratings":{"a":"b"}}]}`, `{"players":{}}`,
		`{"players":[` + strings.Repeat(`{},`, wire.MaxPlayers) + `{}]}`} {
		if json.Unmarshal([]byte(bad), &wire.Players{}) == nil {
			t.Errorf("%.40s was read", bad)
		}
	}
}
