# MuxGrove 工作区管理器

[English](README.md)

MuxGrove 把本机 Git Worktree、对应的 tmux Session、编辑器窗口和 Agent 对话放进同一份可搜索列表。
一棵工作树在同一 tmux socket 上至多对应一个受管 Session。你可以从任意项目找到任务、进入编辑器或
Agent 对话、后台启动 Claude Code / Codex、筛选等待输入的 Agent 并直接聚焦，处理完再返回原位。

仓库包含共用同一 Go 业务层的三个入口：

- **CLI** `muxgrove`：稳定的 JSON v1 机器输出。
- **TUI / tmux Popup**：Bubble Tea 管理器（`muxgrove pick` / tmux `display-popup`）。
- **Neovim 插件**：`plugin/muxgrove.lua` 与 `lua/muxgrove/`，`vim.system` 参数数组异步调用、
  默认内置 `vim.ui.select`（可选 Snacks / fzf-lua）、跨工作树 RPC 定位文件、只读 Diff、纯缓存状态栏。

MuxGrove **不依赖 workmux**。旧 `worktree-tmux` 插件文件、Rockspec 与 `:Worktree*` 命令已按计划移除
（见文末“破坏性变更与回滚”）。

## 核心保证

- **显式 tmux socket**：优先级为显式 `--socket` → 调用端 `TMUX` 中的 socket → 用户私有 socket
  （状态目录下 `muxgrove.sock`）。所有 tmux 调用都带 `-S <socket>` 并清除子进程 `TMUX`、`TMUX_TMPDIR`。
  目标定位只用 `$session_id`、`@window_id`、`%pane_id` 以及 Session/Pane 用户选项
  （`@muxgrove_workspace`、`@muxgrove_generation`、`@muxgrove_path`），不靠名称或索引。
- **稳定身份**：项目身份取 Git `--git-common-dir` 规范路径，SQLite 分配持久 ID；工作树管理目录与
  路径交叉校验移动后的记录。分支改名、窗口改名不会打断绑定。
- **客户端隔离与返回**：前台 `open` 只切换发起方 tmux 客户端（`switch-client -c`）；`--background`
  不切换任何客户端。`last` 恢复原 Pane，原 Pane 不在时依次退到窗口、Session；只在切换成功后写历史。
- **崩溃安全与对话连续性**：任务正文绝不写入 SQLite、日志或持久模板。投递按工作树/socket/角色和运行
  代次记录；中断后结果不确定的任务标为 `unknown` / 待核实，禁止自动重放。重开区分复用存活进程、按
  精确会话 ID 恢复和新开对话；缺失 ID 时绝不静默回退 `--continue`。

## 依赖与安装

- 构建：Go 1.27+（运行二进制为纯 Go，CGO 无关；用 release 预编译二进制安装时不需要 Go）。
- 运行：git ≥ 2.31、tmux ≥ 3.3；Neovim ≥ 0.10（使用 Neovim 插件时）。
- 可选：`claude`、`codex` 可执行文件。**普通浏览、创建、切换工作流无需登录 Agent。**

### 脚本一键安装 CLI（推荐）

仓库提供 `scripts/install.sh` 和 `Makefile` 封装编译、安装与补全生成：

```bash
# 从源码编译并安装到 ~/.local（含 bin/muxgrove 与 bash/zsh/fish 补全）
./scripts/install.sh
# 等价写法：make install（可指定 PREFIX=/usr/local 等）

# 自定义安装前缀 / 目录 / 版本号
./scripts/install.sh --prefix ~/.local
./scripts/install.sh --bin-dir ~/bin --version v0.1.0
./scripts/install.sh --no-completions   # 只装二进制，不生成补全

# 卸载：删除对应前缀下的 bin/muxgrove 及 share 下补全文件即可，无其他写入
```

默认补全安装位置：`$PREFIX/share/bash-completion/completions/muxgrove`、
`$PREFIX/share/zsh/site-functions/_muxgrove`、`$PREFIX/share/fish/vendor_completions.d/muxgrove.fish`
（若 `$PREFIX` 非系统前缀，请确保对应的补全目录已加入 shell 加载路径）。

也可以直接用 Go 工具链（在仓库克隆目录内，装入 `$GOBIN` 或 `$GOPATH/bin`）：

