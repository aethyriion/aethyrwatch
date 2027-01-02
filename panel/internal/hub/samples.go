package hub

import (
	"slices"
	"strings"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// Sample is one figure for the metrics store.
type Sample struct {
	Name   string
	Server string
	Labels [][2]string
	Value  float64
}

// Samples gives every server's figures but the temporary ones', those of one name together. A server that does not answer has only agent_connected.
func (h *Hub) Samples() []Sample {
	now := time.Now()
	var list []Sample
	for _, s := range h.List() {
		if s.Temporary { // its end is no alert, and its figures are nobody's history
			continue
		}
		put := func(name string, v float64, labels ...[2]string) {
			list = append(list, Sample{Name: name, Server: s.Name, Labels: labels, Value: v})
		}
		if !s.answers(now) {
			put("agent_connected", 0)
			continue
		}
		st, flag := s.Status, func(b bool) float64 {
			if b {
				return 1
			}
			return 0
		}
		put("agent_connected", 1)
		put("server_up", flag(st.Server.Up))
		put("players", float64(st.Server.Players))
		put("matches", float64(st.Server.Matches))
		if st.Server.InMatches != nil {
			put("players_in_matches", float64(*st.Server.InMatches))
		}
		put("searching", float64(st.Server.Searching))
		put("signed_in", float64(st.Server.SignedIn))
		put("waiting", float64(st.Server.Waiting))
		put("login_limit", float64(st.Server.Limit))
		put("ticks_total", float64(st.Ticks))
		put("ticks_skipped_total", float64(st.TicksSkipped))
		put("matches_refused_total", float64(st.MatchesRefused))
		put("host_cpu_percent", st.Host.CPUPercent)
		put("host_steal_percent", st.Host.StealPercent)
		put("host_load1", st.Host.Load1)
		put("host_memory_total_bytes", float64(st.Host.MemoryTotal))
		put("host_memory_available_bytes", float64(st.Host.MemoryAvailable))
		put("server_memory_bytes", float64(st.Host.ServerMemory))
		put("disk_total_bytes", float64(st.Host.DiskTotal))
		put("disk_free_bytes", float64(st.Host.DiskFree))
		if st.Backup.StoredAge != nil {
			put("backup_stored_age_seconds", float64(*st.Backup.StoredAge))
		}
		put("operation_running", flag(st.Operation != nil))
		put("server_info", 1, [2]string{"release", st.Server.Release}, [2]string{"commit", st.Server.Commit})
		if u := h.view(&s, wire.Admin, now).Update; u != nil && u.Usable && u.Blocked == "" && !u.Failed {
			put("update_ready", 1, [2]string{"release", u.Version}, [2]string{"image", u.ID}, [2]string{"running", st.Server.Release})
		}
	}
	if version := h.Upstream.Version(); version != "" {
		list = append(list, Sample{Name: "import_open", Labels: [][2]string{{"release", version}}, Value: 1})
	}
	slices.SortStableFunc(list, func(a, b Sample) int { return strings.Compare(a.Name, b.Name) })
	return list
}
