# Linux desktop GUI artifacts

GitHub Actions builds one AppImage per Ubuntu/WebKit ABI. Download the file that matches the **host glibc**, not the machine you happened to compile on.

| Host | Artifact | WebKit ABI |
| --- | --- | --- |
| Ubuntu 24.04 | `*-u2404.AppImage` | webkit2gtk 4.1 |
| Ubuntu 26.04 | `*-u2604.AppImage` | webkit2gtk 4.1 |

Brand prefixes stay `MaClaw-`, `TigerClaw-`, `MetaStaff-`. Architecture is `x86_64` or `aarch64`.

## Run on a remote Linux host

CI AppImages **bundle** WebKitGTK, JavaScriptCore, GTK, and `WebKitWebProcess`. You do **not** need `libwebkit2gtk` installed on the target.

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

The standalone `*_linux_u2404` / `*_linux_u2604` binary in the same workflow artifact is dynamically linked. On a host without the matching WebKit package it will not start; use the AppImage, or `sudo apt install libwebkit2gtk-4.1-0`.

## What was wrong before

`AppRun` only *checked* for the runner's `libwebkit2gtk-*.so` via `ldconfig` and `exit 1` if missing. The AppImage did not ship WebKit, so a typical Ubuntu 24.04 VPS could download the GHA artifact and still not run it. Packaging now copies those libraries into the AppImage and the workflow smokes `--version` plus an xvfb start.

## Rebuild locally (same as CI)

```bash
# Ubuntu 24.04 / 26.04
sudo apt-get install -y libgtk-3-dev libwebkit2gtk-4.1-dev patchelf xvfb
CGO_ENABLED=1 go build -tags desktop,production,webkit2_41 \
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
| `AppRun.sh` | AppImage 入口：设置 `LD_LIBRARY_PATH` / `WEBKIT_EXEC_PATH` 后 exec 目标程序 |
| `smoke_gui.sh` | 产物冒烟：`--version` 与 xvfb 起窗 |

`.gitignore` 曾用 `/build/linux/` 整目录忽略，于是"恢复 CI 脚本"那次提交里
`git add` 跳过了被忽略的 `AppRun.sh`：CI 检出后没有 AppImage 入口文件，
全部 build-linux / build-linux-arm64 job 死在 "Create AppImage"（checkout 里没有
`package_appimage.sh` 时是 exit 127，补回后是 `missing AppRun.sh` 的 exit 1），
release job 随之静默 skipped，看不出真正原因。

现在 `.gitignore` 改为 `/build/linux/*` 加四个脚本的反向规则，产物照旧忽略；
`main.yml` 的 `verify-release-assets` job 会在几秒内检查这些文件是否在库且可执行。
**新增或删除这里的脚本时，必须同步更新 `.gitignore` 里那张反向规则清单。**