```bash
go build -o ~/.local/bin/muxgrove ./cmd/muxgrove
go install ./cmd/muxgrove
# 发行包交叉构建（纯 Go 无 CGO）：
CGO_ENABLED=0 go build -ldflags "-X muxgrove/internal/app.Version=v0.1.0" -o muxgrove ./cmd/muxgrove
```

### 使用 GitHub Release 预编译包（免装 Go）

从 <https://github.com/pittcat/muxgrove/releases> 下载对应平台的
`muxgrove_<version>_<os>_<arch>.tar.gz`（macOS `darwin`、Linux `linux`，架构 `arm64` / `amd64`）。
解压后目录结构为顶层 `muxgrove` 二进制、`completions/`，以及 `plugin/`、`lua/`、`doc/`、`templates/` 等插件文件。

两种用法任选其一：

1. **直接当 Neovim 插件目录用**：把解压目录加入 `runtimepath`（或用 lazy.nvim 指向该目录）。插件会自动发现
   同目录下可执行的 `./muxgrove`，无需再编译或配 `PATH`。
2. **把 CLI 装到系统 PATH**：解压后运行脚本离线复制预编译二进制和自带补全（不调用 Go）：

   ```bash
   ./scripts/install.sh --from-dir ./muxgrove_<version>_<os>_<arch> --prefix ~/.local
   ```

### Neovim 插件配置（含 lazy.nvim）

手动管理 `runtimepath`（把仓库根目录或 release 解压目录加入 `runtimepath`）：

```lua
require("muxgrove").setup({
  -- binary 省略时：若插件根目录有编译好的 ./muxgrove 自动用它，否则从 PATH 找 "muxgrove"
  binary = "muxgrove",
  -- picker = "auto",   -- "auto"（Snacks → fzf-lua → 内置）或 "builtin" / "snacks" / "fzf-lua"
  -- placement = "window", -- "window"：session 带 WT 标识（每项目 WT-<项目名>），window 名为分支名；
                          -- 跳转已有窗口（如主分支）按路径直接复用不新建；新 worktree 在同一项目的 WT session 下开窗
                          -- "session"（省略默认）：每个工作树独立 session
  -- socket = nil,      -- socket 省略时按上述规则解析
  -- state_dir = nil,   -- 默认 $XDG_DATA_HOME/muxgrove 或 ~/.local/share/muxgrove
  -- auto_register = true, -- nvim 启动（VimEnter 后）异步做 git 校验并自动 `project add` 入库
                          -- （仅幂等写项目表+worktree 表，不动任何 tmux 窗口/session/焦点；非 git 目录静默跳过，不写库不报错）
})
```

用 **lazy.nvim** 从 GitHub 安装（`build` 自动编译仓库内二进制，插件自动找到它，不要求用户全局配 `PATH`）：

```lua
{
  "pittcat/muxgrove",
  build = "./scripts/install.sh --local", -- 等价于 make build，产出仓库根目录 ./muxgrove
  config = function()
    require("muxgrove").setup({})
  end,
}
```

picker 适配器 `"auto"` 按顺序选择已安装的 Snacks picker → fzf-lua → 内置 `vim.ui.select`，也可显式指定 `picker` 锁定某一个。

`:checkhealth muxgrove` 可检查二进制缺失、协议版本不符以及 tmux/git 依赖并给出修复提示。

手动生成 Shell 补全（脚本已自动完成，一般无需手动执行）：

```bash
muxgrove completion bash > ~/.local/share/bash-completion/completions/muxgrove
muxgrove completion zsh  > ~/.zsh/completions/_muxgrove
muxgrove completion fish > ~/.config/fish/completions/muxgrove.fish
```

## 快速上手

```bash
muxgrove project add ~/src/orgA/api --json
muxgrove project scan ~/src --depth 3 --json
muxgrove list --json
muxgrove list --global --json
muxgrove agent waiting --all-sockets --json

muxgrove new feat/auth --start main --template claude --task "实现登录鉴权" --task-role claude --background --json
muxgrove new --checkout existing-branch --background --json
muxgrove open <workspace-id> --json
muxgrove open <workspace-id> --background --json
muxgrove last --json

# 两步确认停止与移除（保留代码、对话索引与分支）
muxgrove stop <workspace-id> --json
muxgrove stop <workspace-id> --confirm <token> --json
muxgrove remove <workspace-id> --json
muxgrove remove <workspace-id> --confirm <token> --json
muxgrove remove <workspace-id> --close-windows --json   # 确认时联动关闭本 socket 的受管窗口
```

