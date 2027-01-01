// Package status measures the game server and its machine.
package status

import (
	"bufio"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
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
	rest  string
	total Counters
}

var (
	stampRe  = `^\d\d:\d\d:\d\d\.\d{3} (?:! )?\[game\] `
	ticksRe  = regexp.MustCompile(stampRe + `(\d+) ticks in \d+ s: .*?, (\d+) took longer than a tick, (\d+) skipped;`)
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
		c.rest = ""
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

func (c *LogCounter) drain() {
	r := bufio.NewReader(c.file)
	for {
		part, err := r.ReadString('\n')
		c.rest += part
		if err != nil {
			if len(c.rest) > 1<<20 {
				c.rest = ""
			}
			return
		}
		c.count(strings.TrimSuffix(c.rest, "\n"))
		c.rest = ""
	}
}

func (c *LogCounter) count(line string) {
	if m := ticksRe.FindStringSubmatch(line); m != nil {
		ran, _ := strconv.ParseInt(m[1], 10, 64)
		skipped, _ := strconv.ParseInt(m[3], 10, 64)
		c.total.Ticks += ran + skipped
		c.total.SkippedTicks += skipped
	} else if refuseRe.MatchString(line) {
		c.total.RefusedMatches++
	}
}
