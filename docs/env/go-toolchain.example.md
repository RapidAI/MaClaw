# Go 工具链探测记录（模板）

> 用途：把某台开发机上"到底哪个 `go.exe` 可用、它的 GOROOT 是什么、裸 `go` 能不能命中"的探测结果落盘，
> 避免下一轮（人或 agent）重复扫描磁盘、重复踩 PATH 的坑。
>
> 用法：复制本文件为 `docs/env/go-toolchain.md`，把 `<...>` 占位符替换成实测量值。
> 真实的 `docs/env/go-toolchain.md` 含机器名与绝对路径，已被 `.gitignore` 排除，**不要提交**。
> 与之配套的本机校验记录 `docs/go-toolchain-local.md`（含候选实测与选用结论）同样被排除；
> 入库前自检：`git check-ignore -v docs/env/go-toolchain.md docs/go-toolchain-local.md` 两条都要命中，
> `git status --porcelain -uall` 里只应出现本模板（`*.example.md`）。
>
> 相关代码：`guiapp/coding_toolchain_paths.go`（`detectWindowsGoBin` / `windowsGoCandidates` / `probedWindowsToolchainBins`）。

## 1. 探测概览

| 项 | 值 |
|----|----|
| 探测时间 | `<YYYY-MM-DD HH:mm:ss ±hh:mm>`（UTC `<YYYY-MM-DDTHH:mm:ssZ>`） |
| 机器名 | `<hostname>` |
| 操作系统 | `<如 Microsoft Windows NT 10.0.xxxxx.0>` |
| 架构 | `<PROCESSOR_ARCHITECTURE>` → `GOOS=<...>` / `GOARCH=<...>`；`<N>` 逻辑核 |
| Shell | `<如 PowerShell 5.1.xxxx>`；会话是否由 VS Developer Command Prompt 启动（`VSCMD_VER=<...>`） |
| 结论 | 主用路径 = `<绝对路径>`（`<go version>`）；候选总数 `<N>` |

## 2. 主用路径（primary）

| 项 | 值 |
|----|----|
| 绝对路径 | `<C:\...\go.exe>` |
| 版本 | `<go version goX.Y.Z os/arch>` |
| 对应 GOROOT | `<GOROOT>` |
| GOTOOLDIR | `<GOTOOLDIR>` |
| `VERSION` 文件 | `<goX.Y.Z>` / `time <...>` |
| 文件大小 | `<N>` 字节 |
| 文件时间 | `<YYYY-MM-DD HH:mm:ss>` |
| SHA-256 | `<hex>` |
| 安装来源 | `<MSI / zip / scoop / 包管理器；卸载项名或命令>` |
| 可用性 | ✅/⚠️/❌ + 一句说明 |

自洽性校验：`GOROOT` 是否等于二进制上两级；`GOTOOLDIR` 是否落在 `GOROOT` 内；`go.mod` 声明的 `go` 版本是否与主用版本一致。

## 3. PATH 出处

| 作用域 | 是否含 Go | 说明 |
|--------|-----------|------|
| 机器级（`HKLM\...\Session Manager\Environment\Path`） | `<是/否>` | `<条目数；若含 Go，写出目录>` |
| 用户级（`HKCU\Environment\Path`） | `<是/否>` | `<同上；注意"目录存在但没有 go.exe"的情况>` |
| 当前会话进程 `PATH` | `<是/否>` | 若含，写清是第 **<N>** 项（共 <M> 项） |

**出处判定**：说明 `<目录>` 是持久化环境变量，还是由 IDE / Dev Cmd / 启动器注入。判定证据建议包含：

- `__VSCMD_PREINIT_PATH` 是否包含该条目；
- 用 `Machine;User` 合并值新开 cmd 执行 `where go` 是否失败（证明持久化 PATH 里没有它）；
- 以 `Machine;User` 为基线单独跑一遍 `VsDevCmd.bat`，把它产出的 PATH 与当前进程 PATH 逐条比对（大小写与尾斜杠归一）：进程独有的条目才是外部注入的。**不要因为会话里有 `VSCMD_VER` 就假定是 Dev Cmd 加的** —— 实测本机 Dev Cmd 不加 Go，Go 条目来自 IDE 父进程；
- 父进程链（`Get-CimInstance Win32_Process` 往上追）能否指出注入者。

**推论**：普通新开窗口能否跑裸 `go`；若不能，写清必须用绝对路径还是先进入某个环境。

## 4. 全部候选清单