### JSON v1 与退出码

`--json` 模式 stdout 只含一个 JSON 文档：`version`（1）、`command`、`ok`、`result`、`warnings`，失败时
附 `error`（`code`、`message`、`phase`、`details`）、`phase`、`actions`；日志与错误摘要走 stderr。
机器模式绝不读取交互确认输入。

退出码：`0` 成功、`2` 输入无效、`3` 冲突 / 需确认 / 需信任、`4` 依赖缺失、`5` 部分成功、`1` 内部错误。

### 停止与移除保护（KTD8、AE4）

- 主工作树（`IsMain`）、检出 **`main` / `master` 分支的工作树**（按实时分支名判定，预检返回 `branch_protected`，预检后切到保护分支也会拦截；仅禁止 `remove`，允许 `stop`）、锁定工作树、含已跟踪改动/未跟踪文件/忽略文件的工作树一律阻止移除。
- 同一工作树若在**其他 socket** 上仍有活动会话、受管窗口（覆盖 `window_sockets:managed` 登记的曾打开/观察到受管窗口的 socket）或不可核实绑定，移除预检列出对应环境标识并阻止（`--close-windows` 也不能绕过跨 socket 运行窗口）。
- 默认仍在运行环境存在时阻止 `remove`；加 `--close-windows` 时（仅在 `--confirm` 令牌校验通过后），会先关闭本目标 socket 上经窗口标签/generation 校验属于该工作树的 tmux 窗口，再重新预检并移除工作树。预检返回 `can_close_windows` / `closable_window_count` 且预检本身绝不关窗；若还有其他阻塞（脏文件、主树、跨 socket 运行/失联环境），窗口与工作树都不会被改动。Neovim 插件 `remove` / `:MuxGroveRemove` 在仅被本 socket 窗口阻塞时会在确认框说明并自动带上 `--close-windows`。
- 确认凭据短期（60 秒）且单次有效；预检后任何文件变化（包括忽略目录内新写文件）都会使凭据失效并拒绝。
- 受信任的 `pre_remove` Hook 运行后再次检查状态；Git 移除使用普通 `git worktree remove`，绝不带 `--force`。
  Git 拒绝时保留记录与目录。对已失联 socket 可用 `unbind --socket <s>` 手动解绑本地记录，不对远端发指令。
- 角色窗格退出兜底：MuxGrove 创建的 editor 与 agent（`claude`/`codex`）窗格（含布局初始化、`open` 修复、`agent launch`、`agent resume`）统一运行在带 `trap ':' INT QUIT` 防 `C-c` 误杀的 shell 兜底包装内。无论 agent 以退出码 0、非 0（例如 Claude 信任页取消退出码 1）还是 `C-c` 退出，窗格都回到工作树目录下的登录 shell，绝不会变成 `Pane is dead` 死窗格或因子进程 0 退出被 `remain-on-exit=failed` 关窗。处于兜底 shell 时窗格选项 `@muxgrove_shell_fallback=1`（`ProcessAlive` 返回 false），此时再次 `open` 或 `agent launch` 会在原 pane ID 上就地支起 agent。注意 Claude Code 首次在 worktree 启动时信任目标显示主仓根目录（下方 `Opened from` 才是当前 worktree cwd），需手动下移到 `Yes, I trust this repository` 确认（默认高亮是 `No, exit`）。

## TUI 与 tmux Popup

`muxgrove pick`（或 `muxgrove popup`）按键：`enter` 前台打开、`b` 后台打开、`n` 新建表单、`s` 停止、
`d` 移除（影响预览弹窗，`y` 确认 / `esc` 取消）、`w` 等待过滤、`p` 收藏、`r` 刷新、`tab` 当前项目/全局范围、
`/` 搜索（项目别名/分组/分支/路径多词 AND 过滤）、`g` 登记当前仓库、`q`/`esc` 退出。

刷新期间保留按 ID 选中的项；若刷新后目标消失，禁止把旧动作作用于下一行，必须移动光标重新选择。

在 tmux 中配置弹窗（详见 [`integrations/tmux/muxgrove.conf`](integrations/tmux/muxgrove.conf)）：

```tmux
bind-key g display-popup -E -d "#{pane_current_path}" -w 90% -h 85% \
  "muxgrove --socket '#{socket_path}' pick --client '#{client_name}'"
```

## 模板与信任授权

