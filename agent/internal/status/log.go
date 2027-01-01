// Package status measures the game server and its machine.
package status

import (
	"bufio"
	"errors"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Counters count since the agent started. The server only writes these figures in its log.
type Counters struct {
	Ticks          int64 `json:"ticks_total"`
	SkippedTicks   int64 `json:"ticks_skipped_total"`
	RefusedMatches int64 `json:"matches_refused_total"`
}

// LogCounter reads what the server's log gained since the last call, across its rotations.
type LogCounter struct {
	Path string

	file  *os.File
	rest  []byte
	skip  bool // the line that is being read is too long to be one of ours
	total Counters
	slow  int64
	sent  float64 // bytes

	runners []timed[Timing]
	process timed[Process]
}

type timed[T any] struct {
	at time.Time
	v  T
}

// Timing is how the matches ran in the last seconds, in milliseconds. With more than one match, the percentiles are the worst match's.
type Timing struct {
	Mean, P50, P99, P999, Slowest float64
	LateP99, LateMost             float64 // how late ticks began
	WaitP99, WaitMost             float64 // how long datagrams waited
	ticks                         float64
}

// Process is what the whole server did in the last seconds while it had matches. The times are in milliseconds.
type Process struct {
	WaitP99, WaitMost    float64 // how long goroutines waited for a thread
	Pause                float64 // the longest stop of the garbage collector
	GCCores, AssistCores float64
	LiveHeapMB           float64
}

// fresh is how old a line may be: the server writes one every 10 s, and the log is read every 15 s.
const fresh = 30 * time.Second

var (
	stampRe  = `^\d\d:\d\d:\d\d\.\d{3} (?:! )?\[game\] `
	ticksRe  = regexp.MustCompile(stampRe + `(\d+) ticks in \d+ s: .*?, (\d+) took longer than a tick, (\d+) skipped;`)
	timingRe = regexp.MustCompile(stampRe + `(\d+) ticks in (\d+) s: ([\d.]+) ms each, p50 ([\d.]+), p99 ([\d.]+), p99\.9 ([\d.]+), slowest ([\d.]+) ms, .*?; began late p99 ([\d.]+), most ([\d.]+) ms; datagrams waited p99 ([\d.]+), most ([\d.]+) ms(?:.*?; sent ([\d.]+) Mbit/s)?`)
	procRe   = regexp.MustCompile(stampRe + `the process with \d+ matches in \d+ s: goroutines waited for a thread p99 ([\d.]+), most ([\d.]+) ms; the longest stop ([\d.]+) ms; the collector took ([\d.]+) cores, ([\d.]+) of them .*?; live heap (\d+) MB`)
	refuseRe = regexp.MustCompile(stampRe + `A match of .* for \d+ players is refused:`)
)

// Read updates the counters. A log that is not there yet is no error.
func (c *LogCounter) Read() Counters {
	if c.file == nil {
		c.file = c.open()
		if c.file == nil {
			return c.total
		}
		_, _ = c.file.Seek(0, io.SeekEnd) // what is older belongs to an earlier run
	}
	c.drain()
	// The server renames a full log and starts a new one. The old one was read to its end above.
	now, err := os.Lstat(c.Path)
	was, werr := c.file.Stat()
	if err == nil && werr == nil && !os.SameFile(now, was) {
		c.drain()
		c.file.Close()
		c.rest, c.skip = nil, false
		if c.file = c.open(); c.file != nil {
			c.drain()
		}
	}
	return c.total
}

func (c *LogCounter) open() *os.File {
	f, err := os.OpenFile(c.Path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil
	}
	return f
}

// The log belongs to the game server, which may be in other hands: a line and what is read at a time are bounded.
const (
	maxLine  = 64 << 10
	maxDrain = 64 << 20 // more than the server's whole log
)

func (c *LogCounter) drain() {
	from := &io.LimitedReader{R: c.file, N: maxDrain}
	r := bufio.NewReaderSize(from, maxLine)
	for {
		part, err := r.ReadSlice('\n')
		if c.skip = c.skip || len(c.rest)+len(part) > maxLine; c.skip {
			c.rest = nil
		} else {
			c.rest = append(c.rest, part...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			if from.N <= 0 { // go on at the end, in the middle of some line
				_, _ = c.file.Seek(0, io.SeekEnd)
				c.rest, c.skip = nil, true
			}
			return
		}
		if !c.skip {
			c.count(strings.TrimSuffix(string(c.rest), "\n"))
		}
		c.rest, c.skip = c.rest[:0], false
	}
}

func (c *LogCounter) count(line string) {
	if m := ticksRe.FindStringSubmatch(line); m != nil {
		ran, _ := strconv.ParseInt(m[1], 10, 64)
		skipped, _ := strconv.ParseInt(m[3], 10, 64)
		c.total.Ticks += ran + skipped
		c.total.SkippedTicks += skipped
		slow, _ := strconv.ParseInt(m[2], 10, 64)
		c.slow += slow
		if n := numbers(timingRe.FindStringSubmatch(line)); n != nil {
			c.runners = append(c.runners, timed[Timing]{time.Now(), Timing{ticks: n[0], Mean: n[2], P50: n[3], P99: n[4], P999: n[5], Slowest: n[6],
				LateP99: n[7], LateMost: n[8], WaitP99: n[9], WaitMost: n[10]}})
			c.sent += n[11] * 1e6 / 8 * n[1]
			if len(c.runners) > maxRunners {
				c.runners = c.runners[1:]
			}
		}
	} else if n := numbers(procRe.FindStringSubmatch(line)); n != nil {
		c.process = timed[Process]{time.Now(), Process{n[0], n[1], n[2], n[3], n[4], n[5]}}
	} else if refuseRe.MatchString(line) {
		c.total.RefusedMatches++
	}
}

// maxRunners bounds the lines that are kept between two looks.
const maxRunners = 1000

// numbers reads a match's groups. One that is missing is 0.
func numbers(match []string) []float64 {
	if match == nil {
		return nil
	}
	list := make([]float64, len(match)-1)
	for i, text := range match[1:] {
		list[i], _ = strconv.ParseFloat(text, 64)
	}
	return list
}

// Slow counts the ticks that took longer than a tick may.
func (c *LogCounter) Slow() int64 { return c.slow }

// Sent counts the bytes that the matches sent.
func (c *LogCounter) Sent() float64 { return c.sent }

// Timing sums up the lines since the last call. It is false without a running match.
func (c *LogCounter) Timing(now time.Time) (sum Timing, ok bool) {
	for _, r := range c.runners {
		if now.Sub(r.at) > fresh {
			continue
		}
		v := r.v
		sum.Mean += v.Mean * v.ticks
		sum.ticks += v.ticks
		for _, p := range [][2]*float64{{&sum.P50, &v.P50}, {&sum.P99, &v.P99}, {&sum.P999, &v.P999}, {&sum.Slowest, &v.Slowest}, {&sum.LateP99, &v.LateP99},
			{&sum.LateMost, &v.LateMost}, {&sum.WaitP99, &v.WaitP99}, {&sum.WaitMost, &v.WaitMost}} {
			*p[0] = max(*p[0], *p[1])
		}
	}
	c.runners = nil
	if sum.ticks == 0 {
		return Timing{}, false
	}
	sum.Mean /= sum.ticks
	return sum, true
}

// Process gives the last figures of the process. It is false without a running match.
func (c *LogCounter) Process(now time.Time) (Process, bool) {
	return c.process.v, !c.process.at.IsZero() && now.Sub(c.process.at) <= fresh
}
