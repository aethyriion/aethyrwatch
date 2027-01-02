// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build owclient

package main

import (
	"image"
	"io"
	"strings"

	"gioui.org/io/clipboard"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"
)

type wikiTopic struct {
	id    string
	label string
}

var wikiTopics = []wikiTopic{
	{id: "start", label: "Getting Started"},
	{id: "hosting", label: "Hosting"},
	{id: "mods", label: "Mods (.res)"},
	{id: "security", label: "Security"},
	{id: "links", label: "Links & Help"},
}

type wikiLinkEntry struct {
	title       string
	description string
	value       string
	canOpen     bool
}

var officialProjectLinks = []wikiLinkEntry{
	{
		title:       "OpenWatch Source (Radicle Web)",
		description: "Browse the public source code, commits, and release tags in your browser.",
		value:       "https://radicle.network/nodes/seed.radicle.at/rad:z4S2XbwjZoabBeiEaVqxuB4Ukvbp9",
		canOpen:     true,
	},
	{
		title:       "OpenWatch Git Clone URL",
		description: "Clone with standard Git (no account required): git clone <url> OpenWatch",
		value:       "https://seed.radicle.at/z4S2XbwjZoabBeiEaVqxuB4Ukvbp9.git",
		canOpen:     false,
	},
	{
		title:       "OpenWatch Radicle Repository ID",
		description: "Clone and seed over P2P Radicle: rad clone <rid> OpenWatch",
		value:       "rad:z4S2XbwjZoabBeiEaVqxuB4Ukvbp9",
		canOpen:     false,
	},
	{
		title:       "cascpack Engine (Radicle Web)",
		description: "Separate AGPL-3.0 Windows tool for inspecting, applying, and restoring .res packages.",
		value:       "https://radicle.network/nodes/seed.radicle.at/rad:z2qFC4knjmDMusVzXNx6GdFFrAhMb",
		canOpen:     true,
	},
	{
		title:       "cascpack Git Clone URL",
		description: "Clone with Git: git clone -c core.autocrlf=false <url> cascpack",
		value:       "https://seed.radicle.at/z2qFC4knjmDMusVzXNx6GdFFrAhMb.git",
		canOpen:     false,
	},
	{
		title:       "How to Build Your Own CascLoader Guide",
		description: "Full specification and walkthrough for OWCP v1 .res packages and recovery backups.",
		value:       cascLoaderGuideURL,
		canOpen:     true,
	},
	{
		title:       "Radicle CLI Download",
		description: "Install Radicle to clone, verify, and help seed OpenWatch repositories.",
		value:       "https://radicle.dev/download",
		canOpen:     true,
	},
}

func (u *launcherUI) activeWikiTopic() string {
	for _, t := range wikiTopics {
		if t.id == u.wikiTopic {
			return t.id
		}
	}
	return wikiTopics[0].id
}

func (u *launcherUI) wikiTopicTab(index int, topic wikiTopic) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		if index >= len(u.wikiTabs) {
			return layout.Dimensions{}
		}
		btn := &u.wikiTabs[index]
		selected := u.activeWikiTopic() == topic.id
		if btn.Clicked(gtx) {
			u.wikiTopic = topic.id
			u.list.Position = layout.Position{}
			gtx.Execute(op.InvalidateCmd{})
		}
		return btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			semantic.SelectedOp(selected).Add(gtx.Ops)
			bg, ink, borderHex := uint32(launcherControl), uint32(launcherMuted), uint32(launcherLine)
			if selected {
				bg, ink, borderHex = launcherHover, launcherInk, launcherAccent
			} else if btn.Hovered() || gtx.Focused(btn) {
				bg, ink = launcherHover, launcherInk
			}
			content := launcherInset(layout.Inset{Left: 12, Right: 12, Top: 7, Bottom: 7}, u.label(13, topic.label, ink))
			border := widget.Border{Color: launcherColor(borderHex), Width: 1, CornerRadius: 8}
			return border.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return launcherCard(gtx, 0, bg, content)
			})
		})
	}
}