内置模板：`minimal`、`claude`、`codex`、`multi-agent`、`omp`（见 [`templates/`](templates/)）。
优先级：内置 < 用户 TOML（`$XDG_CONFIG_HOME/muxgrove/config.toml`）< 项目 `.muxgrove.toml` < 显式选择；
命名模板整份覆盖。`multi-agent` 为**单 window 三 pane**（左侧 `nvim`、右上 `claude`、右下 `codex`），在 `window` 与 `session` placement 下效果一致；在 `placement = "window"` 下若自定义模板写了多个 `[[windows]]`，仍只应用第一个 window 组，但会返回明确 `warnings`（CLI 信封 `warnings` 与 `result.warnings`，Neovim picker 也会提示）列出被跳过的 window 名，不再静默丢弃。

模板 pane 支持 `provider = "omp"`（与 `claude`、`codex` 并列），也可用 `--provider omp` 或 `--task-role` 指定 `omp` 窗格，`agent launch` 支持 `--omp-bin <path>` 覆盖二进制（启动参数 `omp "<task>"`，恢复参数 `omp --resume=<id>`）；`doctor` 与 `agent capabilities` 会探测 `omp` 二进制。注意 `omp` 走 TS 扩展 hook 而非 Claude/Codex 的 settings hooks，因此 `hook-config` 暂不提供 `omp` 片段，不会自动安装它的 hook 事件与精确会话 ID 采集。

完整字段说明见 [doc/muxgrove.txt](doc/muxgrove.txt)。

项目 `.muxgrove.toml` 默认不可信。预览纯解析无副作用，确认内容后再按摘要授权；文件变更后需重新授权：

```bash
muxgrove template preview --template flow --project <project-id> --json
muxgrove template trust --project <project-id> --json
```

初始化清单（复制、软链接、环境变量、创建后 Hook）独立于布局，重开只恢复/补齐布局，已完成初始化不重跑；
复制绝不覆盖已有文件，拒绝越界目录和软链接逃逸。生命周期 Hook 提供 `pre_stop`、`pre_remove`。

## Agent Hooks 与对话恢复

仅保存白名单事件字段（`session_id`、`hook_event_name`、`turn_id`、`source`、`agent_id` 等），绝不保存
`prompt`、`message`、`last_assistant_message` 等正文。子 Agent 事件与主任务状态隔离，绝不覆盖主任务等待状态
或会话 ID。事件按 socket、工作树、运行代次、角色与 Provider 匹配当前绑定，重复去重、旧时间戳忽略、同刻歧义
标 `unknown`；进程退出显示 `stopped`，无 Hook 或过期数据显示 `unknown`。

接入说明（可审阅、可撤销，绝不自动改写 dotfiles）见
[`integrations/agents/README.md`](integrations/agents/README.md)。Codex 需在 `/hooks` 中审阅并信任 Hook 哈希。

恢复：`muxgrove agent resume-options --workspace <id>` 查看**当前 socket** 的恢复选项；
`muxgrove agent resume --workspace <id> --role <r> --mode exact|new`。存活进程直接复用不重启；精确恢复失败
（如对话已删除）给出 `new` 选项且不传递旧任务。

## Neovim 插件要点

- 命令（区分 Local 当前项目 / Global 跨项目，以及 List / Jump）：**List** 列出全部 git worktree（含未打开，来自项目/worktree 注册表）供管理与打开（Global List `list --global` 在查库前先同步注册当前 socket 上跑着 Neovim 的未登记 git 项目并同步 worktree，纯 shell 窗口不自动入库，首次返回即完整快照）：`:MuxGrove [local|global]`、`:MuxGroveList [local|global]`、`:MuxGroveLocalList`、`:MuxGroveGlobalList`、`:MuxGroveGlobal`；**Jump** 直接读当前 tmux socket **实时窗口列表**（只列跑着 Neovim 的窗口，**不依赖数据库注册表、非 git 目录窗口也能跳**），Local 过滤当前项目（同 git common dir 或 cwd 子树）的窗口，Global 列出全部候选窗口；选中后走 `focus --window <id>` 直接按窗口 ID `switch-client` 聚焦（不打标签、不写绑定、不新建窗口；窗口已消失则报错不重建）：`:MuxGroveJump [local|global]`、`:MuxGroveLocalJump`、`:MuxGroveGlobalJump`（Jump 标题显式标 Local/Global，支持 `<C-x>` 切范围）。CLI 对应只读命令 `muxgrove windows [--scope local|global]` 与 `muxgrove focus --window <id> [--pane <id>]`。另有 `:MuxGroveNew [branch]`（统一新建流程：分支名、起点、模板选择（内置 + 项目/用户自定义 TOML 模板）、可选初始任务输入，随后打开）、`:MuxGroveLast`、`:MuxGroveActions`、`:MuxGroveWaiting`、`:MuxGroveDiff [id]`、`:MuxGroveStop [id]`、`:MuxGroveRemove [id]`。
  子命令省略 `<id>` 时先弹工作区选择器；预检失败、参数错误、取消和成功均有 `vim.notify` 明确反馈。
