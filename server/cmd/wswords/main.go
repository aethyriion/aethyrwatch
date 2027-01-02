// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

// Command wswords writes the words the Workshop reads from the game to a file, for a server without an install
// (workshop.Words): the server reads workshop.WordsFile in its data folder.
//
// usage: wswords <file>   (OW_CLIENT_EXE: the install; OPENWATCH_CACHE: the made graph data)
package main

import (
	"fmt"
	"os"

	"openwatch/internal/casc"
	"openwatch/internal/game/gamedata"
	"openwatch/internal/game/workshop"
	"openwatch/internal/paths"
)

func main() {
	if len(os.Args) != 2 {
		must(fmt.Errorf("usage: wswords <file>"))
	}
	exe := os.Getenv("OW_CLIENT_EXE")
	root, err := casc.GameRoot(exe)
	must(err)
	src, err := gamedata.OpenSource(root)
	must(err)
	dir, err := paths.FindData()
	must(err)
	store, err := gamedata.Load(exe, os.Getenv("OPENWATCH_CACHE"), dir)
	must(err)
	words, err := workshop.RecordWords(src, store)
	must(err)
	must(words.Write(os.Args[1]))
	local := 0
	for _, texts := range words.Local {
		local += len(texts)
	}
	fmt.Printf("%d assets, %d texts in %d other languages\n", len(words.Assets), local, len(words.Local))
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "wswords:", err)
		os.Exit(1)
	}
}
