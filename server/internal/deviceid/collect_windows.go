// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

//go:build windows

package deviceid

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"openwatch/internal/fileutil"
)

const (
	keyWow6464Key        = 0x0100
	regBinary            = 3
	cryptProtectUIForbid = 0x01
	seedMagicDPAPI       = "OWDS1"
	rsmbSignature        = 0x52534D42 // 'RSMB'
	maxSMBIOSBytes       = 4 << 20
	maxTPMBlobBytes      = 16 << 10
	tbsVersionTwo        = 2
	tbsIncludeTPM20      = 0x00000004
	tbsLocalityZero      = 0
	tbsPriorityNormal    = 200
)

var (
	dpapiEntropy  = []byte("openwatch-device-seed-v1")
	installRegKey = `Software\OpenWatch`
	installRegVal = "DeviceSeed"

	ntdll              = syscall.NewLazyDLL("ntdll.dll")
	procWineGetVersion = ntdll.NewProc("wine_get_version")

	kernel32                   = syscall.NewLazyDLL("kernel32.dll")
	procGetVolumeInformationW  = kernel32.NewProc("GetVolumeInformationW")
	procGetSystemFirmwareTable = kernel32.NewProc("GetSystemFirmwareTable")

	advapi32            = syscall.NewLazyDLL("advapi32.dll")
	procRegCreateKeyExW = advapi32.NewProc("RegCreateKeyExW")
	procRegSetValueExW  = advapi32.NewProc("RegSetValueExW")

	crypt32                = syscall.NewLazyDLL("crypt32.dll")
	procCryptProtectData   = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32.NewProc("CryptUnprotectData")

	ncrypt                    = syscall.NewLazyDLL("ncrypt.dll")
	procNCryptOpenStorageProv = ncrypt.NewProc("NCryptOpenStorageProvider")
	procNCryptGetProperty     = ncrypt.NewProc("NCryptGetProperty")
	procNCryptFreeObject      = ncrypt.NewProc("NCryptFreeObject")

	tbsDLL                 = syscall.NewLazyDLL("tbs.dll")
	procTbsiContextCreate  = tbsDLL.NewProc("Tbsi_Context_Create")
	procTbsipSubmitCommand = tbsDLL.NewProc("Tbsip_Submit_Command")
	procTbsipContextClose  = tbsDLL.NewProc("Tbsip_Context_Close")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

type tbsContextParams2 struct {
	version uint32
	flags   uint32
}

func isWine() bool {
	return procWineGetVersion.Find() == nil
}

func collectPlatform(stateDir string) map[int]string {
	out := make(map[int]string, NumBuckets)
	if v := collectTPM(); v != "" {
		out[BucketTPM] = v
	}
	if v := collectOSBucket(); v != "" {
		out[BucketOS] = v
	}
	if v := collectHWBucket(); v != "" {
		out[BucketHW] = v
	}
	if v := collectInstallSecret(stateDir); v != "" {
		out[BucketInstall] = v
	}
	return out
}

// collectTPM reads a TPM 2.0 public endorsement key hash without requiring
// administrator privileges. Returns "" if absent, restricted, or under Wine.
func collectTPM() string {
	if isWine() {
		return ""
	}
	if v := readTPMNCrypt(); v != "" {
		return v
	}
	if v := readTPMTBS(); v != "" {
		return v
	}
	return readTPMEKCertRegistry()
}

func readTPMNCrypt() string {
	if procNCryptOpenStorageProv.Find() != nil || procNCryptGetProperty.Find() != nil || procNCryptFreeObject.Find() != nil {
		return ""
	}
	provName, err := syscall.UTF16PtrFromString("Microsoft Platform Crypto Provider")
	if err != nil {
		return ""
	}
	var hProv uintptr
	r, _, _ := procNCryptOpenStorageProv.Call(uintptr(unsafe.Pointer(&hProv)), uintptr(unsafe.Pointer(provName)), 0)
	if r != 0 || hProv == 0 {
		return ""
	}
	defer procNCryptFreeObject.Call(hProv)

	propName, err := syscall.UTF16PtrFromString("PCP_EKPUB")
	if err != nil {
		return ""
	}
	var size uint32
	r, _, _ = procNCryptGetProperty.Call(hProv, uintptr(unsafe.Pointer(propName)), 0, 0, uintptr(unsafe.Pointer(&size)), 0)
	if r != 0 || size < 32 || size > maxTPMBlobBytes {
		return ""
	}
	buf := make([]byte, size)
	r, _, _ = procNCryptGetProperty.Call(hProv, uintptr(unsafe.Pointer(propName)), uintptr(unsafe.Pointer(&buf[0])), uintptr(size), uintptr(unsafe.Pointer(&size)), 0)
	runtime.KeepAlive(buf)
	if r != 0 || size < 32 || int(size) > len(buf) {
		return ""
	}
	return hashTPMEK("pcp:", buf[:size])
}

func readTPMTBS() string {
	if procTbsiContextCreate.Find() != nil || procTbsipSubmitCommand.Find() != nil || procTbsipContextClose.Find() != nil {
		return ""
	}
	params := tbsContextParams2{version: tbsVersionTwo, flags: tbsIncludeTPM20}
	var hCtx uintptr
	r, _, _ := procTbsiContextCreate.Call(uintptr(unsafe.Pointer(&params)), uintptr(unsafe.Pointer(&hCtx)))
	runtime.KeepAlive(&params)
	if r != 0 || hCtx == 0 {
		return ""
	}
	defer procTbsipContextClose.Call(hCtx)

	// Persistent TPM 2.0 Endorsement Key handles: RSA-2048 EK, then ECC P-256 EK.
	for _, handle := range []uint32{0x81010001, 0x81010002} {
		var cmd [14]byte
		binary.BigEndian.PutUint16(cmd[0:2], 0x8001)      // TPM_ST_NO_SESSIONS
		binary.BigEndian.PutUint32(cmd[2:6], 14)          // commandSize
		binary.BigEndian.PutUint32(cmd[6:10], 0x00000173) // TPM_CC_ReadPublic
		binary.BigEndian.PutUint32(cmd[10:14], handle)

		resp := make([]byte, 4096)
		respLen := uint32(len(resp))
		r, _, _ := procTbsipSubmitCommand.Call(
			hCtx,
			tbsLocalityZero,
			tbsPriorityNormal,
			uintptr(unsafe.Pointer(&cmd[0])),
			uintptr(len(cmd)),
			uintptr(unsafe.Pointer(&resp[0])),
			uintptr(unsafe.Pointer(&respLen)),
		)
		runtime.KeepAlive(&cmd)
		runtime.KeepAlive(resp)
		if r != 0 || respLen < 16 || int(respLen) > len(resp) {
			continue
		}
		if binary.BigEndian.Uint16(resp[0:2]) != 0x8001 {
			continue
		}
		if binary.BigEndian.Uint32(resp[6:10]) != 0 {
			continue
		}
		pubSize := int(binary.BigEndian.Uint16(resp[10:12]))
		if pubSize < 32 || 12+pubSize > int(respLen) {
			continue
		}
		if v := hashTPMEK("tbs:", resp[12:12+pubSize]); v != "" {
			return v
		}
	}
	return ""
}

func readTPMEKCertRegistry() string {
	const basePath = `SYSTEM\CurrentControlSet\Services\TPM\WMI\Endorsement\EKCertStore\Certificates`
	hKey, err := regOpen(syscall.HKEY_LOCAL_MACHINE, basePath, syscall.KEY_READ|keyWow6464Key)
	if err != nil {
		return ""
	}
	defer syscall.RegCloseKey(hKey)

	subkeys := regEnumSubkeys(hKey)
	slices.Sort(subkeys)
	for _, sub := range subkeys {
		subH, err := regOpen(hKey, sub, syscall.KEY_READ|keyWow6464Key)
		if err != nil {
			continue
		}
		blob, berr := regQueryBinary(subH, "Blob", maxTPMBlobBytes)
		_ = syscall.RegCloseKey(subH)
		if berr == nil && len(blob) >= 64 {
			if v := hashTPMEK("ekcert:", blob); v != "" {
				return v
			}
		}
	}
	return ""
}

func collectOSBucket() string {
	mg := regReadStringHKLM(`SOFTWARE\Microsoft\Cryptography`, "MachineGuid")
	sqm := regReadStringHKLM(`SOFTWARE\Microsoft\SQMClient`, "MachineId")
	vol, hasVol := systemVolumeSerial()
	return buildOSBucket(mg, sqm, vol, hasVol)
}

func systemVolumeSerial() (uint32, bool) {
	if procGetVolumeInformationW.Find() != nil {
		return 0, false
	}
	drive := strings.TrimSpace(os.Getenv("SystemDrive"))
	if drive == "" {
		drive = "C:"
	}
	if !strings.HasSuffix(drive, `\`) {
		drive += `\`
	}
	rootPtr, err := syscall.UTF16PtrFromString(drive)
	if err != nil {
		return 0, false
	}
	var serial uint32
	r, _, _ := procGetVolumeInformationW.Call(
		uintptr(unsafe.Pointer(rootPtr)),
		0, 0,
		uintptr(unsafe.Pointer(&serial)),
		0, 0, 0, 0,
	)
	runtime.KeepAlive(rootPtr)
	if r == 0 || serial == 0 || serial == 0xffffffff {
		return 0, false
	}
	return serial, true
}

func collectHWBucket() string {
	raw := readSMBIOSTable()
	if len(raw) == 0 {
		return ""
	}
	uuid, sysSerial, boardSerial := parseSMBIOS(raw)
	var parts []string
	if !IsPlaceholder(uuid) {
		parts = append(parts, "uuid:"+strings.ToLower(uuid))
	}
	if !IsPlaceholder(boardSerial) {
		parts = append(parts, "board:"+strings.ToLower(boardSerial))
	}
	if !IsPlaceholder(sysSerial) && !strings.EqualFold(sysSerial, boardSerial) {
		parts = append(parts, "sys:"+strings.ToLower(sysSerial))
	}
	return strings.Join(parts, "|")
}

func readSMBIOSTable() []byte {
	if procGetSystemFirmwareTable.Find() != nil {
		return nil
	}
	r, _, _ := procGetSystemFirmwareTable.Call(rsmbSignature, 0, 0, 0)
	size := uint32(r)
	if size < 8 || size > maxSMBIOSBytes {
		return nil
	}
	buf := make([]byte, size)
	r, _, _ = procGetSystemFirmwareTable.Call(rsmbSignature, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(size))
	runtime.KeepAlive(buf)
	got := uint32(r)
	if got < 8 || got > size {
		return nil
	}
	return buf[:got]
}

// parseSMBIOS safely parses a Windows RawSMBIOSData buffer and extracts the
// Type 1 System UUID, Type 1 System Serial Number, and Type 2 Baseboard Serial Number.
func parseSMBIOS(raw []byte) (uuid, sysSerial, boardSerial string) {
	if len(raw) < 8 {
		return "", "", ""
	}
	tableLen := int(binary.LittleEndian.Uint32(raw[4:8]))
	table := raw[8:]
	if tableLen > 0 && tableLen < len(table) {
		table = table[:tableLen]
	}
	off := 0
	for off+4 <= len(table) {
		structType := table[off]
		structLen := int(table[off+1])
		if structLen < 4 || off+structLen > len(table) {
			break
		}
		formatted := table[off : off+structLen]

		pos := off + structLen
		var strs []string
		if pos+1 < len(table) && table[pos] == 0 && table[pos+1] == 0 {
			pos += 2
		} else {
			for pos < len(table) {
				if table[pos] == 0 {
					pos++
					break
				}
				start := pos
				for pos < len(table) && table[pos] != 0 {
					pos++
				}
				strs = append(strs, string(table[start:pos]))
				if pos < len(table) {
					pos++
				}
			}
		}
		if pos <= off {
			break
		}
		off = pos

		switch structType {
		case 1: // System Information
			if uuid == "" && structLen >= 24 {
				uuid = formatSMBIOSUUID(formatted[8:24])
			}
			if sysSerial == "" && structLen >= 8 {
				sysSerial = smbiosString(strs, formatted[7])
			}
		case 2: // Baseboard Information
			if boardSerial == "" && structLen >= 8 {
				boardSerial = smbiosString(strs, formatted[7])
			}
		case 127: // End-of-Table
			return uuid, sysSerial, boardSerial
		}
	}
	return uuid, sysSerial, boardSerial
}

func formatSMBIOSUUID(u []byte) string {
	if len(u) != 16 {
		return ""
	}
	d1 := binary.LittleEndian.Uint32(u[0:4])
	d2 := binary.LittleEndian.Uint16(u[4:6])
	d3 := binary.LittleEndian.Uint16(u[6:8])
	d4 := binary.BigEndian.Uint16(u[8:10])
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", d1, d2, d3, d4, u[10:16])
}

func smbiosString(strs []string, idx byte) string {
	if idx == 0 || int(idx) > len(strs) {
		return ""
	}
	return strings.TrimSpace(strs[idx-1])
}

func collectInstallSecret(stateDir string) string {
	seedPath := ""
	if stateDir != "" {
		seedPath = filepath.Join(stateDir, seedFileName)
	}
	// 1. Try local stateDir file first.
	if seedPath != "" {
		if raw, err := os.ReadFile(seedPath); err == nil {
			if seed, ok := decodeSeedBlob(raw); ok {
				ensureRegistryShadow(raw, seed)
				return hex.EncodeToString(seed)
			}
		}
	}
	// 2. Fall back to HKCU shadow copy so wiping the launcher folder alone does not reset the seed.
	if raw, ok := readRegistryShadow(); ok {
		if seed, valid := decodeSeedBlob(raw); valid {
			if seedPath != "" {
				writeSeedFile(seedPath, raw)
			}
			return hex.EncodeToString(seed)
		}
	}
	// 3. Mint a fresh 32-byte CSPRNG install secret and persist to both locations.
	seed := make([]byte, seedLen)
	if _, err := rand.Read(seed); err != nil {
		return ""
	}
	blob := encodeSeedBlob(seed)
	if seedPath != "" {
		writeSeedFile(seedPath, blob)
	}
	writeRegistryShadow(blob)
	return hex.EncodeToString(seed)
}

func encodeSeedBlob(seed []byte) []byte {
	if !isWine() {
		if protected, err := dpapiProtect(seed); err == nil && len(protected) > 0 {
			out := make([]byte, len(seedMagicDPAPI)+len(protected))
			copy(out, seedMagicDPAPI)
			copy(out[len(seedMagicDPAPI):], protected)
			return out
		}
	}
	out := make([]byte, len(seedMagicPlain)+len(seed))
	copy(out, seedMagicPlain)
	copy(out[len(seedMagicPlain):], seed)
	return out
}

func decodeSeedBlob(raw []byte) ([]byte, bool) {
	if len(raw) > len(seedMagicDPAPI) && string(raw[:len(seedMagicDPAPI)]) == seedMagicDPAPI {
		plain, err := dpapiUnprotect(raw[len(seedMagicDPAPI):])
		if err == nil && len(plain) == seedLen {
			return plain, true
		}
		return nil, false
	}
	if len(raw) == len(seedMagicPlain)+seedLen && string(raw[:len(seedMagicPlain)]) == seedMagicPlain {
		cp := make([]byte, seedLen)
		copy(cp, raw[len(seedMagicPlain):])
		return cp, true
	}
	return nil, false
}

func writeSeedFile(path string, blob []byte) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	_ = fileutil.WriteAtomic(path, blob, 0o600)
}

func readRegistryShadow() ([]byte, bool) {
	if installRegKey == "" {
		return nil, false
	}
	hKey, err := regOpen(syscall.HKEY_CURRENT_USER, installRegKey, syscall.KEY_READ)
	if err != nil {
		return nil, false
	}
	defer syscall.RegCloseKey(hKey)
	raw, err := regQueryBinary(hKey, installRegVal, 4096)
	if err != nil || len(raw) == 0 {
		return nil, false
	}
	return raw, true
}

func ensureRegistryShadow(fileBlob, seed []byte) {
	if existing, ok := readRegistryShadow(); ok {
		if _, valid := decodeSeedBlob(existing); valid {
			return
		}
	}
	if len(fileBlob) > 0 {
		writeRegistryShadow(fileBlob)
		return
	}
	writeRegistryShadow(encodeSeedBlob(seed))
}

func writeRegistryShadow(blob []byte) {
	if installRegKey == "" || len(blob) == 0 {
		return
	}
	if procRegCreateKeyExW.Find() != nil || procRegSetValueExW.Find() != nil {
		return
	}
	subPtr, err := syscall.UTF16PtrFromString(installRegKey)
	if err != nil {
		return
	}
	var hKey syscall.Handle
	r, _, _ := procRegCreateKeyExW.Call(
		uintptr(syscall.HKEY_CURRENT_USER),
		uintptr(unsafe.Pointer(subPtr)),
		0, 0, 0,
		uintptr(syscall.KEY_SET_VALUE),
		0,
		uintptr(unsafe.Pointer(&hKey)),
		0,
	)
	runtime.KeepAlive(subPtr)
	if r != 0 {
		return
	}
	defer syscall.RegCloseKey(hKey)

	valPtr, err := syscall.UTF16PtrFromString(installRegVal)
	if err != nil {
		return
	}
	_, _, _ = procRegSetValueExW.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(valPtr)),
		0,
		regBinary,
		uintptr(unsafe.Pointer(&blob[0])),
		uintptr(len(blob)),
	)
	runtime.KeepAlive(valPtr)
	runtime.KeepAlive(blob)
}

func dpapiProtect(plain []byte) ([]byte, error) {
	if len(plain) == 0 || procCryptProtectData.Find() != nil {
		return nil, syscall.EINVAL
	}
	in := dataBlob{cbData: uint32(len(plain)), pbData: &plain[0]}
	ent := dataBlob{cbData: uint32(len(dpapiEntropy)), pbData: &dpapiEntropy[0]}
	var out dataBlob
	r, _, callErr := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0,
		uintptr(unsafe.Pointer(&ent)),
		0, 0,
		cryptProtectUIForbid,
		uintptr(unsafe.Pointer(&out)),
	)
	runtime.KeepAlive(plain)
	runtime.KeepAlive(dpapiEntropy)
	if r == 0 {
		return nil, callErr
	}
	if out.pbData == nil || out.cbData == 0 {
		return nil, syscall.EINVAL
	}
	defer func() {
		_, _ = syscall.LocalFree(syscall.Handle(uintptr(unsafe.Pointer(out.pbData))))
	}()
	res := make([]byte, out.cbData)
	copy(res, unsafe.Slice(out.pbData, out.cbData))
	return res, nil
}

func dpapiUnprotect(cipher []byte) ([]byte, error) {
	if len(cipher) == 0 || procCryptUnprotectData.Find() != nil {
		return nil, syscall.EINVAL
	}
	in := dataBlob{cbData: uint32(len(cipher)), pbData: &cipher[0]}
	ent := dataBlob{cbData: uint32(len(dpapiEntropy)), pbData: &dpapiEntropy[0]}
	var out dataBlob
	r, _, callErr := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0,
		uintptr(unsafe.Pointer(&ent)),
		0, 0,
		cryptProtectUIForbid,
		uintptr(unsafe.Pointer(&out)),
	)
	runtime.KeepAlive(cipher)
	runtime.KeepAlive(dpapiEntropy)
	if r == 0 {
		return nil, callErr
	}
	if out.pbData == nil || out.cbData == 0 {
		return nil, syscall.EINVAL
	}
	defer func() {
		_, _ = syscall.LocalFree(syscall.Handle(uintptr(unsafe.Pointer(out.pbData))))
	}()
	res := make([]byte, out.cbData)
	copy(res, unsafe.Slice(out.pbData, out.cbData))
	return res, nil
}

func regOpen(root syscall.Handle, path string, access uint32) (syscall.Handle, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var h syscall.Handle
	if err := syscall.RegOpenKeyEx(root, p, 0, access, &h); err != nil {
		return 0, err
	}
	return h, nil
}

func regReadStringHKLM(path, name string) string {
	h, err := regOpen(syscall.HKEY_LOCAL_MACHINE, path, syscall.KEY_READ|keyWow6464Key)
	if err != nil {
		return ""
	}
	defer syscall.RegCloseKey(h)
	nPtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return ""
	}
	var typ, size uint32
	if err := syscall.RegQueryValueEx(h, nPtr, nil, &typ, nil, &size); err != nil || size == 0 || size > 4096 {
		return ""
	}
	if typ != syscall.REG_SZ && typ != syscall.REG_EXPAND_SZ {
		return ""
	}
	buf := make([]uint16, (size+1)/2)
	if err := syscall.RegQueryValueEx(h, nPtr, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &size); err != nil {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func regQueryBinary(h syscall.Handle, name string, maxSize uint32) ([]byte, error) {
	nPtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	var typ, size uint32
	if err := syscall.RegQueryValueEx(h, nPtr, nil, &typ, nil, &size); err != nil {
		return nil, err
	}
	if size == 0 || size > maxSize {
		return nil, syscall.EINVAL
	}
	buf := make([]byte, size)
	if err := syscall.RegQueryValueEx(h, nPtr, nil, &typ, &buf[0], &size); err != nil {
		return nil, err
	}
	return buf[:size], nil
}

func regEnumSubkeys(h syscall.Handle) []string {
	var out []string
	var nameBuf [256]uint16
	for idx := uint32(0); idx < 64; idx++ {
		n := uint32(len(nameBuf))
		err := syscall.RegEnumKeyEx(h, idx, &nameBuf[0], &n, nil, nil, nil, nil)
		if err != nil {
			break
		}
		out = append(out, syscall.UTF16ToString(nameBuf[:n]))
	}
	return out
}