- 选择器支持内置 `vim.ui.select`、Snacks（关闭文件预览窗、分段高亮格式化）与 fzf-lua（窗口标题、快捷键
  header、对齐列与缩短路径、`[action]` 前缀分组、`no_hide = true`）；fzf-lua 主选择器快捷键：`enter`/`ctrl-o`
  前台打开、`ctrl-b` 后台打开、`ctrl-p` 置顶、`ctrl-s` 停止、`ctrl-d` 删除、`ctrl-f` diff、`ctrl-a` 动作菜单、
  `ctrl-x` 切换项目/全局范围、`ctrl-r` 刷新（切范围与刷新复用原窗口并保留搜索词；`ctrl-p`/`ctrl-b` 的操作反馈直接显示在刷新后的 picker header 中，不触发 hit-enter 或打断搜索）。二级菜单与确认框跟随
  `picker`/`adapter` 设置并支持 `ui_select`/`ui_input` 透传。`Session:close()` 会真正关闭已打开的浮窗；
  `client.list` 默认按 scope 区分请求 tag，不同范围并发查询互不丢弃回调。
- `edit_in_worktree` 只连接受管且绑定匹配的 pane 上登记的本地 Neovim RPC；目标文件缺失或软链接越界时不新建
  文件（环境仍会正常打开）；目标文件较短时行号自动限制到末行；源缓冲区未保存内容完全不变。Diff 使用只读
  `nofile` 缓冲区。
- 状态栏 `require("muxgrove.status").line()` 只读内存缓存，重绘不产生子进程；同一等待事件只通知一次。

## 实测版本与未覆盖项

自动化测试均在临时隔离 tmux socket、独立 `HOME`/`XDG` 和替身 Agent 二进制/脱敏事件样本下执行，覆盖双
socket、双 PTY 客户端、双 Neovim 实例 RPC、AE1–AE4 及并发与崩溃恢复。

开发机实测环境（macOS arm64）：Go `1.27.5`、git `2.50.1`、tmux `3.6a`、Neovim `0.13.0`、Claude Code
`2.1.358`（只读 `--help` 核对 `--resume` 参数）、Codex CLI `0.180.0`（只读 `--help` 核对
`codex resume [SESSION_ID]` 与官方 `hooks.json` 文档字段）。

**未宣称已实机通过验收的部分**：真实账号凭据下交互式模型往返、真实 Agent 进程触发 Hook 的端到端推送和真实
对话恢复未在 CI 自动执行（需用户授权的专用空仓库测试环境，且不自动绕过 Codex `/hooks` 信任）。发布前若需
宣称实机能力，请按 `integrations/agents/README.md` 在授权环境下核对并记录结果。绝不把模拟事件结果写成实机验证。

## 破坏性变更与回滚

- 全新二进制名（`muxgrove`）、Lua 命名空间、子命令、SQLite 结构与“一工作树一 Session”模型，不提供旧接口迁移层。
- 已移除 `plugin/worktree-tmux.lua`、`lua/worktree-tmux/`、`spec/worktree-tmux/`、`doc/worktree-tmux.txt`
  和 `worktree-tmux.nvim-scm-1.rockspec` 及 `:Worktree*` 命令。已有非受管 tmux Session 不被接管也不被关闭。
- **回滚**：停用 MuxGrove 命令，移除用户自行启用的 tmux 绑定和 Claude/Codex Hook 配置，将插件恢复到切入前的版本
  （如提交 `850da22` 或更早标签）。MuxGrove 的 SQLite 数据库和 Git 工作树会保留，不会被自动删除。

R13（显式合并、清理候选、按工作树分配端口）属于 P2 后续工作，不在本次交付范围。
