// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build !windows

package deviceid

import "testing"

func isolateInstallShadowForTest(*testing.T) func() {
	return func() {}
}

func testParseSMBIOSHelper(*testing.T, []byte, string, string, string) {}
