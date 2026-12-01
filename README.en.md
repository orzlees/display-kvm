# displayKvm

[简体中文](README.md) | English

**Switch monitor inputs between computers.**

Manage display inputs and DDC/CI controls with a modern desktop console, command-line client, and local background process. Each computer controls its own monitor connections; no network remote-control service is required.

[Download a candidate](#download-a-candidate) · [Quick start](#quick-start) · [Platform status](#platform-status) · [User guide](docs/usage/README.md) (Chinese) · [MIT license](LICENSE)

> **Prerelease candidate** · Software builds, CI, and archive download checks passed for historical rc12. The rebuilt desktop console, bundled daemon auto-start, graceful start/stop controls, and cross-platform unit tests are now in source; full candidate release archives, signing/notarization, and manual hardware verification on Windows, Linux, and macOS real global hotkeys / USB events are still pending.

![Connection example: computer A connects to displays 1 and 2 through DP; computer B connects to both through HDMI, making four video connections.](docs/assets/readme/connection-overview.svg)

*Connection diagram, not an application screenshot: two computers connect to the same two displays. DP and HDMI are examples; configure input mappings for your own devices.*

## What you can do

- **Ready-to-use desktop console & bundled daemon lifecycle:** Single-page desktop application built with **React 19 + Tailwind CSS v4 + Wails v3.1.0**. Opening the app automatically locates sibling `displaykvmd`, reuses or initializes `~/.config/displaykvm/settings.json`, and launches the background service. Gracefully start or stop the service from the sidebar status pill, Settings master toggle, or system tray menu, alongside grouped tray switching, native icons, and persisted light/dark/system themes.
- **One-click switching & on-demand serial DDC/CI control:** Workbench focuses on one-click group/display switching, current port status, and picture confirmation; Displays & Ports reads and caches brightness (`0x10`), contrast (`0x12`), volume (`0x62`), and mute (`0x8D`) strictly serially on demand (macOS `m1ddc`, Linux `ddcutil >= 2`, Windows DXVA2) to avoid concurrent DDC triggering LG OSD flicker. Supports standard `VCP 0x60` and the `LG Native Input Protocol (lg_input_alt)`, allowing direct single-display testing of `lg_input_alt` without pre-binding targets.
- **One-click save with atomic reload & on-demand automation:** Manage displays, input schemes, groups, targets, event rules, schedules, theme, and global hotkeys in one complete settings document. Redundant checkboxes and two-phase commit modals are removed (only destructive deletes and external file overwrites prompt for confirmation) in favor of one-click Save & Apply via single-port atomic hot reload. Supports `usb_present` / `usb_absent` state rules, direct-action schedules (`action`), and timer events; the rule engine and scheduler stay on standby when empty and start automatically via hot reload once the first rule or schedule is saved.
- **Cross-platform global hotkeys & diagnostics center:** Record shortcuts with focus-based capture and live OS registration/conflict status badges powered by Wails native shortcuts; run backend and per-display diagnostics and export sanitized JSON reports in one click.
- **Aligned CLI sharing the single background process:** `displaykvm` exposes full management parity including `switch`, `preview`, `rules`, `schedules`, `vcp`, `status --probe`, `diagnose`, `calibrate`, `config`, and `startup`.

### Seven Desktop Modules

| Module | Capabilities |
| --- | --- |
| **Workbench** | Dedicated to one-click target switching by display group or individual display, current port status, per-display evidence, and inline "I see the picture" confirmation (shows a two-step onboarding guide when no targets exist). When offline, offers a one-click "Start Background Service" button and reconnect, with manual terminal commands collapsed under Advanced. Workbench no longer includes a bottom VCP control bar—picture and volume controls live in Displays & Ports. |
| **Displays & Ports** | Runs a non-forced probe automatically on page open and caches per-display status in memory (with manual Re-probe) plus one-click physical monitor binding. Splits detail controls into **Tab 1: Input Ports & Test** and **Tab 2: Picture & Volume** (strictly serial on-demand VCP reads with in-memory caching to avoid concurrent DDC causing LG OSD flicker). Supports standard `VCP 0x60` and `LG Native Input Protocol (lg_input_alt)` (automatically uses `0x50 / 0xF4`, built-in presets `HDMI1=144 / HDMI2=145 / DP1=208 / DP2=209 / USB-C=210`, auto-converts common presets when switching protocols), lets you test `lg_input_alt` directly per display without binding targets first, and suggests trying the LG protocol when post-write readback stays unchanged. |
| **Targets & Groups** | Removes redundant checkboxes and two-phase commit modals (confirmations remain only for deletions), replacing them with one-click Save & Apply via single-port atomic hot reload. The target-by-display mapping matrix includes built-in quick presets that atomically create matching input schemes on save, alongside 5-second safe preview with countdown and recovery feedback for saved targets. |
| **Automation** | Four unified tabs: visual event rule builder (instant events and `usb_present` / `usb_absent` presence state), schedules (direct switch `action` or timer-event mode with IANA timezone picker), execution records timeline, and read-only event simulator. Uses one-click Save & Apply; the rule engine and scheduler start on demand (standby when empty, automatically started via hot reload once the first rule or schedule is saved). |
| **Global Hotkeys** | Focus-based shortcut recorder (automatically pauses registered hotkeys during capture), target and scope binding, and live OS registration status badges (`active` / `conflict` / `unsupported` / `disabled`). Stopping the background service pauses global hotkey execution. |
| **Diagnostics** | Backend health and platform stack summary, backend-wide and per-display diagnostic runs, collapsible raw structured details, and one-click sanitized JSON diagnostic export; prompts to start the service when offline. |
| **Settings** | Independent "Background Service Status" master toggle (separate from login autostart toggles; stopping pauses switching, global hotkeys, and automation). Also manages persisted theme selection (system / light / dark synced with native window background), instant Chinese/English language switching, cross-platform native file dialogs (with overwrite confirmation for existing files), independent service & desktop login autostart toggles, and collapsible advanced runtime tool paths (`tool_path` / `busctl_path` / `udevadm_path`). |

Actual control depends on the monitor, DDC/CI, drivers, and connection path. When a display does not support input readback or its DDC path drops after switching away, a switch with a valid send receipt is recorded as `sent` (`displaykvm switch` exits `0`), yet **a submitted command or matching input readback is not visual confirmation that the picture changed.**

## Download a candidate

**[Get v0.0.1-rc.20261109.1 →](https://github.com/orzlees/display-kvm/releases/tag/v0.0.1-rc.20261109.1)**

Choose an archive for your operating system, CPU architecture, and archive type, then check its matching SHA-256 file. The historical rc12 release contains nine archives and nine checksum files; its [build and release workflow](https://github.com/orzlees/display-kvm/actions/runs/42381983666) passed. The updated candidate release pipeline now targets **eleven archives** (6 core + macOS arm64 desktop + Windows amd64/arm64 desktop + Linux amd64/arm64 GTK3 desktop); candidate archives containing the simplified desktop UX, bundled daemon auto-start and graceful toggle, and Linux desktop packages are still pending CI execution and release verification.

These are prerelease candidates, not full installers, and have no trusted distribution signature. The macOS app uses an ad-hoc signature and is not notarized. Packaged applications still require manual real-system verification on Windows/Linux hardware and for macOS real global hotkeys, USB events, login startup, and sleep/wake behavior.

## Platform status

| Platform | Current implementation & candidate scope |
| --- | --- |
| macOS Apple Silicon | arm64 app candidate with bundled `m1ddc v1.3.1` (standard `VCP 0x60`, `lg_input_alt`, and supported standard VCP read/write). Launching the app automatically detects bundled `m1ddc` and starts the background service. Local desktop builds and native `displaykvmd` CGO builds (preserving IOKit USB/wake events) target macOS 13 or later. Real global hotkeys and USB events still require manual hardware verification. |
| macOS Intel | The display-control backend is unavailable. |
| Windows amd64 / arm64 | Native DXVA2 standard VCP read/write (including brightness/contrast/volume/mute), AMD ADL and experimental NVIDIA NVAPI LG paths (full EDID validation expanded up to `4096B` for multi-extension 4K/HDR/DisplayID LG displays), cross-platform native file dialogs, and cross-compiled desktop candidates. Candidate baseline is Windows 10 1803 (build 17134). Not yet verified on Windows hardware. |
| Linux amd64 / arm64 | Runtime gates relaxed to `ddcutil >= 2` (with generic VCP read/write and optional `drm_connector_id`) and `systemd >= 252` (`busctl`/`udevadm`), plus `$XDG_CONFIG_HOME/autostart/` login startup. Includes Debian 12 / glibc 2.36 GTK3/WebKit2GTK 4.1 desktop build & packaging entries (`build/build-linux-desktop.sh`, `DisplayKvm.desktop`, `displaykvm.png`). Debian 12 CI build execution and real Linux hardware/desktop runtime verification are still pending. |

**Implementation and unit-test passes are not evidence of real-system or hardware compatibility.** DDC/CI must be enabled on the monitor, and cabling, docks, drivers, and permissions must allow access. Control while another video input is active depends on the actual connection. See [compatibility and evidence boundaries](docs/compatibility.md) (Chinese).

<details>
<summary>Platform details and verification limits</summary>

**macOS:** Apple Silicon uses bundled `m1ddc v1.3.1`, selecting displays by UUID for `input` / `input-alt` (decimal input values) and allowlisted generic VCP attributes (`luminance`, `contrast`, `volume`, `mute`, etc.). On tested LG monitors, `lg_input_alt` has no reliable readback (matching Windows LG behavior: readback returns `unsupported_operation`, 5-second preview is unavailable, and direct single-display testing without target binding is supported and recorded as `sent`). When `m1ddc` fails, a sanitized single-line error summary (such as `DDC communication failure`) is surfaced over IPC to both CLI and desktop without leaking local directory paths. If `DDC communication failure` occurs through a dock or DisplayPort MST/branch hub, the hub may be blocking DDC/CI—try connecting with a direct USB-C→DP or USB-C→HDMI cable. Global hotkeys register via Wails native Carbon APIs (without requiring Accessibility permission), and the menu bar uses an adaptive template icon. Real macOS global hotkeys, USB hot-plug events, and DDC/CI control while another input is active still require manual hardware verification.

**Windows:** Standard VCP switching and generic VCP read/write use native DXVA2 with no separate display-control tool. The AMD/LG special-protocol path is amd64 only and uses the installed AMD ADL driver, source address `0x50`, and private command `0xF4` (standard VCP `0x60` is not a substitute). The experimental NVIDIA LG path is also Windows amd64 only, requiring an installed NVIDIA driver, `nvapi64.dll` in `System32`, and a unique match for GDI name, full EDID, single GPU, and single-bit output target. Both LG paths validate full EDIDs up to `4096B` (reading multi-block EDIDs and verifying every 128B block checksum), have no reliable readback, and do not offer the five-second preview. Native file dialogs are enabled on Windows alongside Mica backdrop support and light/dark tray ICO assets.

Windows also depends on the required local filesystem capabilities. WebView2, installation, permissions, native file dialogs, global hotkeys, login startup, and real monitor control **have not been verified on Windows hardware** (verified in code, unit tests, and cross-compilation only). See the [task plan](docs/任务计划/【20261105-显示器切换工具开发】.md) (Chinese) for recorded status.

**Linux:** Runtime checks accept `ddcutil >= 2` and `systemd >= 252`. Login autostart manages marker-owned `.desktop` entries under `$XDG_CONFIG_HOME/autostart/` with preferences stored in `$XDG_CONFIG_HOME/DisplayKVM/startup.json`, and cross-OS native file dialogs plus X11/Wayland Portal global hotkeys are wired in code. rc12 includes natively built `ddcutil 3.0.2` and `systemd 258` tool payloads for amd64/arm64 with build and license gates passed. The host still needs I2C device permissions, drivers, and a D-Bus/logind/udev environment; the tools do not install services or change permissions automatically. **Real Linux hardware, desktop host execution, and distribution compatibility have not been verified on target Linux systems** (code and headless unit tests only).

</details>

## Quick start

### 1. Launch the desktop app directly (recommended)

You do not need to create a settings file or start the background process manually from a terminal. Launching the desktop client automatically handles startup:

1. Locates `displaykvmd` (or `displaykvmd.exe` on Windows) in the same directory as the desktop executable, falling back to system `PATH`.
2. Reuses the saved startup profile's configuration path or an existing file at the unified default path `~/.config/displaykvm/settings.json`; if absent, initializes a valid minimal `configuration` v3 document (and on macOS automatically detects sibling `m1ddc` and writes `runtime.tool_path`).
3. Starts `displaykvmd` detached in the background and connects to it.

<details>
<summary>macOS Apple Silicon desktop candidate</summary>

Extract or move the complete `DisplayKvm.app` bundle, then double-click it or launch from a terminal:

```sh
open DisplayKvm.app
# Or launch the bundled binary directly:
DisplayKvm.app/Contents/MacOS/displaykvm
```

The app automatically locates and launches its bundled `displaykvmd` and `m1ddc`. Keep the application bundle and its bundled tools together; the CLI is at `DisplayKvm.app/Contents/MacOS/displaykvm-cli`.

</details>

<details>
<summary>Windows desktop candidate</summary>

Extract `displaykvm-desktop-<version>-windows-<arch>.zip` to a supported local directory, keeping `displaykvm.exe`, `displaykvmd.exe`, and `displaykvm-cli.exe` together, then double-click or run in PowerShell:

```powershell
.\displaykvm.exe
```

The app automatically launches the sibling `displaykvmd.exe` and initializes `~/.config/displaykvm/settings.json`. The CLI in the desktop candidate is `displaykvm-cli.exe`. See the [Windows candidate guide](docs/usage/windows-candidate.md) (Chinese) for its three executables and prerequisites.

</details>

<details>
<summary>Linux GTK3 desktop candidate (amd64 / arm64)</summary>

Download the matching architecture Linux GTK3 desktop archive (`displaykvm-desktop-<version>-linux-<arch>.tar.gz`, containing `displaykvm`, `DisplayKvm.desktop`, and `displaykvm.png`) along with the matching Linux core archive (providing `displaykvmd` and bundled tools). On a host with system GTK 3 and WebKit2GTK 4.1 runtime libraries and I2C/D-Bus permissions, place `displaykvmd` in the same directory as `displaykvm` (or in `PATH`) and run:

```sh
./displaykvm
```

The desktop client locates `displaykvmd` in its directory or `PATH`, reuses or initializes `~/.config/displaykvm/settings.json`, and launches the background service automatically. Optionally install `DisplayKvm.desktop` and `displaykvm.png` into your XDG applications/icons directories (real Linux desktop host execution is still pending verification).

</details>

### 2. Complete initial setup and manage the background service

- **Two-step onboarding:** When no targets are configured yet, Workbench shows a two-step guide—bind your discovered monitors and test input ports (`VCP 0x60` or `lg_input_alt`) in **Displays & Ports**, then map each computer's ports using built-in quick presets in **Targets & Groups** and click Save & Apply.
- **Three places to start or stop the background service:**
  1. **Bottom-left sidebar status pill:** Click to stop the service when online or start it when offline.
  2. **Settings "Background Service Status" master toggle:** Independent from login autostart toggles, allowing you to start or stop the daemon at any time.
  3. **System tray menu:** Offers "Stop Background Service" when online, and "Start Background Service" plus "Reconnect to service" when offline.
- **Residency and quitting:** Stopping the background service pauses display switching, global hotkeys, and automation rules/schedules without altering login autostart settings. Closing the main window only hides the desktop app to the tray; explicitly quitting from the tray closes only the desktop client and **keeps the background service running**.
- **Login startup and upgrades:** On macOS, Windows, and Linux, login startup runs **after the current user signs in** (macOS LaunchAgent, Windows login entries, Linux XDG Autostart). Configure the background service and desktop entries separately; they are not pre-login system services. **Update the background process and desktop together:** stop the older background service from the desktop or tray and quit the older client before launching the new version.

The source and core CLI is named `displaykvm` (entry point `cmd/displaykvm`); the CLI in desktop candidates is named `displaykvm-cli`. See the [user guide](docs/usage/README.md) and [packaging guide](packaging/README.md) (both Chinese) for the full CLI reference and archive layouts.

### 3. Advanced & troubleshooting: manual settings and CLI startup

<details>
<summary>Prepare a settings file manually or launch the daemon from a terminal</summary>

Settings can also be opened while the background process is offline. Use native file dialogs to create, open, or Save As a complete settings file (`configuration` version 3, backward-compatibly supporting optional `desktop.theme`, `desktop.hotkeys`, and `schedules[].action`; see sanitized field examples in the [configuration contract](docs/contracts.md#文章参数与绑定字段示例) (Chinese)).

To use a custom configuration file path or troubleshoot from a terminal, start `displaykvmd` explicitly with the **absolute path** to your complete settings file under the same user and configuration environment (Workbench's offline card also provides a collapsible "Manual terminal command (Advanced)" section):

```sh
# macOS Apple Silicon
DisplayKvm.app/Contents/MacOS/displaykvmd -settings '/absolute/settings.json'

# Linux
./displaykvmd -settings '/absolute/settings.json'
```

```powershell
# Windows (PowerShell)
.\displaykvmd.exe -settings 'C:\Users\USERNAME\Documents\DisplayKvm\settings.json'
```

</details>

## Five-second input preview

Save a target before testing it from a visible local screen via **Targets & Groups** or `displaykvm preview start`. The background process handles displays one at a time: it reads the actual current input, submits the target switch, then attempts to restore the original input after the five-second hold. **Timing starts when the switch call returns; target verification readback counts toward those five seconds. The period is per display, not for the entire group.**

- If the original input cannot be read reliably or reading is unavailable, that display is not switched. A display already using the target input is skipped.
- If restoration first reads the original input, no additional write is needed. A third input value, different from both the original and target, is treated as a conflict and left unchanged.
- A failed, unknown, or conflicting restoration stops previews for subsequent displays. Restoration succeeds only after the original input is read back again.
- Timing and restoration belong to the background process; closing or reloading the page does not cancel them. A finished countdown, request timeout, or disconnected interface does not prove restoration. After disconnection, query the original test session (or run `displaykvm preview status`) instead of starting another preview.

A disconnected DDC/CI control path, a killed background process, or a power failure can prevent restoration. Be ready to select the local input through the monitor's OSD (on-screen menu). macOS `lg_input_alt`, the Windows AMD/LG path, and the experimental NVIDIA LG path all lack reliable readback (returning `unsupported_operation`), do not offer this five-second preview, and never automatically fall back to standard VCP on failure (direct single-display testing is available in Displays & Ports and recorded as `sent`). Read the [preview behavior and limits](docs/usage/input-preview.md) (Chinese) before using it.

## Build and package

<details>
<summary>Source development, builds, and packaging</summary>

Source and build entry points require **Go `>= 1.26.10`** (an exact toolchain can optionally be enforced via `DISPLAYKVM_GO_VERSION`; historical rc12 used Go 1.27.3). The desktop is a separate Go module. Production desktop builds (`-tags production`) require building the static frontend assets into `desktop/uiassets/dist/` first via `desktop/build-frontend.sh` (Node.js / npm); non-production `go -C desktop test ./...` uses embedded dev stubs and needs no Node.js. macOS desktop builds also need Xcode/Clang and CGO; the macOS script uses the local toolchain (`GOTOOLCHAIN=local`).

These `go run` examples are for source development. On macOS, bare `go run` does not bundle `m1ddc`; running outside the app bundle without an advanced tool-path override reports a missing dependency. For everyday macOS use, prefer the complete `.app` and its bundled background process. Advanced source overrides are described in the [user guide](docs/usage/README.md) (Chinese).

Create and validate a complete settings file, filling in real device mappings and calibration results:

```sh
go run ./cmd/displaykvm config new --file '/absolute/settings.json'
go run ./cmd/displaykvm config check --file '/absolute/settings.json'
```

Start the background process with the absolute path to that file:

```sh
go run ./cmd/displaykvmd -settings '/absolute/settings.json'
```

Keep it running, then use the CLI in a second terminal:

```sh
go run ./cmd/displaykvm list
go run ./cmd/displaykvm status --probe
go run ./cmd/displaykvm vcp get --display DISPLAY_ID --code brightness
go run ./cmd/displaykvm rules list
go run ./cmd/displaykvm schedules list
```

For a macOS Apple Silicon source build, build the frontend assets, build the app, and launch it directly (automatically locating and starting its bundled `displaykvmd` and `m1ddc`; you can still start `displaykvmd -settings '/absolute/settings.json'` manually if needed):

```sh
sh desktop/build-frontend.sh
sh desktop/build-macos.sh
desktop/bin/DisplayKvm.app/Contents/MacOS/displaykvm
```

Build and package a core candidate (pass `--linux-tools-run-id` when building Linux targets; omit for non-Linux targets):

```sh
sh build/build-core.sh --target darwin-arm64 --version 0.0.1-dev --run-id local-core
sh packaging/package.sh core --run-id local-core
```

Build and package a macOS desktop candidate:

```sh
sh desktop/build-frontend.sh
sh desktop/build-macos.sh
sh packaging/package.sh desktop --app desktop/bin/DisplayKvm.app --run-id local-desktop
```

Build and package a Linux GTK3 desktop candidate on a native Debian 12 (`amd64` / `arm64`) host (requires `build-essential`, `pkg-config`, `libgtk-3-dev`, `libwebkit2gtk-4.1-dev`, `libglib2.0-dev`, `libsoup-3.0-dev`, `libx11-dev`, and prefetched desktop module cache):

```sh
sh desktop/build-frontend.sh
sh build/build-linux-desktop.sh --target linux-amd64 --version 0.0.1-dev --run-id local-linux-gui
sh packaging/package.sh linux-desktop --app build/out/local-linux-gui/stage/displaykvm --run-id local-linux-desktop
```

Linux tool payloads and native Linux GTK3 desktop binaries cannot be built on macOS or Windows; run them on matching native Linux hosts or the Debian 12 CI container. Build output, caches, raw validation records, and local configuration are not included in Git. A successful build, unit test run, or cross-compilation does not establish target-system, Debian 12 CI build, or hardware operation. Follow the [build guide](build/README.md) and [packaging guide](packaging/README.md) (both Chinese) for prerequisites, outputs, and arguments.

</details>

## Documentation and licenses

- [Documentation index](docs/README.md) (Chinese)
- [User guide](docs/usage/README.md) (Chinese)
- [Five-second input preview](docs/usage/input-preview.md) (Chinese)
- [Troubleshooting](docs/troubleshooting.md) (Chinese)
- [Compatibility](docs/compatibility.md) (Chinese)
- [Build guide](build/README.md) (Chinese)
- [Packaging](packaging/README.md) (Chinese)
- [Contributing](CONTRIBUTING.md) (Chinese)
- [Project license](LICENSE)

Project code uses the [MIT License](LICENSE). Go, Wails, React, m1ddc, and other third-party components retain their own licenses. Keep the third-party notices, licenses, source materials, manifests, and checksums that accompany a distribution. Bundled materials are under `packaging/` and `third_party/`; macOS tool source and licensing materials are under `third_party/m1ddc/`.
