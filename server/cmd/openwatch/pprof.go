// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build !owclient || !windows

package main

import (
	"net"
	"net/http"
	_ "net/http/pprof" // the profile handlers on http.DefaultServeMux, served only when OW_PPROF names an address
	"os"
	"slices"
)

// init serves Go's profiler on OW_PPROF (a loopback address such as 127.0.0.1:6060) when it is set: a tick-cost collapse in a
// real game (pf1: Torbjörn's turret, 625 -> 70 ticks/10 s) can then be profiled while it happens. Unset, nothing listens.
func init() {
	addr := os.Getenv("OW_PPROF")
	if addr == "" || slices.Contains(os.Args, "host") && !slices.Contains(os.Args, "--supervised") {
		return // the host process only starts the server process again: the matches run in the second, which has --supervised
	}
	if host, _, err := net.SplitHostPort(addr); err != nil || (host != "127.0.0.1" && host != "localhost") {
		return // loopback only
	}
	go func() { _ = http.ListenAndServe(addr, nil) }()
}
