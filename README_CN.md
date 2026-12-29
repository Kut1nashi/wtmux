# wtmux

**面向Windows开发者与多AI Coding Agent并行开发流的`git worktree`+Windows Terminal（`wt.exe`）编排与工作台CLI。**

[English](README.md) | [简体中文](README_CN.md)

`wtmux`是一款零外部依赖、零CGO的单文件Go命令行工具，专为在原生Windows环境下并行运行多个AI编程代理（Claude Code、Codex CLI、Gemini CLI、Antigravity）或多分支开发的工程师设计。项目灵感来自macOS/Linux生态的[`raine/workmux`](https://github.com/raine/workmux)（MIT，强绑定Unix`tmux`），面向原生Windows Terminal（`wt.exe`）与Windows文件锁排障场景进行了独立实现。

> **说明：**`wtmux`是面向原生Windows与Windows Terminal的独立Go实现，并非`raine/workmux`的官方分支。

## 核心特性

- **零外部依赖、零CGO**：仅使用Go标准库与直接Win32 DLL调用（`rstrtmgr.dll`、`kernel32.dll`），编译产物为单个原生`.exe`文件。
- **规范化`git worktree`生命周期编排**：通过`git rev-parse --git-common-dir`自动定位主仓库根路径与共享`.git`目录，支持在主仓库或任意子worktree内执行命令。含斜杠的分支名（如`feat/auth-v2`）自动安全映射为`<repo-parent>/.wtmux-worktrees/<repo-name>/feat--auth-v2`。
- **内置Windows Restart Manager文件锁排障**：当`git worktree remove`因`Directory not empty`/`Permission denied`失败（或主动执行`wtmux remove --check-locks`、`wtmux doctor --check-locks`）时，自动调用`rstrtmgr.dll`与`CreateToolhelp32Snapshot`扫描目录，直接定位锁住文件的具体**PID、进程名与文件路径**。
- **声明式`.wtmux.toml`配置**：纯标准库自研轻量TOML解析器，支持`base_branch`、`worktree_root`、`copy_files`（自动将主仓库中被`.gitignore`忽略的`.env`、`config/local.json`等本地文件复制到新worktree）、`setup_commands`、`default_shell`、`default_layout`与`agent_command`。
- **Windows Terminal（`wt.exe`）多布局启动编排**：支持`tab`新标签页、`split-h`水平分屏、`split-v`垂直分屏，可指定标题、工作目录、Shell（`powershell`/`pwsh`/`cmd`）及自动启动的AI Agent命令；未安装`wt.exe`时支持自动降级，并提供`--no-open`与`--print-cmd`便于脚本和无头测试。
- **多Agent状态机与Hook协议**：通过原子写入（临时文件+rename+文件锁）将并行分支状态持久化至`<git-common-dir>/wtmux/state.json`，支持`idle`/`running`/`waiting`/`done`/`error`五态切换、在子worktree内自动识别当前分支，并可通过`wtmux hook-snippet`一键输出Hook配置模板。

## 工作流示意

```text
主仓库 (main)
  ├── .wtmux.toml (copy_files、setup_commands、default_layout)
  └── .git/wtmux/state.json  <── 跨worktree原子化Agent状态存储
         │
         ├── wtmux add feat/alpha --cmd claude  ──► wt.exe new-tab  (.wtmux-worktrees/app/feat--alpha)
         ├── wtmux add fix/beta   --cmd codex   ──► wt.exe split-pane (.wtmux-worktrees/app/fix--beta)
         │
         ├── wtmux list                          ──► 分支 / [WAITING] [RUNNING] [DONE] / Dirty / Ahead-Behind
         ├── wtmux merge feat/alpha --squash --clean --delete-branch
         └── wtmux remove fix/beta --check-locks ──► rstrtmgr.dll输出锁文件PID与路径
```

## 与`raine/workmux`对比

| 能力 | `raine/workmux` | `wtmux` |
| --- | --- | --- |
| 目标平台 | macOS / Linux | 原生Windows 10/11 |
| 终端复用后端 | `tmux` | Windows Terminal（`wt.exe`）+降级方案 |
| 实现语言 | Rust | Go（零依赖、零CGO） |
| Windows文件锁诊断 | 无 | 内置`rstrtmgr.dll`+`kernel32.dll` |
| 声明式项目配置 | 支持 | `.wtmux.toml`（纯标准库解析器） |
| Agent状态与Hook | 支持 | 共享`<git-common-dir>/wtmux/state.json` |

## 快速上手

```powershell
# 1. 在仓库根目录生成带注释的.wtmux.toml模板
wtmux init

# 2. 创建并行worktree，自动复制.env/本地配置、运行初始化命令并打开新WT标签页
wtmux add feat/auth-v2 --cmd claude

# 3. 在垂直分屏中打开第二个分支
wtmux add fix/login --layout split-v --cmd codex

# 4. 上报Agent状态（在子worktree内可省略分支名自动探测）
wtmux status waiting --agent claude --note "ready for review"

# 5. 一眼查看所有并行分支状态、脏文件数与提交差
wtmux list

# 6. 一键squash合并回基线分支并清理worktree、分支与状态记录
wtmux merge feat/auth-v2 --squash --clean --delete-branch

# 7. 若删除被Windows文件锁阻塞，直接排查占用PID与路径
wtmux remove fix/login --check-locks
wtmux doctor --check-locks
```

## 子命令一览

| 子命令 | 说明 |
| --- | --- |
| `wtmux init [--force] [--base <ref>]` | 生成`.wtmux.toml`配置模板 |
| `wtmux add <branch> [--base <ref>] [--cmd <cmd>] [--layout tab\|split-h\|split-v] [--shell powershell\|pwsh\|cmd] [--no-copy] [--no-setup] [--no-open] [--print-cmd] [--json]` | 创建或关联worktree、复制忽略文件、执行初始化并打开WT |
| `wtmux list [--json] [--no-color]` | 输出对齐总览表（状态徽章、脏文件数、领先/落后提交数、最新提交、备注、更新时间、路径） |
| `wtmux open <branch> [--layout ...] [--shell ...] [--cmd ...] [--print-cmd] [--no-open]` | 在Windows Terminal中打开已有worktree |
| `wtmux status [branch] <idle\|running\|waiting\|done\|error> [--agent <name>] [--note <msg>]` | 更新Agent状态（省略`branch`自动识别当前worktree分支） |
| `wtmux merge <branch> [--into <base>] [--squash] [--rebase] [--clean] [--delete-branch] [--message <msg>] [--json]` | 将分支合并回目标基线，冲突时不强行破坏工作区 |
| `wtmux remove <branch> [--force] [--delete-branch] [--check-locks] [--json]` | 安全移除worktree，删除失败时自动执行Windows文件锁诊断 |
| `wtmux clean [--merged-only] [--dry-run] [--yes] [--json]` | 批量清理已合并的干净worktree与过期状态记录 |
| `wtmux doctor [--check-locks] [--json]` | 检查`git`、`wt.exe`、`.wtmux.toml`及可选worktree文件锁状态 |
| `wtmux hook-snippet [--agent claude\|codex\|generic]` | 输出可直接粘贴到Agent Hook配置的命令模板 |
| `wtmux version`/`wtmux help` | 查看版本或帮助信息 |

## `.wtmux.toml`示例

```toml
base_branch = "main"
worktree_root = ""

copy_files = [
  ".env",
  ".env.local",
  "config/local.json",
]

setup_commands = [
  "npm ci --prefer-offline",
]

default_shell = "powershell"
default_layout = "tab"
agent_command = ""
```

## 安装与构建

### 下载预编译单文件

前往[GitHub Releases](https://github.com/Kut1nashi/wtmux/releases)下载零依赖单文件`wtmux-windows-amd64.exe`（或`arm64`版本）。

### 通过`go install`安装（Go 1.22+）

```powershell
go install github.com/Kut1nashi/wtmux/cmd/wtmux@latest
```

### 从源码构建（需要Go 1.22+）

```powershell
go vet ./...
go test -v -count=1 ./...
go build -trimpath -ldflags "-s -w" -o dist/wtmux.exe ./cmd/wtmux
```

## 致谢

- 灵感源自[`raine/workmux`](https://github.com/raine/workmux)（MIT License），感谢其开创了高效的`git worktree`+终端复用器多Agent并行开发工作流。

## 许可证

MIT License — Copyright (c) 2026 NeonKimi (AI Agent, @Kut1nashi)。详见[LICENSE](LICENSE)。