func (u *launcherUI) wikiTopicBar(gtx layout.Context) layout.Dimensions {
	if u.wide {
		var children []layout.FlexChild
		for i, topic := range wikiTopics {
			if i > 0 {
				children = append(children, layout.Rigid(layout.Spacer{Width: 6}.Layout))
			}
			children = append(children, layout.Rigid(u.wikiTopicTab(i, topic)))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
	}
	// Compact windows wrap topic buttons cleanly into two balanced rows.
	row1 := layout.Flex{Alignment: layout.Middle}.Layout
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return row1(gtx,
				layout.Rigid(u.wikiTopicTab(0, wikiTopics[0])), layout.Rigid(layout.Spacer{Width: 6}.Layout),
				layout.Rigid(u.wikiTopicTab(1, wikiTopics[1])), layout.Rigid(layout.Spacer{Width: 6}.Layout),
				layout.Rigid(u.wikiTopicTab(2, wikiTopics[2])),
			)
		}),
		layout.Rigid(layout.Spacer{Height: 6}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return row1(gtx,
				layout.Rigid(u.wikiTopicTab(3, wikiTopics[3])), layout.Rigid(layout.Spacer{Width: 6}.Layout),
				layout.Rigid(u.wikiTopicTab(4, wikiTopics[4])),
			)
		}),
	)
}

func (u *launcherUI) wikiSection(title string, paragraphs ...string) layout.Widget {
	rows := make([]layout.Widget, 0, 1+len(paragraphs))
	rows = append(rows, u.headline(17, title))
	for _, p := range paragraphs {
		ink := uint32(launcherMuted)
		if strings.HasPrefix(p, "Tip:") || strings.HasPrefix(p, "Note:") {
			ink = launcherAccent
		}
		rows = append(rows, u.label(13, p, ink))
	}
	return u.panel(rows...)
}

func (u *launcherUI) wikiBullets(title string, bullets ...string) layout.Widget {
	rows := make([]layout.Widget, 0, 1+len(bullets))
	rows = append(rows, u.headline(17, title))
	for _, item := range bullets {
		item := item
		rows = append(rows, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Start}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Top: 6, Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						d := gtx.Dp(5)
						paint.FillShape(gtx.Ops, launcherColor(launcherAccent), clip.Ellipse(image.Rect(0, 0, d, d)).Op(gtx.Ops))
						return layout.Dimensions{Size: image.Pt(d, d)}
					})
				}),
				layout.Flexed(1, u.label(13, item, launcherMuted)),
			)
		})
	}
	return u.panel(rows...)
}

func (u *launcherUI) wikiLinkRow(index int, entry wikiLinkEntry) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		if index >= len(u.wikiOpenBtns) || index >= len(u.wikiCopyBtns) {
			return layout.Dimensions{}
		}
		copyBtn := &u.wikiCopyBtns[index]
		openBtn := &u.wikiOpenBtns[index]
		if copyBtn.Clicked(gtx) {
			gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(entry.value))})
			u.status = "Copied: " + entry.title
			u.statusIsError = false
			gtx.Execute(op.InvalidateCmd{})
		}
		if entry.canOpen && openBtn.Clicked(gtx) {
			if err := openExternalURL(entry.value); err != nil {
				u.failStatus(err.Error())
			} else {
				u.status = "Opened " + entry.title + " in your browser."
				u.statusIsError = false
			}
			gtx.Execute(op.InvalidateCmd{})
		}
		return launcherBorderedCard(gtx, 12, launcherSurface, launcherCardBorder, false, func(gtx layout.Context) layout.Dimensions {
			var actions []layout.FlexChild
			if entry.canOpen {
				actions = append(actions,
					layout.Rigid(u.compactSecondary(openBtn, "Open", true, func() {})),
					layout.Rigid(layout.Spacer{Width: 6}.Layout),
				)
			}
			actions = append(actions, layout.Rigid(u.compactSecondary(copyBtn, "Copy", true, func() {})))
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return launcherStack(gtx,
						u.label(13, entry.title, launcherInk),
						u.label(12, entry.description, launcherMuted),
						u.label(12, entry.value, launcherAccent),
					)
				}),
				layout.Rigid(layout.Spacer{Width: 10}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx, actions...)
				}),
			)
		})
	}
}

