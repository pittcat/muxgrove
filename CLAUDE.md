# CLAUDE.md - 开发指南

## 项目概述

本仓库交付 **MuxGrove Workspace Manager**：单仓库内包含独立 Go CLI / TUI 与 Neovim 插件，用于把 Git Worktree、tmux Session 与 Claude Code / Codex 对话组织为可搜索的工作环境。默认 `session` placement 下，一棵工作树在同一 tmux socket 上至多一个受管 Session；`--placement window`（或 Neovim `setup({ placement = "window" })`）下：session 带 `WT` 标识（按项目 `WT-<项目名>`，session 选项 `@muxgrove_project_id`），window 名用分支标识（`main`、`feat/x`）；跳转已有窗口直接按路径复用不新建（如主分支跳回已有 window），新 worktree/未打开分支在项目的 `WT-` session 下建分支名 window（`@muxgrove_window_*` 标记，`stop` 仅关闭该 window）。

## 项目结构

```
cmd/muxgrove/               Go CLI 入口（main.go 注入 TUI runner）
internal/
  cli/                      JSON v1 输出协议、退出码、Context 与 socket/env 处理
  app/                      业务服务与命令处理器（list/create/open/template/lifecycle/agent/events/editor/doctor/completion）
  git/                      Git porcelain -z 清单、分支与 worktree 创建/移除、状态快照
  tmux/                     显式 -S tmux client、Session 选项校验、多窗口布局与缺口修复
  store/                    modernc.org/sqlite 持久层（schema.sql、注册表、绑定、visit、对话、操作、偏好）
  template/                 TOML 模板解析、整份覆盖、路径校验与分阶段初始化
  agent/                    Claude/Codex 能力、任务投递与防重放、Hook 白名单事件与精确恢复
  tui/                      Bubble Tea 模型与视图（TUI/Popup 共用，直接调用 app 层）
templates/                  内置 minimal / claude / codex / multi-agent / omp TOML 与 embed FS
lua/muxgrove/               Neovim 客户端（client/init/ui/picker/health/files/status）
plugin/muxgrove.lua         仅注册新命令；不加载旧插件、不执行外部命令（`M.setup` 的 `auto_register` 默认 true，在 `VimEnter` 后异步执行 `project add` 做 git 校验并幂等入库，非 git 静默跳过，仅写 DB 不动 tmux）
integrations/               tmux popup 配置与 agent hooks 接入说明
tests/                      Go 集成测试（全部使用临时隔离 tmux socket 与 HOME/XDG）与 support 夹具
spec/muxgrove/              Plenary Busted Lua 单元测试
doc/muxgrove.txt            Vim help 文档
scripts/install.sh          编译/安装 CLI 与补全（--local 就地构建、--from-dir 用预编译包）
Makefile                    build / install / test / test-lua / lint 包装脚本
```

## 不可违反的安全规则（KTD3 / Verification Contract）

- 测试和代码调用 tmux 一律显式 `tmux -S <socket>`，清除子进程 `TMUX`、`TMUX_TMPDIR`，确保 UTF-8 locale（`LC_ALL=en_US.UTF-8` 或调用端 UTF-8 locale），否则 tmux 会把 `-F` 里的 TAB 替换成 `_`。
- 绝不接触用户默认 socket、真实 Neovim 实例、真实 `~/.claude` 或 `~/.codex` 配置。测试只清理本测试创建的 socket / 临时目录。
- 工作树移除禁止 `git worktree remove --force`、禁止递归兜底删除非空目录；主工作树（`IsMain`）、`main`/`master` 分支工作树（按实时分支名判定）、锁定项、脏改动/忽略文件、跨 socket 活动绑定与跨 socket 受管窗口（预检覆盖 `window_sockets:managed` 已知 socket）一律阻止（保护分支仅禁 `remove`，允许 `stop`）。
- 任务正文绝不写入 SQLite、preferences、日志或持久模板；Hook 仅解析白名单字段（不解析 `prompt` / `message` / `last_assistant_message`）。
- 机器模式（`--json`）不读 stdin 确认；`stop`/`remove` 两步使用短期单次确认 token，状态变化后必须重新预检。

## 本机版本更新规则（强制交付步骤）

完成 CLI 工具（Go 代码、CLI 参数/协议、安装脚本及配套 Lua 插件）修改后，在全部代码、文档、测试最终完成并通过之后，**必须**执行 `build` + `install` 并替换本机当前使用的版本：

1. `make build` 与 `make install`（默认前缀 `~/.local`，安装 `~/.local/bin/muxgrove` 和 shell 补全）。
2. 先确认 Neovim 插件实际加载路径（Space-Vim `core/lua/spacevim_plugins.lua`）：若为本地 `dir` 指向仓库，则根目录 `./muxgrove` 已由第 1 步更新；若为 lazy 安装目录（`~/.local/share/nvim/lazy/muxgrove`），则在提交推送远端后将该目录 checkout 更新到最新提交，并执行 `./scripts/install.sh --local`（或 `make build`）重新编译根目录 `./muxgrove`（Lua 客户端默认优先使用插件根目录自带二进制）。
3. 核对 `~/.local/bin/muxgrove --version`、插件目录内 `./muxgrove --version` 均已更新到最新版本。未完成本机实际加载路径的更新视为交付未完成（详见 `AGENTS.md`）。

## 常用命令

```bash
go vet ./...
go test -race -count=1 ./...
go build -o /tmp/muxgrove ./cmd/muxgrove
make build          # 用脚本在仓库根目录生成 ./muxgrove（make clean 清理）
make install PREFIX=/tmp/mg-prefix

# Lua 单元测试（需要 plenary.nvim 路径通过 PLENARY_PATH 或默认 lazy 路径提供）
nvim --headless -u spec/minimal_init.lua --noplugin -i NONE \
  -c "runtime! plugin/plenary.vim" \
  -c "PlenaryBustedDirectory spec/muxgrove { minimal_init = 'spec/minimal_init.lua' }" \
  -c "qa!"

luacheck lua/muxgrove plugin/muxgrove.lua --globals vim
```

## Lua 代码风格

- 4 空格缩进；模块使用 `local M = {}` + `return M`。
- 外部进程只用 `vim.system(argv_array, opts, cb)` 或 `vim.system(...):wait()`，禁止拼 shell 字符串。
- 选择器按 `workspace_id` 或表身份操作，禁止反解析显示行；确认取消零副作用。
