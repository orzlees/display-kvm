<div align="center">

# DisplayKVM

**Safely switch monitor inputs and control DDC/CI attributes across multiple computers**

[简体中文](README.md) · English

[![Platform](https://img.shields.io/badge/Platform-macOS%20%7C%20Windows%20%7C%20Linux-2563eb?style=flat-square)](#platform-status)
[![Go](https://img.shields.io/badge/Go-%3E%3D%201.27.5-00add8?style=flat-square&logo=go&logoColor=white)](#build-and-package)
[![Desktop](https://img.shields.io/badge/Desktop-Wails%20v3.1.0%20%2B%20React%2019-0f172a?style=flat-square)](#desktop-console-and-five-settings-sections)
[![License](https://img.shields.io/badge/License-MIT-16a34a?style=flat-square)](LICENSE)
[![Status](https://img.shields.io/badge/Release-Prerelease%20Candidate-d97706?style=flat-square)](#download-a-candidate)

[Download](#download-a-candidate) · [Highlights](#key-highlights) · [Desktop Console](#desktop-console-and-five-settings-sections) · [Platform Status](#platform-status) · [Quick Start](#quick-start) · [CLI Overview](#3-cli-overview) · [Documentation](#documentation-map)

</div>

---

> [!NOTE]
> **Prerelease candidate & verification boundaries:** Full-repo Batch-01..12 audit hardening, cross-platform CI static checks and test gates, frontend runtime license export, the rebuilt desktop console, file-only rotating logging with dual-process live reload, configuration change history with one-click Undo, app-wide shortcuts, and unsaved-draft guards are complete in source. **New candidate archive releases, trusted distribution signing/notarization, and real-hardware verification on Windows, Linux, and macOS global hotkeys / USB events / login startup are not yet complete.** See [Compatibility & Evidence](docs/compatibility.md) (Chinese).

Manage monitor input sources and standard DDC/CI controls through a refined native desktop console, an aligned CLI client, and a local background daemon. **Each computer controls only its own physical monitor connections—no network remote-control service is required.**

<p align="center">
  <img src="docs/assets/readme/connection-overview.svg" alt="Connection example: computer A connects to displays 1 and 2 through DP; computer B connects to both through HDMI, making four video connections." />
</p>

<p align="center">
  <em>Connection diagram (not an application screenshot): two computers connect to the same two displays. DP and HDMI are examples—configure actual input mappings for your own hardware.</em>
</p>

---

## Key Highlights

| Area | Capabilities |
| --- | --- |
| **Ready-to-Use Native Desktop** | Built with **React 19 + Tailwind CSS v4 + Wails v3.1.0**, featuring persisted Light/Dark/System themes, instant Chinese/English language switching, and **Windows 11 Mica** translucent backdrop support. Launching the desktop automatically locates sibling `displaykvmd`, reuses or initializes `~/.config/displaykvm/settings.json`, and starts the daemon; gracefully start or stop the daemon from the sidebar pill, Settings toggle, or grouped system tray menu. |
| **File-Only Rotating Logs & Live Reload** | Daemon and desktop write directly to `displaykvmd.log` and `desktop.log` under `<TempDir>/displaykvm/logs` by default (`warn` level, `10 MB` rotation, `7`-day allowlisted auto-cleanup, and automatic token/secret redaction). **No in-app live log viewer by design**—Settings provides Open Log Folder, Clean Now, and dual-process live reload. The CLI creates no log files by default and records temporary `displaykvm.log` only when `--log-level` or `--log-dir` is explicitly passed. |
| **Change History & One-Click Undo** | One unified settings document stores displays, rules, schedules, logging, and desktop preferences with configurable `history_max_steps` (`0–50`, default `10`). Every substantive save records a private snapshot beforehand, enabling **one-click Undo Last Change** or atomic rollback to any recent snapshot with live reload (automatically backing up pre-restore state). Five draft-editing pages (Targets & Groups, Hotkeys, Automation, Settings, Displays) include unsaved-change leave guards. |
| **One-Click Switching, Safe Preview & Serial VCP** | Supports standard MCCS `VCP 0x60` and the `LG Native Input Protocol (lg_input_alt)` (direct single-display testing without target binding, built-in HDMI/DP/USB-C presets), daemon-managed **5-second safe preview** for saved targets, and strictly serial on-demand VCP control (brightness `0x10`, contrast `0x12`, volume `0x62`, mute `0x8D`) with in-memory caching to prevent concurrent DDC from flickering LG OSDs. |
| **On-Demand Automation & Shortcuts** | Supports instant events, `usb_present` / `usb_absent` presence rules, direct-action schedules (`action`), and `timer` event mode (explicit IANA timezone, fixed `skip` policy), staying on standby when rules/schedules are empty. Includes Wails native **Global Hotkeys** with live OS conflict status and **in-app shortcuts** (`Cmd/Ctrl+1..7`, `Cmd/Ctrl+,`, `Cmd/Ctrl+S`, `Cmd/Ctrl+R`). |
| **Native Save-As Diagnostics & Full CLI Parity** | Diagnostics summarizes daemon health and platform stacks, runs backend/per-display checks, and exports redacted JSON bundles via the OS native **Save As** dialog. The `displaykvm` CLI covers switching, preview, VCP, rules, schedules, config checks, login startup, calibration, and diagnostics with a stable `--json` envelope. |

> [!IMPORTANT]
> Actual control depends on the monitor, DDC/CI setting, drivers, permissions, and video link. When a monitor lacks input readback or loses DDC/CI after switching away, a switch with a valid write receipt is recorded as `sent` (`displaykvm switch` exits `0`); **neither a sent command nor matching readback is visual proof that the target host picture appeared.**

---

## Desktop Console and Five Settings Sections

### Seven Core Modules

| Shortcut | Module | Capabilities |
| --- | --- | --- |
| `Cmd/Ctrl + 1` | **Workbench** | Focused one-click group and single-display switching, current port status, per-display evidence, and inline "I see the picture" confirmation; two-step onboarding when unconfigured; one-click daemon start and reconnect when offline. |
| `Cmd/Ctrl + 2` | **Displays** | Automatic non-forced probe on open with in-memory cache (plus manual Re-probe) and one-click monitor binding. Split into **Input Ports & Test** (`VCP 0x60` / `lg_input_alt` presets & direct single-display testing) and **Picture & Volume** (strictly serial on-demand brightness/contrast/volume/mute controls), with unsaved-draft leave guard. |
| `Cmd/Ctrl + 3` | **Targets & Groups** | Multi-select display groups and target-by-display mapping matrix with quick port presets (auto-creating matching input schemes on save), 5-second safe preview for saved targets, one-click Save & Apply via hot reload, and unsaved-draft guard. |
| `Cmd/Ctrl + 4` | **Automation** | Four unified tabs: **Event Rules** (instant events & `usb_present`/`usb_absent`), **Schedules** (direct `action` or `timer` mode with IANA timezone), **Execution Records** timeline, and read-only **Event Simulator**. Standby when empty, auto-started on first saved rule/schedule, with unsaved-draft guard. |
| `Cmd/Ctrl + 5` | **Hotkeys** | Focus-based global shortcut recorder (temporarily pauses active hotkeys while recording, with 120-second timeout auto-resume), target/scope binding, live OS registration badges (`active` / `conflict` / `unsupported` / `disabled`), and unsaved-draft guard. |
| `Cmd/Ctrl + 6` | **Diagnostics** | Displays daemon health and OS capability stack, runs backend or per-display diagnostics with collapsible raw fields, and exports redacted JSON reports via the native OS Save As dialog. |
| `Cmd/Ctrl + 7` / `,` | **Settings** | Organized into five clear sections (see below), available even while the daemon is offline, with unsaved-draft guards for logging, history steps, and advanced tool paths. |

### Five Settings Sections

| Section | Contents & Behavior |
| --- | --- |
| **1. General** | Appearance theme (System / Light / Dark, synced with native window backdrop and Windows 11 Mica) and Chinese/English interface language—**applied immediately**. |
| **2. Logging** | Shows effective directory and active log file paths (`desktop.log` / `displaykvmd.log`, no in-app log viewer); configures log level (`debug` / `info` / `warn` / `error`), single-file limit (`1–500 MB`), custom directory (native browse), auto-clean toggle, and retention days (UI `0–3650`, backend `>= 0`; setting `0` requires confirmation and removes rotated archives only while protecting active logs); provides Open Log Folder, Clean Now, Restore Defaults, and **dual-process live reload** on save. |
| **3. Background Service & Autostart** | Independent "Background Service Status" master toggle (pauses switching, global hotkeys, and automation when stopped) plus separate per-user login autostart toggles for the background service and desktop app. |
| **4. Configuration & Change History** | Unified settings file actions (native New / Open / Save As / Reload dialogs with overwrite confirmation) plus Change History & Rollback (`0–50` retention steps, **Undo Last Change**, and per-snapshot atomic restore). |
| **5. Advanced** | Collapsed by default; reveals OS-appropriate absolute executable path overrides (`tool_path`, plus `busctl_path` / `udevadm_path` on Linux) with native file pickers. |

> **In-app shortcuts:** Beyond `Cmd/Ctrl + 1..7` (switch pages) and `Cmd/Ctrl + ,` (open Settings), press `Cmd/Ctrl + S` to save the active page draft, `Cmd/Ctrl + R` to refresh the active view, `?` to open the keyboard shortcuts quick-reference dialog, and `Escape` to collapse the narrow-window navigation drawer. Primary modifiers are scoped by OS: **macOS responds only to `Cmd`, and non-macOS responds only to `Ctrl`**. Automatically suppressed inside text inputs, IME composition, global hotkey recording, modal dialogs, and open dropdown listboxes (`listbox`).

---

## Platform Status

| Platform | Control & OS Capabilities | Candidate Packaging & Baseline | Real-Hardware Verification Status |
| --- | --- | --- | --- |
| **macOS Apple Silicon** | Bundled `m1ddc v1.3.1` (`VCP 0x60`, `lg_input_alt`, allowlisted generic VCP); CGO IOKit USB/wake events; Carbon global hotkeys; LaunchAgent login startup | `arm64` `.app` bundle & core archive; minimum deployment target macOS 13; ad-hoc signed, not notarized | Partially exercised on developer hardware; **real global hotkeys, USB hot-plug, login startup, sleep/wake, and broader monitor chains still require systematic manual verification** |
| **macOS Intel** | Display-control backend unavailable | Source candidate only; no usable display-control backend | **Unsupported / Not verified** |
| **Windows amd64 / arm64** | Native DXVA2 standard & generic VCP; amd64 AMD ADL & experimental NVIDIA NVAPI LG paths (full EDID up to `4096B`); WebView2 + Windows 11 Mica; HKCU Run login startup | Portable desktop ZIP (`displaykvm.exe` + `displaykvmd.exe` + `displaykvm-cli.exe`) & core archive; minimum baseline Windows 10 1803 (build 17134) | Verified via code, host regression unit tests, and dual-arch cross-compilation; **not yet verified on real Windows hardware** |
| **Linux amd64 / arm64** | Compatible with `ddcutil >= 2` (generic VCP, optional `drm_connector_id`) and `systemd >= 252` (`busctl`/`udevadm`); X11 / Wayland Portal hotkeys; XDG Autostart | Core archive (Debian 12 `ddcutil 3.0.2` / `systemd 258` payloads) + GTK3/WebKit2GTK 4.1 desktop archive (Debian 12 / glibc 2.36 baseline) | Verified via code, headless unit tests, and rc12 core payload gates; **Linux GTK3 desktop archive and real Linux hardware/distro runtime are not yet verified** |

**Passing builds, unit tests, or cross-compilation is not proof of real-system or hardware compatibility.** See [Compatibility & Evidence](docs/compatibility.md) and the [Cross-Platform Install & Permissions Guide](docs/usage/platforms.md) (both Chinese).

<details>
<summary>Platform technical details and protocol limits</summary>

- **macOS:** `m1ddc v1.3.1` addresses monitors by UUID for `input` / `input-alt` (decimal input values) and allowlisted generic VCP attributes (`luminance`/`contrast`/`volume`/`mute`, etc.). `lg_input_alt` has no reliable readback (`unsupported_operation`), does not offer 5-second preview, and supports direct single-display testing recorded as `sent`. If `DDC communication failure` occurs via a dock or DisplayPort MST/branch hub, retry with a direct USB-C→DP / HDMI cable.
- **Windows:** Standard and generic VCP use native DXVA2 with no external display tool. AMD ADL and experimental NVIDIA NVAPI LG paths are `amd64`-only, require installed vendor drivers and unique full-EDID matching (up to `4096B`), have no reliable readback, omit 5-second preview, and never fall back automatically to standard VCP. The local filesystem must support directory case-rule queries and endpoint replacement; security checks reject loose ACLs or reparse points without altering existing permissions.
- **Linux:** Runtime checks accept `ddcutil >= 2` and `systemd >= 252`. The host still needs `i2c-dev`, I2C device permissions (e.g., `i2c` group), D-Bus/logind/udev, and system GTK 3 + WebKit2GTK 4.1 libraries for the desktop binary. DisplayKVM never installs system services or modifies device permissions automatically.

</details>

---

## Download a Candidate

**[Browse GitHub Releases for the latest prerelease candidates and downloads →](https://github.com/orzlees/display-kvm/releases)**

Pick the archive matching your OS, CPU architecture, and package type, and verify its accompanying `SHA-256` checksum file:

- The release pipeline organizes **11 archives** (6 core + macOS arm64 desktop + Windows amd64/arm64 desktop + Linux amd64/arm64 GTK3 desktop); refer to each release page for the exact published assets and checksums.
- Prerelease archives have no trusted distribution signature (macOS is ad-hoc signed and unnotarized) and are intended for local evaluation and manual verification.

---

## Quick Start

### 1. Launch the Desktop App Directly (Recommended)

No manual config creation or terminal daemon launch is required. Launching the desktop app automatically:
1. Locates sibling `displaykvmd` (`displaykvmd.exe` on Windows; falls back to `PATH`);
2. Reuses your configured login-startup settings path or reuses/initializes the unified default `~/.config/displaykvm/settings.json` (auto-populating sibling `m1ddc` on macOS);
3. Starts the daemon detached, connects over private loopback IPC, and begins writing rotating file logs (`displaykvmd.log` and `desktop.log`).

<details>
<summary>macOS Apple Silicon launch steps</summary>

Move the complete `DisplayKvm.app` bundle to `/Applications/DisplayKvm.app` (or `~/Applications/DisplayKvm.app`), then double-click or run:

```sh
open /Applications/DisplayKvm.app
# Bundled CLI path:
/Applications/DisplayKvm.app/Contents/MacOS/displaykvm-cli --help
```

</details>

<details>
<summary>Windows amd64 / arm64 launch steps</summary>

Extract `displaykvm-desktop-<version>-windows-<arch>.zip` to a supported local folder, keeping `displaykvm.exe`, `displaykvmd.exe`, and `displaykvm-cli.exe` together, then double-click or run in PowerShell:

```powershell
.\displaykvm.exe
# Bundled CLI:
.\displaykvm-cli.exe help
```

See the [Windows Candidate Guide](docs/usage/windows-candidate.md) (Chinese) for layout and prerequisites.

</details>

<details>
<summary>Linux amd64 / arm64 GTK3 launch steps</summary>

Place `displaykvm` from the matching Linux GTK3 desktop archive alongside `displaykvmd` (and bundled tool payloads) from the matching Linux core archive, ensure GTK 3, WebKit2GTK 4.1, and I2C/D-Bus permissions are present, and launch:

```sh
./displaykvm
```

See the [Cross-Platform Install & Permissions Guide](docs/usage/platforms.md) (Chinese) for dependencies and `DisplayKvm.desktop` setup.

</details>

### 2. Two-Step Setup & Everyday Operation

- **Two-step onboarding:** Open **Displays** to auto-probe, bind physical monitors, and test ports (`VCP 0x60` or `lg_input_alt`) → open **Targets & Groups** to map each host with quick presets and click Save & Apply.
- **Three places to start/stop the daemon:** Bottom-left sidebar status pill, **Settings → Background Service & Autostart**, or the system tray menu. Closing the window hides to the tray; quitting from the tray closes only the desktop client while **keeping the daemon running**.
- **Instant mistake recovery:** Every saved configuration change automatically records a snapshot (10 steps by default). Open **Settings → Configuration & Change History** to click **Undo Last Change** or restore any earlier snapshot atomically with live reload.
- **Upgrading:** Always upgrade daemon and desktop together—stop the older daemon from the app or tray and quit the older desktop client before launching the new version.

### 3. CLI Overview

The source/core CLI is `displaykvm` (bundled as `displaykvm-cli` / `displaykvm-cli.exe` in desktop packages). See the [Full CLI Reference](docs/usage/cli.md) (Chinese).

```sh
# List displays, inspect daemon status, and run live probes
displaykvm list
displaykvm --json status --probe

# Dry-run before switching, or run a daemon-managed 5-second safe preview
displaykvm switch --target TARGET_ID --group GROUP_ID --dry-run
displaykvm switch --target TARGET_ID --group GROUP_ID
displaykvm preview start --target TARGET_ID --group GROUP_ID

# Generic VCP read/write (supports brightness / contrast / volume / mute or 0x hex codes; 0 is allowed)
displaykvm vcp get --display DISPLAY_ID --code brightness
displaykvm vcp set --display DISPLAY_ID --code volume --value 0

# Offline config check & opt-in CLI troubleshooting log (CLI writes no log files by default)
displaykvm config check --file ~/.config/displaykvm/settings.json
displaykvm --log-level debug --log-dir /tmp/dk-debug diagnose --display DISPLAY_ID
```

<details>
<summary>Advanced: prepare a config manually and launch displaykvmd from a terminal</summary>

Pass the **absolute path** to a complete settings document (`displaykvmd` bootstraps fallback logging to `<TempDir>/displaykvm/logs/displaykvmd.log` and hot-switches to your `logging` section immediately after loading the file):

```sh
# macOS / Linux
displaykvmd -settings '/absolute/path/to/settings.json'
```

```powershell
# Windows (PowerShell)
.\displaykvmd.exe -settings 'C:\Users\USERNAME\.config\displaykvm\settings.json'
```

</details>

---

## Five-Second Input Preview

Saved targets can be tested safely from **Targets & Groups** or via `displaykvm preview start`:

- The daemon processes displays **one by one**: reads the actual current input as the return point → switches to the target → holds for 5 seconds starting when the switch call returns (verification readback counts toward those 5 seconds) → restores and verifies the original input.
- Skips switching if pre-read fails, readback is unavailable, or the display is already on the target input; reports a conflict without overwriting if a third unknown input is read before restore; stops remaining displays if any display fails, conflicts, or ends unknown.
- Managed entirely by the daemon—closing the UI does not cancel restoration. After disconnection, inspect the original session (`displaykvm preview status`) rather than starting a new preview.
- macOS `lg_input_alt` and Windows AMD/NVIDIA LG paths lack reliable readback and do not offer 5-second preview. See [Five-Second Input Preview](docs/usage/input-preview.md) (Chinese).

---

## Build and Package

<details>
<summary>Source development, desktop builds, and candidate packaging commands</summary>

Requires **Go `>= 1.27.5`** (optionally pinned via `DISPLAYKVM_GO_VERSION`; version pins are maintained in `build/version-pins.env` and `desktop/frontend/.nvmrc`). The desktop app is a separate Go module; `-tags production` builds require running `sh desktop/build-frontend.sh` with **Node.js 22 LTS** / npm first (pass `--skip-install` when dependencies are already installed). In addition to generating `desktop/uiassets/dist/`, the script exports runtime licenses to `desktop/uiassets/dist-licenses/frontend-licenses.json` and runs `desktop/frontend/scripts/check-frontend-guards.mjs` (pass `--check-unused` to check unused entries; pure Go tests `go -C desktop test ./...` need no Node.js). macOS desktop builds also require Xcode/Clang and CGO (`GOTOOLCHAIN=local`); `build/build-core.sh` automatically enables `CGO_ENABLED=1` and `MACOSX_DEPLOYMENT_TARGET=13.0` when building native-arch `displaykvmd` on a macOS host.

```sh
# 1. Source development: create/check settings, launch daemon, and run CLI
go run ./cmd/displaykvm config new --file '/absolute/settings.json'
go run ./cmd/displaykvm config check --file '/absolute/settings.json'
go run ./cmd/displaykvmd -settings '/absolute/settings.json'
go run ./cmd/displaykvm status --probe

# 2. Build and package the macOS Apple Silicon desktop candidate (pass --version to inject a temporary Info.plist version)
sh desktop/build-frontend.sh
sh desktop/build-macos.sh --version 0.0.1-dev
sh packaging/package.sh desktop --app desktop/bin/DisplayKvm.app --run-id local-desktop

# 3. Build and package a core candidate (pass native --linux-tools-run-id for Linux targets)
# Native-arch displaykvmd on macOS automatically uses CGO_ENABLED=1 and MACOSX_DEPLOYMENT_TARGET=13.0
sh build/build-core.sh --target darwin-arm64 --version 0.0.1-dev --run-id local-core
sh packaging/package.sh core --run-id local-core

# 4. Cross-build and package the Windows desktop candidate (requires matching core & frontend builds)
sh build/build-core.sh --target windows-amd64 --version 0.0.1-dev --run-id local-win-core
sh desktop/build-frontend.sh
sh build/build-windows.sh --target windows-amd64 --version 0.0.1-dev --run-id local-win-gui
sh packaging/package.sh windows --app build/out/local-win-gui/displaykvm.exe --core-run-id local-win-core --run-id local-win-desktop

# 5. Build and package the Linux GTK3 desktop candidate on native Debian 12 (amd64/arm64)
sh desktop/build-frontend.sh
sh build/build-linux-desktop.sh --target linux-amd64 --version 0.0.1-dev --run-id local-linux-gui
sh packaging/package.sh linux-desktop --app build/out/local-linux-gui/stage/displaykvm --run-id local-linux-desktop

# 6. Local CI-equivalent tests and verification gates
bash build/ci/local-check.sh --full   # or --lint (static checks, cross go vet, and Python gate tests only)
bash build/ci/unix-go-test.sh --mode macos --race --offline   # or --mode linux
pwsh -NoProfile -File build/ci/windows-native.ps1 -BuildArch amd64   # or arm64
(cd desktop/frontend && npm run lint && npm run typecheck && npx vitest run && npm run test:scripts)
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest build/linux/test_bundle.py build/test_ci_artifacts.py build/test_ci_gates.py build/test_windows_ci_guards.py
```

See the [Build Guide](build/README.md) and [Packaging Guide](packaging/README.md) (both Chinese) for prerequisites and flags.

</details>

---

## Documentation Map

| Category | Document | Scope |
| --- | --- | --- |
| **User Guides** | [Documentation Index](docs/README.md) (Chinese) | Central documentation directory |
| **User Guides** | [Desktop UI & Feature Overview](docs/usage/README.md) (Chinese) | All 7 modules, 5 Settings sections, VCP, automation, and shortcuts |
| **User Guides** | [Cross-Platform Install & Permissions](docs/usage/platforms.md) (Chinese) | Windows / macOS / Linux install, I2C/DDC/drivers/dependencies & autostart |
| **User Guides** | [Config, Rotating Logs & Rollback](docs/usage/logging-and-history.md) (Chinese) | `settings.json`, `logging` section, file-only cleanup, Undo & draft guards |
| **User Guides** | [Full CLI Reference](docs/usage/cli.md) (Chinese) | All subcommands, exit codes, JSON envelope & `--log-level`/`--log-dir` |
| **Guides & Safety** | [Five-Second Input Preview](docs/usage/input-preview.md) (Chinese) | Safe preview state machine, recovery limits & link boundaries |
| **Guides & Safety** | [Windows Candidate Guide](docs/usage/windows-candidate.md) (Chinese) | Windows portable layout, DXVA2/ADL/NVAPI, Mica & verification scope |
| **Support** | [Troubleshooting](docs/troubleshooting.md) (Chinese) | Log-driven debugging, Undo recovery, native diagnostic export & quick fixes |
| **Support** | [Compatibility & Evidence](docs/compatibility.md) (Chinese) | Platform matrix, evidence levels & honest hardware verification boundaries |
| **Development** | [Contracts](docs/contracts.md) · [Build](build/README.md) · [Packaging](packaging/README.md) · [Releases](docs/releases.md) · [Development](docs/development/README.md) · [Contributing](CONTRIBUTING.md) (Chinese) | Schemas, source builds, candidate packaging, release readiness & contribution rules |

## Licenses

Project core code is licensed under the [MIT License](LICENSE). Go, Wails, React, `m1ddc`, and bundled third-party components retain their own licenses. Desktop production builds automatically export the frontend runtime dependency license manifest and texts (`frontend-licenses.json` and `texts/`), which `packaging/notices` validates and bundles under `licenses/displaykvm-desktop/frontend/` in distribution archives; keep the notices, licenses, source materials, manifests, and checksums under `packaging/` and `third_party/` when redistributing.