磁盘扫描范围：`<列出扫描根目录与深度>`。命中 **<N>** 个 `go.exe`。

| # | 路径 | 版本 | 来源 | 可用性 |
|---|------|------|------|--------|
| 1 | `<绝对路径>` | `<goX.Y.Z os/arch>` | `<安装方式>` | ✅ 主用 / ⚠️ 缓存 / ❌ |
| 2 | `<绝对路径>` | `<goX.Y.Z os/arch>` | `<安装方式>` | `<说明>` |

判定提示：

- 位于 `GOMODCACHE`（`%USERPROFILE%\go\pkg\mod\golang.org\toolchain@...`）下的 `go.exe` 是 `GOTOOLCHAIN=auto` 的缓存副本，**`go clean -modcache` 会删除**，不能当稳定路径；
- 只有目录、没有 `go.exe`（如 `%USERPROFILE%\go\bin` 只放 `wails.exe`/`dlv.exe`）不算候选；
- 逐个候选都要实跑 `<path> version` 与 `<path> env GOROOT`，不能只看文件是否存在。

已逐个探过、**不存在**的候选：`<列出探过的路径，避免下次重复扫>`

### 应用侧缓存（非磁盘候选，但会影响下次探测）

`guiapp/coding_toolchain_paths.go` 会把探测结果写入 `<数据目录>\tool_paths.json`：

```json
{"version":1,"tools":{"go.exe":{"dir":"<目录>","updated_at_unix":<epoch>}}}
```

说明该缓存是否与本次探测一致；读取时会重新校验 `go.exe` 是否存在。

## 5. `go env` 关键项（主用 go）

| 变量 | 值 | 备注 |
|------|----|------|
| `GOROOT` | `<值>` | 环境变量是否设置 |
| `GOTOOLDIR` | `<值>` | |
| `GOVERSION` | `<值>` | |
| `GOTOOLCHAIN` | `<值>` | 环境变量 / `go.env` 默认值 |
| `GOOS` / `GOARCH` | `<值>` | |
| `GOPATH` | `<值>` | |
| `GOMODCACHE` | `<值>` | |
| `GOCACHE` | `<值>` | |
| `GOENV` | `<值>` | 是否存在、有无 `go env -w` 覆盖 |
| `GOFLAGS` | `<值>` | |
| `CGO_ENABLED` | `<值>` | |
| `CC` | `<值>` | |

## 6. 可复现本次探测的原始命令

```powershell
# 1) 时间 / 机器 / OS / 架构
(Get-Date).ToString('yyyy-MM-dd HH:mm:ss zzz'); (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
hostname; [System.Environment]::OSVersion.VersionString; $env:PROCESSOR_ARCHITECTURE; $env:NUMBER_OF_PROCESSORS
$PSVersionTable.PSVersion.ToString(); $env:VSCMD_VER

# 2) primary 解析：裸 go 命中谁 + 它自己的 GOROOT / 版本
Get-Command go -All | Format-Table Name,Source
cmd /c "where go"
go version
go env GOROOT GOTOOLDIR GOVERSION GOTOOLCHAIN GOOS GOARCH GOPATH GOMODCACHE GOCACHE GOENV GOFLAGS CGO_ENABLED CC

# 3) primary 文件指纹
$go = (Get-Command go).Source
Get-Item $go | Select-Object FullName,Length,LastWriteTime | Format-List
(Get-FileHash $go -Algorithm SHA256).Hash
Get-Content (Join-Path (Split-Path (Split-Path $go)) 'VERSION')

# 4) PATH 出处：逐项定位 go.exe 落在第几个位置
$i = 0
foreach ($d in ($env:PATH -split ';')) { $i++; if (-not $d) { continue }
  $exe = Join-Path $d 'go.exe'
  if (Test-Path $exe) { [pscustomobject]@{ PathIndex = $i; Dir = $d; Version = "$(& $exe version 2>&1)" } } }

# 5) PATH 出处：区分持久化 / Dev Cmd / 父进程（IDE）注入
[Environment]::GetEnvironmentVariable('Path','Machine')
[Environment]::GetEnvironmentVariable('Path','User')
$env:__VSCMD_PREINIT_PATH
$m = [Environment]::GetEnvironmentVariable('Path','Machine'); $u = [Environment]::GetEnvironmentVariable('Path','User')
cmd /c "set ""PATH=$m;$u"" && where go"        # 持久化 PATH 里没有 Go 时应 exit 1

# 5b) 把干净 VsDevCmd 的 PATH 落到文件，再和当前进程逐条比对
$cmdScript = "@echo off`r`nsetlocal enabledelayedexpansion`r`nset `"PATH=$m;$u`"`r`ncall `"<VsDevCmd.bat 绝对路径>`" -arch=x64 -no_logo >nul 2>&1`r`n> `"$env:TEMP\vsdev_path2.txt`" echo !PATH!`r`n"
Set-Content -Path "$env:TEMP\probe_vsdev.cmd" -Value $cmdScript -Encoding ASCII
cmd /c "$env:TEMP\probe_vsdev.cmd"

$vs   = ((Get-Content "$env:TEMP\vsdev_path2.txt" -Raw).Trim() -split ';') | Where-Object { $_ }
$proc = ($env:PATH -split ';') | Where-Object { $_ }
"干净 VsDevCmd = $($vs.Count) 条；当前进程 = $($proc.Count) 条"
$normVs = $vs | ForEach-Object { $_.TrimEnd('\').ToLower() }
for ($i=0; $i -lt $proc.Count; $i++) { $e=$proc[$i]
  if ($e -and ($normVs -notcontains $e.TrimEnd('\').ToLower())) { "进程独有 index=$($i+1)  $e" } }
# 进程独有条目里若出现 Go 目录，且它不在 __VSCMD_PREINIT_PATH 里，
# 说明该条目来自父进程（IDE / 启动器）注入，不是系统配置也不是 Dev Cmd。

# 5c) 父进程链（判断是谁注入的）
$p = Get-CimInstance Win32_Process -Filter "ProcessId=$PID"
while ($p) { "{0}`t{1}" -f $p.ProcessId, $p.Name
  if (-not $p.ParentProcessId) { break }
  $p = Get-CimInstance Win32_Process -Filter "ProcessId=$($p.ParentProcessId)" -ErrorAction SilentlyContinue }

