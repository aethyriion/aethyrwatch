// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package launcher

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The game's .build.info is a text file of '|' separated columns: a header line, then one line per build. A header
// column reads "Name!TYPE:size". The Tags column lists installed language tags such as "deDE" or "enUS" (two lower
// case and two upper case letters). The Branch column names the build branch, such as "us", "kr", or "cn".
//
// A build started without an installed language or with a mismatched retail Battle.net registry region shows a black
// screen. The launcher passes --tank_Locale from Tags and the Windows user's language, and --tank_Region from Branch.

const (
	buildInfoFile    = ".build.info"
	maxBuildInfoSize = 1 << 20
	branchColumn     = "Branch"
	tagsColumn       = "Tags"
	fallbackLocale   = "enUS"
	fallbackRegion   = "US"
	// LocaleAuto picks the language from the build and the Windows user's; LocaleNone passes none.
	LocaleAuto = "auto"
	LocaleNone = "none"
)

var localeTag = regexp.MustCompile(`\b[a-z]{2}[A-Z]{2}\b`)

type buildInfoRow struct {
	branch    string
	tags      string
	hasBranch bool
	hasTags   bool
}

// GameLocale is the language to pass with --tank_Locale, "" for none: LocaleAuto picks one, LocaleNone passes nothing
// and anything else is passed as given. system is the Windows user's language as a game code, "" when unknown.
func GameLocale(game, requested, system string) (string, error) {
	switch requested {
	case LocaleNone:
		return "", nil
	case LocaleAuto, "":
		row, found, err := readBuildInfo(game)
		if err != nil || !found {
			return "", err
		}
		return chooseLocale(row.locales(), system), nil
	}
	return requested, nil
}

// GameRegion returns the region code for --tank_Region from the game's .build.info. It returns "CN" for China builds,
// "US" for other builds, and "" when .build.info has no active build row with a Branch or Tags column.
func GameRegion(game string) (string, error) {
	row, found, err := readBuildInfo(game)
	if err != nil || !found {
		return "", err
	}
	return row.region(), nil
}

func (r buildInfoRow) locales() []string {
	if !r.hasTags {
		return nil
	}
	return slices.Compact(slices.Sorted(slices.Values(localeTag.FindAllString(r.tags, -1))))
}

func (r buildInfoRow) region() string {
	if !r.hasBranch && !r.hasTags {
		return ""
	}
	if isCNBranch(r.branch) {
		return "CN"
	}
	if (r.branch == "" || strings.EqualFold(r.branch, "pro") || strings.EqualFold(r.branch, "live")) && hasCNRegionTag(r.tags) {
		return "CN"
	}
	return fallbackRegion
}

func isCNBranch(branch string) bool {
	b := strings.ToLower(strings.TrimSpace(branch))
	return b == "cn" || strings.HasPrefix(b, "cn_") || b == "procn"
}

func hasCNRegionTag(tags string) bool {
	for _, tok := range strings.FieldsFunc(tags, func(r rune) bool {
		return r == ' ' || r == '\t' || r == ':'
	}) {
		if strings.EqualFold(tok, "CN?") {
			return true
		}
	}
	return false
}

// chooseLocale picks the language to pass; "" when the build lists none to pass.
func chooseLocale(installed []string, system string) string {
	if len(installed) == 0 {
		return ""
	}
	if slices.Contains(installed, system) {
		return system
	}
	if system != "" {
		if code, ok := firstWithPrefix(installed, system); ok {
			return code
		}
	}
	if slices.Contains(installed, fallbackLocale) {
		return fallbackLocale
	}
	return ""
}

func firstWithPrefix(installed []string, system string) (string, bool) {
	for _, code := range slices.Sorted(slices.Values(installed)) {
		if firstTwo(code) == firstTwo(system) {
			return code, true
		}
	}
	return "", false
}

func firstTwo(s string) string {
	if len(s) < 2 {
		return s
	}
	return s[:2]
}

// readBuildInfo reads .build.info from the install root (parent of _retail_) or next to game.
func readBuildInfo(game string) (buildInfoRow, bool, error) {
	if strings.TrimSpace(game) == "" {
		return buildInfoRow{}, false, nil
	}
	dir := filepath.Dir(game)
	parent := filepath.Dir(dir)
	folders := []string{parent}
	if dir != parent {
		folders = append(folders, dir)
	}
	var merged buildInfoRow
	var found bool
	for _, folder := range folders {
		path := filepath.Join(folder, buildInfoFile)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBuildInfoSize {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return buildInfoRow{}, false, err
		}
		row, ok := parseBuildInfoRow(string(data))
		if !ok {
			continue
		}
		if !merged.hasBranch && row.hasBranch {
			merged.branch, merged.hasBranch = row.branch, true
		}
		if !merged.hasTags && row.hasTags {
			merged.tags, merged.hasTags = row.tags, true
		}
		found = true
		if merged.hasBranch && merged.hasTags {
			return merged, true, nil
		}
	}
	return merged, found, nil
}

// parseBuildInfoRow parses Branch and Tags from the active row of .build.info. When an Active column exists, it selects
// an active row ("1") with non-empty Branch or Tags and prefers complete Product "pro" rows. When no Active column
// exists, it uses the first data row with non-empty Branch or Tags.
func parseBuildInfoRow(text string) (buildInfoRow, bool) {
	text = strings.TrimPrefix(text, "\uFEFF")
	rawLines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\n")
	rows := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		if strings.TrimSpace(line) != "" {
			rows = append(rows, line)
		}
	}
	if len(rows) < 2 {
		return buildInfoRow{}, false
	}
	header := strings.Split(rows[0], "|")
	branchCol, tagsCol, activeCol, productCol := -1, -1, -1, -1
	for i, col := range header {
		name, _, _ := strings.Cut(col, "!")
		switch strings.TrimSpace(name) {
		case branchColumn:
			branchCol = i
		case tagsColumn:
			tagsCol = i
		case "Active":
			activeCol = i
		case "Product":
			productCol = i
		}
	}
	if branchCol < 0 && tagsCol < 0 {
		return buildInfoRow{}, false
	}

	extract := func(fields []string) (buildInfoRow, bool) {
		var r buildInfoRow
		if branchCol >= 0 && branchCol < len(fields) {
			if v := strings.TrimSpace(fields[branchCol]); v != "" {
				r.branch, r.hasBranch = v, true
			}
		}
		if tagsCol >= 0 && tagsCol < len(fields) {
			if v := strings.TrimSpace(fields[tagsCol]); v != "" {
				r.tags, r.hasTags = v, true
			}
		}
		return r, r.hasBranch || r.hasTags
	}

	if activeCol < 0 {
		return extract(strings.Split(rows[1], "|"))
	}

	var best buildInfoRow
	bestScore := 0
	for _, line := range rows[1:] {
		fields := strings.Split(line, "|")
		if activeCol >= len(fields) || strings.TrimSpace(fields[activeCol]) != "1" {
			continue
		}
		r, ok := extract(fields)
		if !ok {
			continue
		}
		score := 0
		if r.hasBranch {
			score += 2
		}
		if r.hasTags {
			score += 2
		}
		if productCol >= 0 && productCol < len(fields) && strings.EqualFold(strings.TrimSpace(fields[productCol]), "pro") {
			score++
		}
		if score > bestScore {
			bestScore = score
			best = r
		}
	}
	return best, bestScore > 0
}
