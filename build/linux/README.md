# Linux desktop GUI artifacts

GitHub Actions builds one AppImage per Ubuntu/WebKit ABI. Download the file that matches the **host glibc**, not the machine you happened to compile on.

| Host | Artifact | WebKit ABI |
| --- | --- | --- |
| Ubuntu 24.04 | `*-u2404.AppImage` | GTK4 + WebKitGTK 6.0 (`libwebkitgtk-6.0.so.4`) |
| Ubuntu 26.04 | `*-u2604.AppImage` | GTK4 + WebKitGTK 6.0 (`libwebkitgtk-6.0.so.4`) |

wails3 renders with GTK4 + WebKitGTK 6.0 by default; only a legacy `gtk3` build tag selects GTK3 + WebKit2GTK 4.1. The AppImage must bundle helper processes from the **same** ABI: `webkitgtk-6.0/` for the 6.0 library, never `webkit2gtk-4.1/`.

Brand prefixes stay `MaClaw-`, `TigerClaw-`, `MetaStaff-`. Architecture is `x86_64` or `aarch64`.

## Run on a remote Linux host

CI AppImages **bundle** WebKitGTK, JavaScriptCore, GTK, the matching helper processes (`WebKitWebProcess`, `WebKitNetworkProcess`, optional `WebKitGPUProcess`) and the injected bundle under `usr/lib/webkitgtk-6.0/`. You do **not** need `libwebkitgtk-6.0` installed on the target, and it works on non-Ubuntu hosts (Arch/Fedora) with a new enough glibc.

The helper directory compiled into `libwebkitgtk-6.0.so.4` is rewritten at package time to `././webkitgtk-6.0/`, and `AppRun` starts the app from `usr/lib`, because WebKitGTK release builds ignore `WEBKIT_EXEC_PATH` and otherwise look only at the builder's absolute path (`/usr/lib/x86_64-linux-gnu/webkitgtk-6.0`, which does not exist on Arch/Fedora → "Unable to spawn a new child process"). `AppRun` also exports `WEBKIT_INJECTED_BUNDLE_PATH` for the bundled injected bundle.

```bash
chmod +x MaClaw-x86_64-u2404.AppImage
# Desktop session:
./MaClaw-x86_64-u2404.AppImage
# Headless / SSH (needs a virtual display):
sudo apt-get install -y xvfb
xvfb-run -a ./MaClaw-x86_64-u2404.AppImage
# Load-only smoke (no window):
./MaClaw-x86_64-u2404.AppImage --version
```

FUSE is optional. If the kernel blocks FUSE, extract and run:

```bash
./MaClaw-x86_64-u2404.AppImage --appimage-extract
./squashfs-root/AppRun
```

The standalone `*_linux_u2404` / `*_linux_u2604` binary in the same workflow artifact is dynamically linked. On a host without the matching WebKit package it will not start; use the AppImage, or `sudo apt install libwebkitgtk-6.0-4`.

## What was wrong before

`AppRun` only *checked* for the runner's `libwebkit2gtk-*.so` via `ldconfig` and `exit 1` if missing. The AppImage did not ship WebKit, so a typical Ubuntu 24.04 VPS could download the GHA artifact and still not run it. Packaging now copies those libraries and the ABI-matching helper processes into the AppImage, relocates the compiled-in helper path, and the workflow smokes `--version` plus an xvfb start.

A later gap: the packaging script still looked for `webkit2gtk-4.x` helpers while wails3 had moved to GTK4/WebKitGTK 6.0. The AppImage shipped `libwebkitgtk-6.0.so.4` plus `webkit2gtk-4.1/` helpers, so it only started on Ubuntu (where the system provides `/usr/lib/x86_64-linux-gnu/webkitgtk-6.0/`) and crashed on Arch/Fedora. The script now detects the WebKit flavor from the linked binary and `smoke_gui.sh` fails if the bundled library and helpers are not the same ABI or the helper path is not relocated.

## Rebuild locally (same as CI)

```bash
# Ubuntu 24.04 / 26.04 (GTK4 + WebKitGTK 6.0)
sudo apt-get install -y libgtk-4-dev libwebkitgtk-6.0-dev patchelf xvfb python3
CGO_ENABLED=1 go build -tags desktop,production \
  -ldflags "-s -w -X main.version=dev" -o build/bin/MaClaw_amd64_linux ./cmd/maclaw-gui/
build/linux/package_appimage.sh \
  --binary build/bin/MaClaw_amd64_linux \
  --app-name MaClaw
MACLAW_GUI_SMOKE_REQUIRE_XVFB=1 build/linux/smoke_gui.sh \
  --appimage dist/MaClaw-x86_64-u2404.AppImage \
  --binary build/bin/MaClaw_amd64_linux
```

## 这些脚本必须入库（2026-12-11 事故）

`build/linux/` 下的打包脚本是**发版源码**，不是构建产物：

| 文件 | 作用 |
| --- | --- |
| `package_appimage.sh` | 收集 WebKit/GTK 依赖、生成 AppRun、调用 appimagetool |
| `AppRun.sh` | AppImage 入口：设置 `LD_LIBRARY_PATH` / `WEBKIT_EXEC_PATH` / `WEBKIT_INJECTED_BUNDLE_PATH`，切到 `usr/lib` 后 exec 目标程序（供重定位后的相对辅助进程路径解析） |
| `smoke_gui.sh` | 产物冒烟：`--version` 与 xvfb 起窗 |

`.gitignore` 曾用 `/build/linux/` 整目录忽略，于是"恢复 CI 脚本"那次提交里
`git add` 跳过了被忽略的 `AppRun.sh`：CI 检出后没有 AppImage 入口文件，
全部 build-linux / build-linux-arm64 job 死在 "Create AppImage"（checkout 里没有
`package_appimage.sh` 时是 exit 127，补回后是 `missing AppRun.sh` 的 exit 1），
release job 随之静默 skipped，看不出真正原因。

现在 `.gitignore` 改为 `/build/linux/*` 加四个脚本的反向规则，产物照旧忽略；
`main.yml` 的 `verify-release-assets` job 会在几秒内检查这些文件是否在库且可执行。
**新增或删除这里的脚本时，必须同步更新 `.gitignore` 里那张反向规则清单。**