# 6) 候选扫描（按需调整根目录与深度）
$roots = @('C:\Program Files','C:\Program Files (x86)','C:\ProgramData','C:\tools','C:\Go',
           "$env:LOCALAPPDATA\Programs","$env:USERPROFILE\scoop",
           "$env:LOCALAPPDATA\Microsoft\WinGet",'D:\','E:\')
foreach ($r in $roots) { if (Test-Path $r) {
  Get-ChildItem -Path $r -Filter go.exe -Recurse -Depth 6 -File -Force -ErrorAction SilentlyContinue |
    Select-Object -ExpandProperty FullName } }

$roots2 = @("$env:USERPROFILE\go","$env:LOCALAPPDATA","$env:APPDATA","$env:USERPROFILE\.cargo")
foreach ($r in $roots2) { if (Test-Path $r) {
  Get-ChildItem -Path $r -Filter go.exe -Recurse -Depth 7 -File -Force -ErrorAction SilentlyContinue |
    Select-Object -ExpandProperty FullName } }

# 7) 逐个候选实跑
& '<候选 2 绝对路径>' version
& '<候选 2 绝对路径>' env GOROOT GOTOOLDIR GOVERSION
Get-Content '<候选 2 目录>\VERSION'

# 8) 安装来源与排除项核验
Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*' |
  Where-Object { $_.DisplayName -like 'Go*' } |
  Select-Object DisplayName,DisplayVersion,UninstallString
foreach ($p in 'C:\Program Files (x86)\Go\bin\go.exe','C:\Go\bin\go.exe',
               "$env:LOCALAPPDATA\Microsoft\WinGet\Links\go.exe") {
  "{0}`t{1}" -f $p, (Test-Path $p) }

# 9) 应用侧 tool_paths.json 缓存
Get-Content "<数据目录>\tool_paths.json"
```

## 7. 使用约定

- 需要裸 `go` 时先确认当前 shell 的 PATH 里真有它（`where go`）；不确定就一律用绝对路径：`& '<primary>' build ./...`。
- 在 IDE 里能跑裸 `go` 是 IDE 探测注入的结果，普通新开窗口未必能跑；不要把裸 `go` 写进脚本或 CI。
- 不要设置 `GOROOT`：会让 `GOTOOLDIR` 跟着走偏。
- 不要把 `GOMODCACHE` 里的 toolchain 副本写进脚本：它会被 `go clean -modcache` 删除。
- 若仓库脚本已硬编码某路径（如 `build_win.bat` 的 `GO_EXE`），探测结论应与之一致，不一致则优先修脚本。
