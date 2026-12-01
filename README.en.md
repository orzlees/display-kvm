# displayKvm

[简体中文](README.md) | English

**Switch monitor inputs between computers.**

Manage display inputs and DDC/CI controls with a modern desktop console, command-line client, and local background process. Each computer controls its own monitor connections; no network remote-control service is required.

[Download a candidate](#download-a-candidate) · [Quick start](#quick-start) · [Platform status](#platform-status) · [User guide](docs/usage/README.md) (Chinese) · [MIT license](LICENSE)

> **Prerelease candidate** · Software builds, CI, and archive download checks passed for historical rc12. Core refinements, the rebuilt desktop application, and cross-platform unit tests are now in source; full candidate release archives, signing/notarization, and real-hardware verification on Windows, Linux, and macOS are still pending.

![Connection example: computer A connects to displays 1 and 2 through DP; computer B connects to both through HDMI, making four video connections.](docs/assets/readme/connection-overview.svg)

*Connection diagram, not an application screenshot: two computers connect to the same two displays. DP and HDMI are examples; configure input mappings for your own devices.*

## What you can do

- **Native minimalist hardware console desktop:** Rebuilt SPA built with **React 19 + Tailwind CSS v4 + Wails v3.1.0**, featuring a grouped system tray menu, platform-native app and tray icons, and persisted light/dark/system themes.
- **One-click switching & generic DDC/CI control:** Switch individual displays or groups to saved target computers with per-display status evidence, and adjust brightness (`0x10`), contrast (`0x12`), volume (`0x62`), and mute (`0x8D`) via DDC/CI (macOS `m1ddc`, Linux `ddcutil >= 2`, Windows DXVA2).
- **Visual automation & direct-action schedules:** Keep displays, input schemes, groups, targets, event rules, schedules, theme, and global hotkeys in one complete settings document. Build `usb_present` / `usb_absent` state rules visually, and bind schedules directly to switch actions (`action` field) or emit timer events.
- **Cross-platform global hotkeys & diagnostics center:** Record shortcuts with focus-based capture and live OS registration/conflict status badges powered by Wails native shortcuts; run backend and per-display diagnostics and export sanitized JSON reports in one click.
- **Aligned CLI sharing the single background process:** `displaykvm` exposes full management parity including `switch`, `preview`, `rules`, `schedules`, `vcp`, `status --probe`, `diagnose`, `calibrate`, `config`, and `startup`.

### Seven Desktop Modules

| Module | Capabilities |
| --- | --- |
| **Workbench** | One-click target switch cards grouped by display groups and individual displays with per-display evidence and inline "I see the picture" confirmation; live brightness/contrast/volume sliders and mute toggle; offline daemon reconnect and startup guide card. |
| **Displays & Calibration** | Device discovery and stable identity binding; common input port presets plus custom standard VCP / LG code calibration; 5-second step-by-step trial with one-click stop; two-phase commit confirmation. |
| **Targets & Groups** | Display group membership controls, target-to-display input mapping matrix, 5-second saved-target safety preview with countdown and recovery feedback, and floating unsaved-draft save bar. |
| **Automation Center** | Four unified tabs: visual event rule builder (instant events and `usb_present` / `usb_absent` state rules), schedules (direct switch action or timer-event mode with IANA timezone picker), execution records timeline, and visual event simulator. |
| **Global Hotkeys** | Focus-based shortcut recorder (automatically pauses registered hotkeys during capture), target and scope binding, and live OS registration status badges (`active` / `conflict` / `unsupported` / `disabled`). |
| **Diagnostics** | Backend health and platform stack summary, backend-wide and per-display diagnostic runs, collapsible raw structured details, and one-click sanitized JSON diagnostic export. |
| **Settings** | Persisted theme selector (system / light / dark synced with native window background), instant Chinese/English language switching, cross-platform native file dialogs for settings profiles, independent service & desktop login autostart toggles, and collapsible advanced runtime tool paths (`tool_path` / `busctl_path` / `udevadm_path`). |

Actual control depends on the monitor, DDC/CI, drivers, and connection path. When a display does not support input readback or its DDC path drops after switching away, a switch with a valid send receipt is recorded as `sent` (`displaykvm switch` exits `0`), yet **a submitted command or matching input readback is not visual confirmation that the picture changed.**

## Download a candidate

**[Get v0.0.1-rc.20261109.1 →](https://github.com/orzlees/display-kvm/releases/tag/v0.0.1-rc.20261109.1)**

Choose an archive for your operating system, CPU architecture, and archive type, then check its matching SHA-256 file. The historical rc12 release contains nine archives and nine checksum files; its [build and release workflow](https://github.com/orzlees/display-kvm/actions/runs/42381983666) passed. The updated candidate release pipeline now targets **eleven archives** (6 core + macOS arm64 desktop + Windows amd64/arm64 desktop + Linux amd64/arm64 GTK3 desktop); candidate archives containing the rebuilt desktop console, Linux desktop packages, and latest core capabilities are still pending CI execution and release verification.

These are prerelease candidates, not full installers, and have no trusted distribution signature. The macOS app uses an ad-hoc signature and is not notarized. Packaged applications still require real-system testing for monitors, USB events, global hotkeys, login startup, and sleep/wake behavior.

## Platform status

| Platform | Current implementation & candidate scope |
| --- | --- |
| macOS Apple Silicon | arm64 app candidate with bundled `m1ddc v1.3.1` (input switching and supported standard VCP read/write). Local desktop builds and native `displaykvmd` CGO builds (preserving IOKit USB/wake events) target macOS 13 or later. |
| macOS Intel | The display-control backend is unavailable. |
| Windows amd64 / arm64 | Native DXVA2 standard VCP read/write (including brightness/contrast/volume/mute), LG EDID validation expanded up to `4096B` (supporting multi-extension 4K/HDR/DisplayID LG displays), cross-platform native file dialogs, and cross-compiled desktop candidates. Candidate baseline is Windows 10 1803 (build 17134). |
| Linux amd64 / arm64 | Runtime gates relaxed to `ddcutil >= 2` (with generic VCP read/write and optional `drm_connector_id`) and `systemd >= 252` (`busctl`/`udevadm`), plus `$XDG_CONFIG_HOME/autostart/` login startup. Added Debian 12 / glibc 2.36 GTK3/WebKit2GTK 4.1 desktop build & packaging entries (`build/build-linux-desktop.sh`, `DisplayKvm.desktop`, `displaykvm.png`); Debian 12 CI build execution and real Linux desktop runtime verification are still pending. |

**Implementation and unit-test passes are not evidence of real-system or hardware compatibility.** DDC/CI must be enabled on the monitor, and cabling, docks, drivers, and permissions must allow access. Control while another video input is active depends on the actual connection. See [compatibility and evidence boundaries](docs/compatibility.md) (Chinese).

<details>
<summary>Platform details and verification limits</summary>

**macOS:** Apple Silicon uses bundled `m1ddc v1.3.1`, selecting displays by UUID for `input` / `input-alt` (decimal input values) and allowlisted generic VCP attributes (`luminance`, `contrast`, `volume`, `mute`, etc.). Global hotkeys register via Wails native Carbon APIs (without requiring Accessibility permission), and the menu bar uses an adaptive template icon. Real monitors, DDC/CI control while another input is active, and hardware hot-plugging still require real-system testing.

**Windows:** Standard VCP switching and generic VCP read/write use native DXVA2 with no separate display-control tool. The AMD/LG special-protocol path is amd64 only and uses the installed AMD driver, source address `0x50`, and private command `0xF4` (standard VCP `0x60` is not a substitute). The experimental NVIDIA LG path is also Windows amd64 only, requiring an installed NVIDIA driver, `nvapi64.dll` in `System32`, and a unique match for GDI name, full EDID, single GPU, and single-bit output target. Both LG paths now validate full EDIDs up to `4096B` (reading multi-block ADL EDIDs and verifying every 128B block checksum), have no reliable readback, and do not offer the five-second preview. Native file dialogs are now enabled on Windows alongside Mica backdrop support and light/dark tray ICO assets.

Windows also depends on the required local filesystem capabilities. WebView2, installation, permissions, native file dialogs, global hotkeys, login startup, and real monitor control **have not been verified on Windows hardware** (verified in code, unit tests, and cross-compilation only). See the [task plan](docs/任务计划/【20261105-显示器切换工具开发】.md) (Chinese) for recorded status.

**Linux:** Runtime checks accept `ddcutil >= 2` and `systemd >= 252`. Login autostart manages marker-owned `.desktop` entries under `$XDG_CONFIG_HOME/autostart/` with preferences stored in `$XDG_CONFIG_HOME/DisplayKVM/startup.json`, and cross-OS native file dialogs plus X11/Wayland Portal global hotkeys are wired in code. rc12 includes natively built `ddcutil 3.0.2` and `systemd 258` tool payloads for amd64/arm64 with build and license gates passed. The host still needs I2C device permissions, drivers, and a D-Bus/logind/udev environment; the tools do not install services or change permissions automatically. **Real Linux hardware, desktop host execution, and distribution compatibility have not been verified on target Linux systems** (code and headless unit tests only).

</details>

## Quick start

### 1. Prepare a complete settings file

Settings can be opened while the background process is offline. Use native file dialogs to create, open, or Save As a complete settings file (`configuration` version 3, backward-compatibly supporting optional `desktop.theme`, `desktop.hotkeys`, and `schedules[].action`). An empty generated document has no device mappings and cannot switch a monitor; configure real display identities, input mappings, and targets, then validate the configuration.

Replace sample paths, display IDs, UUIDs, USB IDs, and input values with your own values. See the [configuration contract](docs/contracts.md#文章参数与绑定字段示例) (Chinese) and the source commands under [Build and package](#build-and-package). Creating or saving a file selection does not start the background process or enable login startup.

### 2. Start the background process and desktop separately

The desktop application does not start the background process automatically. Start `displaykvmd` with the **absolute path** to your complete settings file, keep it running, then open the desktop application. Both must run under the same user and configuration environment.

<details>
<summary>macOS Apple Silicon desktop candidate</summary>

From the directory containing `DisplayKvm.app`, start its bundled background process:

```sh
DisplayKvm.app/Contents/MacOS/displaykvmd -settings '/absolute/settings.json'
```

Keep that terminal open, then start the desktop application in another terminal:

```sh
DisplayKvm.app/Contents/MacOS/displaykvm
```

Keep the application bundle and its bundled tools together. The CLI is at `DisplayKvm.app/Contents/MacOS/displaykvm-cli`.

</details>

<details>
<summary>Windows desktop candidate</summary>

In PowerShell, from the extracted directory, start the background process with your own settings path:

```powershell
.\displaykvmd.exe -settings 'C:\Users\USERNAME\Documents\DisplayKvm\settings.json'
```

Keep it running, then open the desktop application from another PowerShell window:

```powershell
.\DisplayKvm.exe
```

The CLI in the desktop candidate is `displaykvm-cli.exe`. See the [Windows candidate guide](docs/usage/windows-candidate.md) (Chinese) for its three executable files and prerequisites.

</details>

### 3. Connect, control, and manage daily workflows

Connect the desktop application to the background process to switch inputs and adjust brightness/contrast/volume from the Workbench, and manage displays, targets, automation, global hotkeys, diagnostics, and settings across the console. The source and core CLI is named `displaykvm` (entry point `cmd/displaykvm`); the CLI in desktop candidates is named `displaykvm-cli`. See the [user guide](docs/usage/README.md) and [packaging guide](packaging/README.md) (both Chinese) for the full CLI reference and archive layouts.

On macOS, Windows, and Linux, login startup runs **after the current user signs in** (macOS LaunchAgent, Windows login entries, Linux XDG Autostart). Configure the background process and desktop entries separately; they are not pre-login system services. Closing the main window hides the desktop application to the tray. Explicitly quitting from the tray ends the desktop client and does not stop the background process.

**Update the background process and desktop together.** The interface does not replace or stop an older background process. Exit old programs using their original startup method before starting the new background process and desktop.

## Five-second input preview

Save a target before testing it from a visible local screen via **Targets & Groups** or `displaykvm preview start`. The background process handles displays one at a time: it reads the actual current input, submits the target switch, then attempts to restore the original input after the five-second hold. **Timing starts when the switch call returns; target verification readback counts toward those five seconds. The period is per display, not for the entire group.**

- If the original input cannot be read reliably or reading is unavailable, that display is not switched. A display already using the target input is skipped.
- If restoration first reads the original input, no additional write is needed. A third input value, different from both the original and target, is treated as a conflict and left unchanged.
- A failed, unknown, or conflicting restoration stops previews for subsequent displays. Restoration succeeds only after the original input is read back again.
- Timing and restoration belong to the background process; closing or reloading the page does not cancel them. A finished countdown, request timeout, or disconnected interface does not prove restoration. After disconnection, query the original test session (or run `displaykvm preview status`) instead of starting another preview.

A disconnected DDC/CI control path, a killed background process, or a power failure can prevent restoration. Be ready to select the local input through the monitor's OSD (on-screen menu). The Windows AMD/LG path and experimental NVIDIA LG path have no reliable readback and do not offer this preview. Neither path automatically falls back to standard VCP on failure. Read the [preview behavior and limits](docs/usage/input-preview.md) (Chinese) before using it.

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

For a macOS Apple Silicon source build, build the frontend assets, build the app, and start its bundled background process:

```sh
sh desktop/build-frontend.sh
sh desktop/build-macos.sh
desktop/bin/DisplayKvm.app/Contents/MacOS/displaykvmd -settings '/absolute/settings.json'
```

Then open the desktop application in another terminal:

```sh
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
- [Compatibility](docs/compatibility.md) (Chinese)
- [Build guide](build/README.md) (Chinese)
- [Packaging](packaging/README.md) (Chinese)
- [Contributing](CONTRIBUTING.md) (Chinese)
- [Project license](LICENSE)

Project code uses the [MIT License](LICENSE). Go, Wails, React, m1ddc, and other third-party components retain their own licenses. Keep the third-party notices, licenses, source materials, manifests, and checksums that accompany a distribution. Bundled materials are under `packaging/` and `third_party/`; macOS tool source and licensing materials are under `third_party/m1ddc/`.