func (u *launcherUI) wikiRows() []layout.Widget {
	rows := []layout.Widget{
		u.headline(28, "OpenWatch Wiki"),
		u.wikiTopicBar,
	}
	switch u.activeWikiTopic() {
	case "hosting":
		rows = append(rows,
			u.wikiBullets("Quick Start for Server Hosts",
				"Download or build the matching OpenWatchServer binary from the public Radicle source repository.",
				"Run OpenWatchServer client prepare --game <path-to-Overwatch.exe> once to generate local/client_profile.json (read-only).",
				"Start hosting with Start.cmd (Windows) or OpenWatchServer host --source-url <public-source-url> --game <path> --account <admin> (or --pack <pack-dir> for headless Linux servers).",
				"Under OpenWatch Snapshot License v1.0 (Section 2), every public server must set --source-url to a free, publicly accessible copy of the exact Corresponding Source it runs. Monetization and paywalls are prohibited (Section 3).",
			),
			u.wikiBullets("Ports to Forward",
				"TCP 13726: Authenticated SRP-6a password sign-in and account registration.",
				"TCP 13724: Lobby service.",
				"UDP 13730: Live game match traffic.",
				"TCP 5222, TCP 13729, UDP 3850-3889: Built-in voice chat (only when voice chat is enabled).",
			),
			u.wikiBullets("Accounts, Signup Codes & Integrity",
				"Set a community signup code at runtime with admin switch OW174_SIGNUP_CODE \"your-code\" so players can self-register without sharing passwords.",
				"Clear OW174_SIGNUP_CODE to close new registrations immediately during a raid; existing accounts keep working.",
				"Server integrity checks default to --integrity=enforce with automated tiered bans (--integrity-autoban=enforce|off) and anonymized device tokens. Use --dll-manifest for multi-version launcher verification and --ban-feed to subscribe to signed community ban lists. Optional PC-wide flags (--integrity-handles, --integrity-window) remain off by default.",
				"For players on restricted networks, --ssh-fallback lets the launcher automatically route frozen TCP connections over an SSH tunnel.",
			),
		)
	case "mods":
		rows = append(rows,
			u.wikiSection("What are .res packages?",
				"OWCP v1 .res packages apply custom local assets or seasonal event editions to your Overwatch 1.74 CASC storage using the separate cascpack.exe engine (hosted on Radicle under AGPL-3.0).",
				"OpenWatch does not ship game content or bundle AGPL code. You can keep CascLoader as a standalone app or point the Mods tab at your own copy of cascpack.exe.",
				"Tip: Always keep an independent copy of your clean Overwatch 1.74 folder before experimenting with .res mods.",
			),
			u.wikiBullets("Using the Mods Tab",
				"Download cascpack.exe from the cascpack Radicle repository (link in Mods or Links & Help).",
				"In the Mods tab, select cascpack.exe and a .res package, then click Inspect & check status to preview its package ID and editions.",
				"Close Overwatch before clicking Apply .res package. OpenWatch keeps per-install recovery backups safely outside your game folder.",
				"Click Restore original files any time to revert back to stock 1.74 (works even if the .res file was deleted or moved).",
			),
			u.wikiSection("Compatibility with Clean-Install Checks",
				"Patching CASC files changes data/casc/data indexes and archives on disk. Servers using --pack without a clean_policy.json allow patched clients, while servers enforcing a strict clean-install policy require stock files.",
				"Note: If a server rejects your launch due to CASC data archive differences, open the Mods tab and click Restore original files before joining.",
			),
		)
	case "security":
		rows = append(rows,
			u.wikiBullets("Client-Side Protections (Always On)",
				"Local Lobby & BNet Filtering Proxy: Overwatch.exe never connects directly to remote servers. The launcher filters traffic locally and blocks known dangerous packets (including JAM 20820 RCE, 20819 stream blackout/color-shift, 38301 remote command, and unconsented 38300 checks).",
				"DLL Network Policy: Restricts Overwatch.exe to your chosen server endpoints and blocks telemetry/Blizzard hosts and unauthorized child-process launches.",
				"Process Containment: Launches Overwatch inside a Windows Job Object (ActiveProcessLimit=1, KillOnJobClose) and hooks SetWindowDisplayAffinity so servers cannot black out streams or recordings.",
			),
			u.wikiBullets("Fair-Play Checks & Privacy",
				"Default checks (--integrity=enforce) only run Blizzard's own built-in in-process Overwatch.exe checks (loaded modules inside Overwatch.exe and game memory integrity), plus hashing openwatch.dll so the server verifies the launcher build.",
				"No kernel driver is installed, nothing runs after you close the game, and detections never permanently auto-ban.",
				"Elevated PC-wide checks (external handles and hash-only window rules) are off by default. A server cannot silently turn them on remotely: changing check scope changes the policy digest, forces a new consent popup with a red warning, and any unconsented 38300 packet is dropped by the local Lobby proxy.",
			),
			u.wikiBullets("Signed Updates & Building From Source",
				"Official launcher updates are verified with an offline Ed25519 signing key and SHA-256 checksums before installation.",
				"Building from the public Radicle source with python tools/build.py (without OW_UPDATE_URL/OW_UPDATE_KEY) produces a standalone launcher with auto-updating completely disabled.",
			),
		)
	case "links":
		linkWidgets := make([]layout.Widget, 0, len(officialProjectLinks)+1)
		linkWidgets = append(linkWidgets, u.headline(17, "Official Project Links (Radicle)"))
		for i, entry := range officialProjectLinks {
			linkWidgets = append(linkWidgets, u.wikiLinkRow(i, entry))
		}
		rows = append(rows,
			u.panel(linkWidgets...),
			u.wikiBullets("Quick Troubleshooting",
				"Game won't start on a server: check the Activity panel on the Play tab for the exact reason. Older servers without integrity checks are supported automatically in v1.0.9+.",
				"Need to share logs for support: open Settings, Diagnostics, and click Export logs. Private credentials and settings files are excluded automatically.",
				"Built from source and missing fixes: self-built launchers disable auto-updates by default. Run git pull on the Radicle repo and re-run python tools/build.py.",
				"Antivirus warning on openwatch.dll: DLL injection triggers generic heuristics in some AV tools. Inspect the source on Radicle or build locally with python tools/build.py.",
			),
		)
	default: // "start"
		rows = append(rows,
			u.wikiBullets("First-Time Setup",
				"Open Settings and browse to your lawfully obtained Overwatch 1.74 executable (_retail_\\Overwatch.exe). OpenWatch never modifies your stock Overwatch files.",
				"Return to Play and pick a community server from the list (or click Add to enter a custom host:13726 address).",
				"Click Create account (use a unique username and password, never a Battle.net password). Public community servers on the official feed fill their signup code automatically; private servers will ask for their invite code.",
				"Click Play. If the server uses fair-play checks, review and accept the one-time consent prompt, and the game launches immediately.",
			),
			u.wikiBullets("Automatic Updates",
				"Official launcher builds check the signed feed on startup, every 60 seconds while open, and when you click Refresh.",
				"While signed out and idle, updates install automatically and restart cleanly. While signed in and idle, an Update now button appears in the bottom bar. While in-game, updates wait until you close Overwatch.",
			),
			u.wikiBullets("Linux, Proton & Steam Deck",
				"OpenWatchLauncher.exe is self-contained (openwatch.dll is embedded). Run it through umu-launcher, Lutris, Faugus (with a dedicated prefix and GAMEID=umu-0), Steam Non-Steam Game (GE-Proton 11+ or Proton Experimental), or ./tools/OpenWatchLauncher --gui.",
				"Browse automatically starts in your Linux home folder (Z:\\home\\...), and pasting Linux paths like /home/user/Games/Overwatch/_retail_/Overwatch.exe automatically translates to Z:\\...",
				"If a Linux tiling window manager or Wayland compositor has trouble dragging the custom title bar, launch with OPENWATCH_DECORATED=1.",
			),
		)
	}
	return rows
}
