package status

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aethyriion/aethyrwatch/agent/internal/backup"
	"github.com/aethyriion/aethyrwatch/agent/internal/host"
	"github.com/aethyriion/aethyrwatch/agent/internal/openwatch"
	"github.com/aethyriion/aethyrwatch/agent/internal/operation"
)

// Report is one status message.
type Report struct {
	Time   time.Time `json:"time"`
	Server Server    `json:"server"`
	Counters
	Host          Host              `json:"host"`
	Backup        Backup            `json:"backup"`
	Operation     *operation.Record `json:"operation"`
	LastOperation *operation.Record `json:"last_operation"`
}

// Server is the game server.
type Server struct {
	Up        bool   `json:"up"`
	Error     string `json:"error,omitempty"`
	Image     string `json:"image"`
	Release   string `json:"release"`  // what launchers see, such as v1.0.8
	Commit    string `json:"commit"`   //
	Protocol  int    `json:"protocol"` // the sign-in protocol's milestone
	Started   string `json:"started"`
	Players   int    `json:"players"`
	Matches   int    `json:"matches"`
	InMatches *int   `json:"in_matches,omitempty"` // players in matches; missing when it is not known
	Searching int    `json:"searching"`
	SignedIn  int    `json:"signed_in"`
	Waiting   int    `json:"waiting"`
	Limit     int    `json:"login_limit"`
}

// Host is the machine.
type Host struct {
	CPUs            int     `json:"cpus"`
	CPUPercent      float64 `json:"cpu_percent"` // of all CPUs together, since the last report
	StealPercent    float64 `json:"steal_percent"`
	Load1           float64 `json:"load1"`
	MemoryTotal     int64   `json:"memory_total_bytes"`
	MemoryAvailable int64   `json:"memory_available_bytes"`
	ServerMemory    int64   `json:"server_memory_bytes"`
	DiskTotal       int64   `json:"disk_total_bytes"`
	DiskFree        int64   `json:"disk_free_bytes"`
}

// Backup tells how old the backups are. A null means that there is none.
type Backup struct {
	Made      *time.Time `json:"made"`
	Stored    *time.Time `json:"stored"` // the newest one in the bucket
	StoredAge *int64     `json:"stored_age_seconds"`
	Size      *int64     `json:"size_bytes,omitempty"` // of the newest one made
}

// Collector makes reports.
type Collector struct {
	Server     *openwatch.Client
	Docker     *host.Docker
	Store      *backup.Store
	Operations *operation.Manager
	Log        *LogCounter
	Volume     string

	idle, steal, total uint64
}

// Collect makes one report. What cannot be read stays empty.
func (c *Collector) Collect(ctx context.Context) Report {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	r := Report{Time: time.Now().UTC(), Counters: c.Log.Read()}
	r.Operation, r.LastOperation = c.Operations.Status()

	st, _ := c.Docker.Inspect(ctx)
	r.Server.Image = st.Image
	info, err := c.Server.Info(ctx)
	if err == nil {
		r.Server.Up = true
		r.Server.Commit, r.Server.Started = info.Version, info.Started
		r.Server.Players, r.Server.Matches, r.Server.Searching = info.Players, info.Matches, info.Searching
		var login openwatch.Login
		login, err = c.Server.Login(ctx)
		r.Server.SignedIn, r.Server.Waiting, r.Server.Limit = login.SignedIn, login.Waiting, login.Limit
		brief, cancel := context.WithTimeout(ctx, 2*time.Second) // a busy match must not hold up the rest of the report
		if _, n, err := c.Server.Occupied(brief); err == nil {
			r.Server.InMatches = &n
		}
		cancel()
	}
	if err != nil {
		r.Server.Error = err.Error()
	}
	if build, err := openwatch.AskBuild(ctx, "127.0.0.1:13726"); err == nil {
		r.Server.Release, r.Server.Commit, r.Server.Protocol = build.Release, build.Commit, build.Protocol
	}
	c.host(&r.Host, st.ID)
	if made, stored := c.Store.Newest(); !made.Created.IsZero() {
		r.Backup.Made, r.Backup.Size = &made.Created, &made.Size
		if !stored.IsZero() {
			age := max(0, int64(time.Since(stored).Seconds()))
			r.Backup.Stored, r.Backup.StoredAge = &stored, &age
		}
	}
	return r
}

func (c *Collector) host(h *Host, container string) {
	stat, _ := os.ReadFile("/proc/stat")
	idle, steal, total, cpus := parseStat(string(stat))
	if d := float64(total - c.total); c.total > 0 && total > c.total {
		h.CPUPercent = 100 * (1 - float64(idle-c.idle)/d)
		h.StealPercent = 100 * float64(steal-c.steal) / d
	}
	c.idle, c.steal, c.total, h.CPUs = idle, steal, total, cpus
	load, _ := os.ReadFile("/proc/loadavg")
	if f := strings.Fields(string(load)); len(f) > 0 {
		h.Load1, _ = strconv.ParseFloat(f[0], 64)
	}
	mem, _ := os.ReadFile("/proc/meminfo")
	h.MemoryTotal, h.MemoryAvailable = meminfo(string(mem), "MemTotal:"), meminfo(string(mem), "MemAvailable:")
	if container != "" {
		raw, _ := os.ReadFile(filepath.Join("/sys/fs/cgroup/system.slice", "docker-"+container+".scope", "memory.current"))
		h.ServerMemory, _ = strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	}
	var fs syscall.Statfs_t
	if syscall.Statfs(c.Volume, &fs) == nil {
		h.DiskTotal, h.DiskFree = int64(fs.Blocks)*fs.Bsize, int64(fs.Bavail)*fs.Bsize
	}
}

// parseStat reads the first line of /proc/stat, and counts the CPUs.
func parseStat(text string) (idle, steal, total uint64, cpus int) {
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		if len(f) < 9 || !strings.HasPrefix(f[0], "cpu") {
			continue
		}
		if f[0] != "cpu" {
			cpus++
			continue
		}
		for i, s := range f[1:9] { // guest time, after these, is in user time already
			n, _ := strconv.ParseUint(s, 10, 64)
			total += n
			switch i {
			case 3, 4: // idle, iowait
				idle += n
			case 7:
				steal = n
			}
		}
	}
	return idle, steal, total, cpus
}

func meminfo(text, key string) int64 {
	for line := range strings.Lines(text) {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == key {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return n << 10
		}
	}
	return 0
}
