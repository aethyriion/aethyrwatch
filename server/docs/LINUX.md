# Linux support

> This is an independent community project. Blizzard Entertainment and Microsoft do not sponsor or endorse it. All third-party trademarks belong to their owners. You need your own lawfully obtained compatible game client.

The native Linux server runs without a Windows PC. To use a prepared pack on a headless machine, transfer its matching private client profile as well. See [The data pack](GUIDE.md#the-data-pack).
`tools/build.py` writes `OpenWatchServer`, `OpenWatchServer.exe`, `openwatch.exe` (same bytes as `OpenWatchServer.exe`), `OpenWatchLauncher`, `OpenWatchLauncher.exe`, and MinGW `openwatch.dll`.
Play uses Proton or Wine and a compatible local game client.

## Build

The full build needs Git, Python 3, Go 1.27.2+, and MinGW-w64 (`x86_64-w64-mingw32-gcc`, `x86_64-w64-mingw32-g++`).

```bash
# Debian/Ubuntu/Mint example:
sudo apt install git python3 golang-go gcc-mingw-w64-x86-64 g++-mingw-w64-x86-64

go version # Check for Go 1.27.2 or later before continuing.
python3 tools/build.py # OpenWatchServer, OpenWatchServer.exe, openwatch.exe, OpenWatchLauncher, OpenWatchLauncher.exe, openwatch.dll
```

If the distro’s Go package is older than 1.27.2, install Go from https://go.dev/dl/ and put it on `PATH`.

## GUI launcher (`OpenWatchLauncher.exe`) under Proton / umu-launcher

`OpenWatchLauncher.exe` is self-contained (with `openwatch.dll` embedded; it does not need `openwatch.exe`). You can run it directly on Linux via `umu-launcher`, Lutris, Faugus, or Steam:

- **With `umu-launcher` / Lutris / Faugus (recommended):** Point your launcher at `OpenWatchLauncher.exe` with a dedicated prefix (for example `~/.local/share/openwatch/prefix`), `GAMEID=umu-0`, and **GE-Proton** (11+ recommended) or **Proton Experimental**.
- **From a terminal:** Place `OpenWatchLauncher.exe` beside `tools/OpenWatchLauncher` (or in `build/`) and run `./tools/OpenWatchLauncher --gui` (or `./tools/OpenWatchLauncher` with no `OpenWatchLauncher.env` present). The wrapper automatically uses `umu-run` when installed (with `GAMEID=umu-0` and a dedicated XDG prefix `~/.local/share/openwatch/prefix` outside Steam's `compatdata`), falling back to Steam Linux Runtime + Proton if `umu-run` is not installed.
- **Through Steam:** Add `OpenWatchLauncher.exe` as a Non-Steam Game, enable **Force the use of a specific Steam Play compatibility tool**, and select **GE-Proton** or **Proton Experimental**.

Proton tips:
- Clicking **Browse…** in Settings automatically opens in your Linux home directory (`Z:\home\...`), and pasting a Linux path like `/home/user/Games/Overwatch/_retail_/Overwatch.exe` automatically translates to `Z:\...`.
- If your Linux window manager or Wayland compositor has trouble dragging the custom frameless title bar, set `OPENWATCH_DECORATED=1` (`OPENWATCH_DECORATED=1 %command%`) to use native window decorations.

## Proton stack (for CLI `join` / `play`)

`tools/OpenWatchLauncher` (also installed as `build/OpenWatchLauncher`) runs `OpenWatchLauncher.exe` (with `--gui` or when beside the script without `OpenWatchLauncher.env`) or `openwatch.exe` via **`umu-run`** (preferred when installed) or **GE-Proton** / **Proton Experimental** inside **Steam Linux Runtime**.
With no arguments and an `OpenWatchLauncher.env` beside the script, it joins via CLI.

Defaults (auto-detected when unset; override with env vars):

| Piece | Auto-detection / Default | Env |
|---|---|---|
| Runner | `umu-run` when on `PATH` (set `OPENWATCH_NO_UMU=1` to bypass), else Steam Linux Runtime | `OPENWATCH_NO_UMU` |
| Game ID | `umu-0` (for `umu-protonfixes` non-Steam compatibility) | `GAMEID` |
| Wine prefix | `${XDG_DATA_HOME:-$HOME/.local/share}/openwatch/prefix` (outside Steam `compatdata`) | `WINEPREFIX` / `STEAM_COMPAT_DATA_PATH` |
| Steam | `~/.local/share/Steam`, `~/.steam/steam`, or Flatpak Steam | `STEAM_COMPAT_CLIENT_INSTALL_PATH` |
| Proton | `GE-Proton11-12`, newest `GE-Proton*`, `Proton - Experimental`, or newest `Proton 9+` | `PROTON` / `PROTONPATH` |
| Runtime | `SteamLinuxRuntime_4` or `SteamLinuxRuntime_sniper` (only needed without `umu-run`) | `STEAM_LINUX_RUNTIME` |

### 1. Steam

Install Steam for your distro (Flatpak or the native package). Log in once so the library paths exist.

Typical library root:

```text
~/.local/share/Steam
```

If Steam lives elsewhere, set `STEAM_COMPAT_CLIENT_INSTALL_PATH` to that root (the folder that contains `steamapps/`).

### 2. SteamLinuxRuntime_4

In Steam: **Library → Tools** (enable Tools in the filter). Install **Steam Linux Runtime 4.0**.

Confirm:

```bash
ls "$HOME/.local/share/Steam/steamapps/common/SteamLinuxRuntime_4/_v2-entry-point"
```

### 3. GE-Proton 11

The proven build is **GE-Proton11-12** (see `gap-wine-proton`).

1. Open https://github.com/GloriousEggroll/proton-ge-releases/releases
2. Download `GE-Proton11-12.tar.gz` (or the matching `GE-Proton11-12-x86_64` archive).
3. Extract into Steam’s compatibility-tools folder (create it if needed):

```bash
mkdir -p "$HOME/.steam/root/compatibilitytools.d"
tar -C "$HOME/.steam/root/compatibilitytools.d" -xf GE-Proton11-12*.tar.gz
ls "$HOME/.steam/root/compatibilitytools.d/GE-Proton11-12-x86_64/proton"
```

If your extract folder name differs, point `PROTON` at its `proton` script.

Restart Steam if you also use GE-Proton from the Steam UI. `OpenWatchLauncher` calls Proton directly and does not need a Steam game entry for OpenWatch.

### 4. Wine prefix (compatdata)

First run creates the prefix under `compatdata/openwatch`. You can create the directory ahead of time:

```bash
mkdir -p "$HOME/.local/share/Steam/steamapps/compatdata/openwatch"
```

### 5. Check the stack

```bash
test -x build/openwatch.exe && test -f build/openwatch.dll
test -x "${PROTON:-$HOME/.steam/root/compatibilitytools.d/GE-Proton11-12-x86_64/proton}"
test -x "${STEAM_LINUX_RUNTIME:-$HOME/.local/share/Steam/steamapps/common/SteamLinuxRuntime_4}/_v2-entry-point"
```

Host Python is not used for Proton’s own script: SLR supplies a new enough Python. That is why the wrapper goes through SteamLinuxRuntime_4.

## Play: native `host` + Proton `join`

Do **not** use same-machine native `serve` + Proton `play`: Linux has no local game peer lookup, and loopback Admit cannot see the Wine game. Use password join ([CONNECT.md](../CONNECT.md)).

`OpenWatchLauncher` with no arguments reads `OpenWatchLauncher.env` beside the script and joins.
Paths in that file are Linux paths. The script converts them to `Z:` paths (`/tmp/f` becomes `Z:\tmp\f`).
Set `password` in the env file. SteamRuntime drops stdin, so the script writes a one-line temp file for Proton.
You can set `password_file` instead of `password`. On Linux, `account create` / `account password` need `--password-stdin` when there is no console.

Replace the example address and paths with yours.

From a checkout, copy `tools/OpenWatchLauncher.env.example` to `tools/OpenWatchLauncher.env` and run `./tools/OpenWatchLauncher`.
`./build/OpenWatchLauncher` is the same script.

```bash
cp tools/OpenWatchLauncher.env.example tools/OpenWatchLauncher.env
# Set host, account, password, and game.
chmod +x tools/OpenWatchLauncher
./tools/OpenWatchLauncher
```

`dll` is optional. The default is `openwatch.dll` beside `openwatch.exe`.

Arguments skip the env file and go to `openwatch.exe`.
Use arguments for `account` and for a one-off `join` whose paths are already `Z:` paths.

Replace the example paths and source URL with your own. The URL must point to the exact source tree or archive and work without signing in. Prepare the local client compatibility profile once (read-only into `local/client_profile.json`) before hosting or building a data pack:

```bash
./build/OpenWatchServer client prepare \
  --game "/path/to/game/_retail_/<client-executable>.exe"

./build/OpenWatchServer host \
  --source-url https://example.org/openwatch-source \
  --game "/path/to/game/_retail_/<client-executable>.exe" --account host

# In a separate terminal, while the host is running, choose a password at the prompt.
./build/OpenWatchServer account create player
```

If sign-in is refused for “sessions were ended less than 10s ago”, wait and run join again.

## See also

- Server container: [docker/](../docker/)

- `gap-wine-proton` in [KNOWN-GAPS.md](KNOWN-GAPS.md)
