# MuxGrove 隔离环境 MCP 交互与探索性测试报告

- 日期：2026-12-27（Asia/Shanghai）
- 任务来源：`task.md`（用 nvim-pilot MCP 与 tmux-mcp 实测 MuxGrove）
- 被测基线提交：`7859f1ee7f6f79c0b61635372bbd7fba7f15de25`（`chore: clear task.md scratch notes`）
- 基线工作区改动：仅 `task.md` 有用户未提交修改（本轮完整保留、未还原、未纳入提交）。

## 1. 基线环境、隔离与验证手段

### 1.1 依赖与构建版本

| 项目 | 版本 |
| --- | --- |
| Go | `go1.27.5 darwin/arm64` |
| Neovim | `NVIM v0.13.0`（LuaJIT 2.1） |
| tmux | `3.6a` |
| Git | `2.50.1` (Apple Git-155) |
| fzf | `0.70.0 (Homebrew)` |
| 首轮临时 CLI | 由基线源码 `go build -o <base>/bin/muxgrove-e2e ./cmd/muxgrove` 构建，`protocol=1, version="0.1.0"` |

### 1.2 隔离环境（已清理）

- 临时根目录 `/tmp/mg-e2e-7741`（报告完成后已删除），独立 `HOME`、`XDG_CONFIG_HOME`、`XDG_DATA_HOME`、`XDG_STATE_HOME`、`state_dir`；`LC_ALL=en_US.UTF-8`。
- tmux：两个独立 `-S` socket 服务器 `/tmp/tmux-501/mge2e7741.sock`（记作 S1）与 `/tmp/tmux-501/mge2e7741b.sock`（记作 S2），加上临时重启验证用的独立 socket。所有 shell tmux 命令显式 `-S <path>`；MuxGrove 显式 `--socket <path>`；tmux-mcp 每次传 `socketPath=<path>`。测试中发现外层 shell 继承的 `TMUX_PANE` 会影响 hook 身份推导后，在测试驱动中同时清除 `TMUX`、`TMUX_TMPDIR`、`TMUX_PANE`、`NVIM`（按上下文显式设置测试 pane）。
- 仓库夹具：
  - 仓库 A `.../repos/alpha`（主分支 `main`，另有分支 `shared-feat`、`existing-branch`、长分支 `feature/very-long-branch-name-for-truncation-check-0123456789`、嵌套路径 `src/deep/nested/note.txt`（30 行）、`.gitignore` 含 `ignored.log`、`*.ign`、`.env.example`）。
  - 仓库 B `.../repos/beta 空间`（含空格和中文路径，同名分支 `shared-feat`，`note.txt` 为 12 行不同内容），用于同名分支、跨项目歧义与行号截断测试。
- 替身配置（不触碰真实凭据与 Agent）：
  - `bin/nvim` 包装器：去掉 `--noplugin` 下自动插件加载的不确定性（显式在隔离 `init.lua` 中 `runtime! plugin/muxgrove.lua`）、`-i NONE`、禁用 swap/shada、每次启动使用唯一 `--listen` socket（`/tmp/mg-e2e-7741/nvim-socks/nv-*.sock`），并把独立 RPC 地址注册到 tmux pane。
  - `bin/claude`、`bin/codex` 替身：只输出 `STUB-claude READY pid=...` 和收到行长度 `STUB-claude RECV len=N`（不回显任务正文），常驻读取循环保持 pane 存活。
- 插件与二进制核对（nvim-pilot 实测）：
  - `muxgrove` Lua 加载路径为 `/Users/pittcat/Dev/lua/muxgrove/lua/muxgrove/init.lua`（仓库源码）。
  - `client.build_argv({"list"})` 实测为 `{"<base>/bin/muxgrove-e2e", "--json", "--socket", "<S1>", "--state-dir", "<base>/state", "--placement", "session"|"window", "list"}`。
  - 实例 `HOME`/`XDG_*` 均指向临时目录，`TMUX` 指向隔离 socket 服务器。

### 1.3 两个 MCP 实际使用与证据类型

- **tmux-mcp**（均传 `socketPath`，先核对 session/window/pane 后按稳定 ID `%n`/`@n` 操作）：`list-sessions`、`list-windows`、`list-panes`、`snapshot-pane`、`send-keys`、`get-pane-info` 等；同时按要求用显式 `tmux -S <sock>` 辅助读取 pane option 与跨字段交叉核对。
  - 注意：`snapshot-pane` 在 `maxLines` 较小时只保留底部行；内置 `vim.ui.select` 是 `inputlist`（数字 + Enter），搜索类场景在 fzf-lua 下验证；一次 `send-keys` 混发裸 `Escape` + 文本会被终端当作 Meta 组合键解析，因此后续全部用带短间隔的逐键发送器（`send-keys -l` 与独立特殊键分离，间隔 0.04–0.06s）。
- **nvim-pilot**（仅绑定显式给定的隔离 `--listen` 目标）：`resolve_instance`/`inspect_instance` 核对 PID、cwd、`servername` 后，`connect` 带 `expected={pid, servername}`；每实例记录 `connection_id` 与 `generation`（全部使用 generation 1 的当前绑定，旧实例退出后未复用旧 ID，重开使用新连接）；使用 `get_editor_state`（观测 `n`/`t`/`r` 模式与浮窗数）、`get_context`（缓冲区名、`modified`、光标、文本片段）、`list_buffers`、`exec_lua`（非交互状态断言与受控 Lua API 回调收集）。
  - 代表性已验证连接：`4f900eb`（gen 1，PID 55226，主仓库宿主 nvim）、`085fe50`（gen 1，PID 40800，window 修复复测 nvim）、`3bb5953`（gen 1，PID 41520，`win-fix-v1` 内 nvim）、`128a011`（gen 1，PID 41850，`win-fix-v2` 内 nvim）、`6ff48c5`/`f607812`（跨工作树目标 nvim）。
- **真实 PTY 客户端**：用 Python `pty` 在隔离 server 上启动 3 个真实附着客户端（`/dev/ttys037`、`/dev/ttys038`、`/dev/ttys113`），分别附着 `host`、`b-host`、`tui-sess` 会话，用于验证 `switch-client -c` 客户端隔离与 `display-popup`。

## 2. 覆盖统计与组合边界

- 自动化测试新增：Go 回归测试 **4** 个（`tests/` 顶层测试函数由 35 增至 **39**），Lua Busted 用例新增 **5** 个（`it` 总数由 30 增至 **35**）。
- MCP/真实 CLI 实机用例覆盖（按场景编号归并，同一用例在两种 placement 或两种 picker 下交叉执行的单独计入组合）：
  - 主日常工作流：session placement 8 个步骤（未保存编辑 → `:MuxGroveNew` 选起点 `main` 与 `minimal` → 后台打开查焦点 → 全局列表搜索打开 B 同名分支 → `:MuxGroveLast` 返回 → 跨工作树打开同一文件与 `:MuxGroveDiff` → 取消停止/确认停止 → 重开/运行中阻止移除/停止并移除）；window placement 同等主路径 8 个步骤（另含 `WT-<项目>` session 归属、分支名 window、同项目第二分支共用 session、主分支路径复用 `external=true`、window 级 stop 兄弟保护）。共约 16 条主链路组合。
  - 扩展组 1（身份与复用）：连续重复打开、手工重命名 session 与 window 后打开复用、关闭 `claude` 角色 pane 后重开补齐、非零退出（`exit 7`）死 pane 原位 respawn 且 editor PID 不变、window 模式同名项目/别名与路径前缀边界（源码核对 `r + "/"`）等约 8 项。
  - 扩展组 2（选择器）：内置 `inputlist`、Snacks、 fzf-lua 三种适配器；`:MuxGrove`、`:MuxGrove global`、`:MuxGroveGlobal`、`:MuxGroveActions`、`:MuxGroveWaiting`；fzf `enter`/`ctrl-o`/`ctrl-b`/`ctrl-p`/`ctrl-x`/`ctrl-r`/`ctrl-f`（部分 mock 交叉）与 `<Esc>`；Snacks `<CR>`/`<Esc>`；fzf 搜索词保留、切范围保留查询、置顶/后台打开原地刷新、`Session:close()` 关闭 fzf 与 snacks 窗口；空工作区 `pick_waiting` 提示；无参数 `:MuxGroveStop`/`:MuxGroveRemove`/`:MuxGroveDiff` 选择器与 Esc 取消；约 22 项。
  - 扩展组 3（新建与模板）：分支名/起点/模板/任务 4 步各自 `<Esc>` 取消、空分支名、含空格非法分支名、`--new` 已存在分支冲突、目标路径非空目录冲突（`keep.txt` 保留）；自定义 `.muxgrove.toml` `flow` 模板 preview 纯解析、未信任拒绝 `trust_required`、trust 后创建成功（copy `.env.local` 与 symlink `.env-link` 正确、hook 执行 1 次）、重开不重跑 hook、改文件后 digest 失效重新要求信任、无效 TOML 解析报错、`copy` 越界 `../` 拒绝、选择器 `offer_trust` Cancel 零副作用与 minimal 替代模板不执行不可信 hook；约 20 项。
  - 扩展组 4（停止与移除）：无效 ID（`not_found` exit 2）、stdin 写端不关闭也不阻塞、confirm token 单次使用（重放拒绝）、跨 kind token 混用拒绝、预检后 tracked 脏改/忽略文件变化使 token 失效、fresh preflight 对 tracked/untracked/ignored 的阻止、主工作树保护、`git worktree lock` 保护（发现并修复 BUG-5）、跨 socket 活动环境阻止、不可达 socket 绑定本地记录 `unbind` 不杀远端会话、阻塞 `remove` 在 Lua/TUI 确认后仍被后端拒绝；约 20 项（含首轮证伪和修复后复测）。
  - 扩展组 5（文件与 RPC）：双 Neovim 实例 `edit_in_worktree` 与 `:MuxGroveDiff`、目标 12 行短文件从 28 行请求截断到第 12 行（目标实例 nvim-pilot 核实光标 0-based 11）、目标缺失文件不创建新文件且 WARN 反馈、越界软链接 `symlink_safe=false` 拒绝、目标 RPC 设为失效 socket 返回 `rpc_failed=true`（`connection refused`）不串实例、源未保存缓冲区内容/`modified=true` 全程不变、Diff 两个只读 `nofile` scratch 缓冲区；session 模式全通，window 模式首轮失败并已修复复测通过。
  - 扩展组 6（TUI 与 Popup）：真实附着 PTY 客户端下 TUI 在 pane 中运行：`tab` 切范围、`/` 中文过滤（`beta 空间` 从 `8/8` 收窄到 `2/8`）、`p` 置顶/取消、`w` 等待过滤、`s`/`d`/`n` 模态与 `esc`/`n` 取消（`cancelled; nothing changed`）、阻止 `remove` 模态按 `y` 拒绝保留目录、跨端移除后 `r` 刷新触发 `selectionLost`（未动光标按 `s` 被拦截，显式 `j` 后才打开模态）、64x20 窄窗口与恢复 110x31、`q` 退出回 shell；真实 `display-popup`（FIFO 向真实 PTY 客户端注键）打开/过滤/`<CR>` 前台打开（仅切客户端 C，`/dev/ttys113` 从 `$4` 切到 `$8`，其他客户端不动）与 `q` 退出；约 16 项。
  - 扩展组 7（并发与恢复）：双进程并发 `open` 同一工作区（session 模式两边都拿到同一 session `$13`，仅 1 个受管 session；window 模式一个 `window_created` 一个 `window_reused` 同一 `@18`，仅 1 个标记 window）；交错 `project`/`global` `client.list` 回调都送达；fzf picker 打开后立即 `close()` 无迟到浮窗；CLI 二进制缺失（`cli_missing`）、坏 JSON（`protocol_error`）、协议版本不符（`protocol_mismatch`）、超时（300ms timeout）、不存在 socket 上 `list`（优雅离线列表）与 `open`（自动拉起对应新 socket 服务器）、临时 S3 tmux 服务器按精确 PID 终止后 `open` 自动恢复；约 14 项。
  - 扩展组 8（等待与恢复对话）：合成 hook `UserPromptSubmit`→`working`、`Notification`→`waiting`、同事件同时间戳重复→`deduped`（等待列表仍为 1 条）、旧时间戳→`stale_ignored`、带 `agent_id` 的 `SubagentStop` 隔离不覆盖主会话状态与 `conversation_id`、错误 `generation` 与不匹配 pane 拒绝；`agent launch` 同代次防自动重放（同/不同 operation-id 均 `skipped=true`）、模拟 `unknown` 投递状态返回 `conflict/task_verify/pending_verify=true` 禁止自动重放、`--force-resend` 显式确认后才投递；合成敏感标记经 `--task-stdin` 投递后，在 SQLite DB/WAL、`preferences`、state 目录、XDG 配置、测试日志及 pane 回显中的匹配次数均为 **0**；状态栏 `status.line()` 20 次调用子进程数为 **0**、两次 `status.refresh()` 通知计数保持 1（同一等待事件不重复通知）；约 15 项。
  - 合计 MCP/CLI 实测子场景约 **165** 项次（含首轮失败后修复复测与跨 placement 交叉项），加上全量自动化测试（Go 39 个顶层测试函数 + Lua 35 个 `it`）覆盖。

## 3. 首轮问题汇总与修复结果（按严重程度排序）

首轮在**未改动源码**（`7859f1e`）上测试，共确认 **9 项项目缺陷/一致性问题**。全部 **已修复**、补回归测试并通过原 MCP 操作复测。以下按数据安全/环境隔离、主流程阻塞与功能错误、反馈与体验排序。

---

### 3.1 BUG-2（P1，数据/主流程集成阻塞：session 模式下默认 `hook-config` 丢失角色与 session_id）

- **位置**：`internal/app/events.go:86`（`runHookIngest` pane 选项推导）。
- **现象与首轮证据**：
  - `agent hook-config --provider claude` 生成的 hook 命令是 `muxgrove agent hook --provider claude`（**不带 `--role`**），完全依赖 pane 选项推导身份。
  - 对 session 模式受管 pane `%4`（`@muxgrove_role=editor`）运行默认命令并喂入合成 `Notification` JSON，返回 `accepted:false, ignored:true, reason:"cannot determine workspace/role from pane or flags"`（exit 0）。对照 window 模式 pane `%8` 同命令 `accepted:true`。
- **最小复现**：`tmux -S <S1>` 上已有 session placement 受管 pane，用干净环境执行 `echo '{"session_id":"s1","hook_event_name":"Notification"}' | TMUX_PANE=<pane> muxgrove --socket <S1> --state-dir <ST> agent hook --provider claude`。
- **根因**：`display-message` 格式以 window 模式的空选项 `#{@muxgrove_window_workspace}\t#{@muxgrove_window_generation}` 开头，session 模式下原始输出以 `\t\t` 开头；`strings.TrimSpace(out)` 把前导 `\t` 分隔符一并删掉，字段左移导致 `f[4]`（role）、`f[5]`（session_id）取到补齐空串。
- **修复**：改为 `strings.Split(strings.TrimRight(out, "\r\n"), "\t")`，只去尾部换行、保留前导空字段。
- **回归与 MCP 复测**：`TestMCPRegressionHookRoleDerivedFromPaneDefaultCommand`（先红后绿，精确使用默认 hook 命令 + `TMUX_PANE`）。修复后用原 CLI 对 session pane `%4` 复测：返回 `accepted:true, outcome:"created", status:"waiting", role:"editor", conversation_id:"fix-check-sess"`。

### 3.2 BUG-7（P2 偏 P1，环境隔离风险：Lua 单次调用 `opts.socket` 被忽略）

- **位置**：`lua/muxgrove/client.lua`（`M.open`/`M.create`/`M.last`）、`lua/muxgrove/init.lua`（`M.stop`/`M.remove`/`M.pick_waiting`）、`lua/muxgrove/files.lua`（`diff_with_worktree`）调用 `client.request` 时第 3 个参数遗漏 `socket`。
- **首轮证据**：在配置 `state.opts.socket = S1` 的隔离 Neovim（`4f900eb`）调用 `require("muxgrove").open({ workspace_id = <ws>, socket = "/tmp/tmux-501/mge2e7741b.sock", background = true })`，返回 `actual_socket` 为 S1 并在 **S1** 上建了 session `$14`（用户明确指定的 S2 被忽略，跨 socket 开错对象）。
- **修复**：在以上 Lua 入口把 `socket`、`timeout`（以及 `open` 的 `client`、`placement`）透传到 `client.request` 的 request opts。
- **回归与 MCP 复测**：`mcp_audit_regression_spec.lua` 断言 6 类操作生成的 argv 均含 `--socket /tmp/mg-spec-sock-two.sock`（先红后绿）。修复后在新实例 `085fe50` 上 `open({ socket = S2 })` 返回 `socket = <S2>`、session 建在 S2 上；随后 `stop({ socket = S2 })` 在 S2 上停止成功。

### 3.3 BUG-1（P1，window placement 功能错误：`editor register-rpc` 在 window 模式恒失败）

- **位置**：`internal/app/editor.go:106`（`register-rpc`）。
- **首轮证据**：受管 window `@8`（`@muxgrove_window_workspace=47a24078-...`）内 editor pane `%8` 的 `@muxgrove_nvim_rpc` 为空；在 `%8` 的 Neovim 内手动执行 `register-rpc` 返回 `registered:false, reason:"window/pane does not match managed window"`。原始 tmux format 输出实测为 `"\t\t$6\t47a2...\tcb9c...\t@8\n"`，`TrimSpace` 吃掉前导两个 tab 后 `f[3]` 变成 generation 而非 workspace_id。
- **影响**：VimEnter 自动 RPC 注册与手动注册全部静默失败，window 模式下无法通过受管 RPC 定位编辑器。
- **修复**：同样改为 `strings.TrimRight(out, "\r\n")`。
- **回归与 MCP 复测**：包含在 `TestMCPRegressionWindowRegisterRPCAndLocateScoped`（先红后绿）。修复后新建 window 工作区 `win-fix-v1`（window `@21`）的 editor pane `%23` 启动后**自动注册** `@muxgrove_nvim_rpc=/tmp/.../nv-41513-...sock`（无需手动干预）。

### 3.4 BUG-3（P1，window placement 功能错误：`editor locate` 只认 session 绑定导致 `edit_in_worktree` 不可用）

- **位置**：`internal/app/editor.go` `locate` 分支（原 200-202、263-279 行）。
- **首轮证据**：对正在运行的 window 工作区 `88cd3bf5-...`（window `@10` 在 `WT-alpha` `$6` 中）执行 `edit_in_worktree` 返回 `editor_jumped:false, reason:"no active binding on socket"`；不带 `--open` 的 `locate` 返回 `reason:"workspace session not running"`。并且原代码即便拿到 `session_id` 也按 `ListPanes(binding.SessionID)` 扫描——在共享的 `WT-<项目>` session 下会跨工作树挑到别的 window 的 Neovim。
- **修复**：`locate` 增加 window 环境解析（`ResolveWindowEnvironment`），查找范围严格限定在**目标 window 的 pane 列表**（`ListPanesInWindow(winEnv.WindowID)`）或已验证的 session binding pane 列表中，优先 `editor` 角色 pane；`window` placement 下优先取标记 window 环境。
- **回归与 MCP 复测**：`TestMCPRegressionWindowRegisterRPCAndLocateScoped` 同时在同一 `WT-` session 的两个工作区验证 RPC 注册与各自 locate 互不串实例（先红后绿）。MCP 实机复测：新建同 session `$6` 下第二个工作区 `win-fix-v2`（window `@22`、pane `%24`、自动注册 RPC），从 `win-fix-v1` 的 Neovim（`3bb5953`）调用 `edit_in_worktree` 指定 `src/deep/nested/note.txt`、`line=8`，返回 `editor_jumped:true, pane_id:"%24", line:8`；nvim-pilot 绑定 v2 目标 Neovim（`128a011`）核实其当前缓冲区为 `win-fix-v2-.../note.txt`、光标 `line=7`（0-based，即第 8 行），v1 Neovim 缓冲区未被改动。

### 3.5 BUG-4（P2，功能错误：文档命令 `template preview --template flow` 预览成 `minimal`）

- **位置**：`internal/app/template.go:121`（`case "preview"`）。
- **首轮证据**：项目 `.muxgrove.toml` 定义了带 hooks/copy 和 `windows`（name=`dev`）的 `[templates.flow]`，执行文档中的 `muxgrove template preview --template flow --project <id> --json` 返回 `preview.name="minimal", source="builtin", windows=["editor"]`。换成 `--template flow template preview` 位置也一样错误。
- **根因**：`ParseGlobals` 把 `--template` 提取到全局 `inv.Ctx.Template` 并从 `rest` 中剥离，而 `parseTemplateSubFlags(rest)` 只扫 `rest`，得到空字符串后走了默认模板解析。
- **修复**：`parseTemplateSubFlags` 后补 `if tmplName == "" { tmplName = inv.Ctx.Template }`。
- **回归与 MCP/CLI 复测**：`TestMCPRegressionTemplatePreviewHonorsTemplateFlag`（覆盖参数在子命令前后两种位置，先红后绿）。修复后实机执行 `template preview --template flow --project ...` 返回 `preview name= flow windows= ['flowwin']`。

### 3.6 BUG-5（P2，保护一致性：`remove` 预检的锁定状态读 DB 旧值）

- **位置**：`internal/app/lifecycle.go` `buildPreflight`。
- **首轮证据**：外部执行 `git worktree lock <wt>` 后立刻运行 `muxgrove remove <ws> --json`，预检返回 `locked:false, blocked:false, reasons:[]`；先跑一次 `list`（触发 worktree 同步）后再跑 `remove` 才变成 `locked:true, blocked:true`。底层 `git worktree remove`（无 `--force`）仍会拒绝锁定工作树（实测 confirm 返回 conflict 且 `dir_exists=true`），无直接误删，但预检与确认凭据的 `blocked` 判断不真实，违背 README“锁定工作树预检一律阻止”的承诺。
- **修复**：`buildPreflight` 开头用 `g.ListWorktrees` 实时查询并更新 `p.Locked`、`p.IsMain`（再计算 reasons 与 digest）。锁状态在预检与 confirm 之间变化会同时影响 `Blocked` 摘要 digest，导致旧 token 失效。
- **回归与 CLI 复测**：`TestMCPRegressionRemovePreflightReflectsLiveLock`（锁/解锁全程不调用 `list`）。实机复测：外部 lock 后不跑 `list` 立即 `remove` 预检返回 `True True ['worktree is locked']`；unlock 后返回 `False False []`，工作树目录保留。

### 3.7 BUG-6（P2，反馈含糊：超时/非零退出且 stderr 为空时错误消息为空串）

- **位置**：`lua/muxgrove/client.lua` `M.request` 与 `M.request_sync`（`trim(out.stderr or "...")`）。
- **首轮证据**：包装脚本 `sleep 3` 配 `timeout=300` 调用 `client.request`，返回 `err = { code="cli_exit", exit_code=124, message="" }`。Lua 中空串是真值，`out.stderr or "fallback"` 不会回退，所有上层 `"... failed: " .. err.message` 变成只有冒号没有原因。
- **修复**：先 `local stderr_trim = trim(out.stderr)`，为空时回退为 `"muxgrove exited with code " .. tostring(exit_code)`（同步与异步两处一致）。
- **回归与 MCP 复测**：Lua 回归测试覆盖异步与 `request_sync`；在 `085fe50` 上重跑同一 `sleep 3` 超时脚本，返回 `timeout_msg = "muxgrove exited with code 124"`。

### 3.8 UX-FZF-1（P2，体验问题：fzf-lua `ctrl-p`/`ctrl-b` 原地操作卡在 hit-enter 与 `[Process exited 0]`）

- **首轮证据**（在 `%1` 默认 `vim.notify`、fzf 0.70、fzf-lua 下）：
  - 打开 `:MuxGroveGlobal` 按 `<C-p>`，0.5s 后 `get_editor_state` 观测 `mode = "r"`（`hit_enter_candidate`，`requires_user_input=true`），画面为浮窗内 `[Process exited 0]` + 底部 `Unpinned ... Press ENTER or type command to continue`；必须手动按 `<Enter>` 才恢复。`<C-b>` 同样复现。对照 `ctrl-x`/`ctrl-r` 能原地保留查询词刷新。
- **根因（两段叠加）**：
  1. fzf-lua 的 `reuse = true` 动作通过 `--bind key:print(key)+accept` 让 fzf 进程退出，但 `M.fzf` 不关闭旧窗口，留给下一次 `fzf_exec` 复用窗口框。`ctrl-x`/`ctrl-r` 在动作函数内同步立即刷新所以正常；`ctrl-p`/`ctrl-b` 等异步 CLI 回调完成后再 `refresh` 重开时，旧窗口复用路径（`_reuse` 换新临时终端 buffer）与终端退出/消息窗口切换交错，导致新 fzf job 退出或停在 `[Process exited 0]`，Neovim 卡在 `mode="r"`。
  2. 在旧终端已退出、新 fzf 尚未进入 terminal 模式的时间窗内调用 `vim.notify`（以及紧随窗口创建时的 `nvim_echo`）会触发原生 `Press ENTER` 提示并阻塞后续重开回调。
- **最小修复（经多轮 MCP 对照验证）**：
  - `ctrl-b`、`ctrl-p` 改为普通 table 动作（保留 `header` 与 `fn` 字段兼容既有调用），去掉 `reuse = true`，让 fzf-lua 在动作执行前正常关闭旧 fzf 窗口，异步操作完成后重新打开干净窗口。
  - 原地动作反馈通过 `notice_to_cb` 收集，在 `reopen_notice` 重开的新 fzf picker **header 追加一行**显示（`header_extra`），不再向 Neovim cmdline 发 `echo`/`notify`。
  - `Session` 默认 `notify` 对 fzf 适配器使用单行有界宽度的 `nvim_echo(..., false, { verbose = false })`（用于其他未走 header 的路径），非 fzf 适配器保持 `ui.notify`/`vim.notify` 不变。
- **MCP 复测证据**（在 `085fe50` 上只按键、中途不按 `<Enter>`）：
  - `<C-p>` 后 1.5s：`get_editor_state` 返回 `observed_mode="t"`、`no_native_prompt`；`snapshot-pane` 显示 `MuxGrove (global)>  20/20` 实时列表和 header 新增行 `Unpinned /private/tmp/...`（无 `[Process exited 0]`、无 `Press ENTER`）。
  - 紧接着 `<C-b>` 后 2s：仍为 `mode="t"`（`no_native_prompt`），列表实时 `20/20`，header 显示 `Opened in background /private/...`。
  - 按 `<Esc>`：`floats_after_esc = 0`，`mode = "n"`。
- **回归测试**：新增 Lua 用例断言 `ctrl-b`/`ctrl-p` 不发 cmdline echo（`echo_calls == 0`）且第二次 fzf_exec 的 header 含 `Opened in background`/`Pinned` 反馈。

### 3.9 OBS-4（P3，体验一致性：`M.stop` 预检已 blocked 仍弹 Confirm 对话框）

- **位置**：`lua/muxgrove/init.lua` `M.stop`（对照 `M.remove` 已有 `preflight.blocked` 检查）。
- **首轮证据**：对未运行工作区执行 `stop` 返回 `exit=3`、`error.code="confirmation_required"`、`result.blocked=true` 且带 `confirm_token`；`M.stop` 弹出 `Confirm stop`，用户确认后才收到后端 `conflict` 拒绝（后端本身始终拒绝、无破坏副作用）。
- **修复**：`M.stop` 在 preflight 带 `blocked=true` 时直接走 `cb({ code="conflict", message="stop blocked by preflight: ..." })`，默认回调通过 `notify` 明确提示原因（同时给 `stop`/`remove` 透传 `opts.socket`/`timeout`）。
- **MCP 复测**：在 `085fe50` 上对已停止工作区调用 `mg.stop(..., confirm = function() confirm_called = true ... end)`，结果 `confirm_prompt_called = false`，回调收到 `code="conflict"`、`message="stop blocked by preflight: workspace is not running on target socket"`。

## 4. 仍可复现 / 未改动的观察项（区分第三方、预期行为与偏好）

以下项在基线或修复后版本上仍可观察到，但属于协议语义、设计权衡、第三方默认行为或不明确的交互偏好，按任务要求**未顺手重做交互**：

1. **`agent hook` 去重返回的 `accepted` 语义（P3 观察）**：完全重复事件返回 `outcome:"deduped"` 但 `accepted:true`（`events.go:227` 仅把 `stale_ignored` 设为 `accepted=false`）。底层数据与等待列表确实只记一次（实测 waiting 项数为 1），不是重复写库 bug，只是调用方若只读 `accepted` 可能误解为新建。未改协议字段语义。
2. **TUI `b` 后台打开也会退出 TUI（需求偏好待确认）**：`internal/tui/model.go` `opDoneMsg` 对 `msg.kind == "open"` 一律 `tea.Quit`，而 `openCmd` 对前台/后台都填 `kind:"open"`，所以 `b` 与 `enter` 一样退出并输出 `{"closed": true}`。与 Neovim fzf picker 的 `ctrl-b` 保持打开不一致，但 README 只写“`b` 后台打开”未明确是否关 TUI，列为产品偏好确认项，未擅自改。
3. **TUI 视觉/文案小瑕疵（P3 未改）**：
   - confirm 模态显示 `target env: &{Socket:... WorkspaceID:...}` 原始 Go 结构体转储（下一行已有可读 `env: socket=... session=...`），非运行目标时显示 `target env: <nil>`。
   - `BLOCKED` 的 remove 模态底部仍提示 `y: confirm`，按 `y` 后由后端拒绝并回列表显示 `remove failed: remove blocked by preflight: ...`（已验证不会删除工作树），交互上多一步无效确认。
   - 64x20 窄窗口下列表和状态提示可读无崩溃，但底部快捷键栏右侧被截断（`…`）；列表行 branch 列未按等宽补齐导致 path 起点随分支长度轻微不齐。
4. **`new` 在模板未信任或 init 失败时先建工作树/分支（设计权衡）**：`new flow-ws1 --template flow` 在未 trust 时 exit=3 `trust_required`，但 worktree 与 branch 已建好（带 `actions` 指向 `open` 复用入口，`operations` 表记 partial）；再次 `new`（trust 后）走 `worktree_reused` 成功。信任拦截本身有效（不可信 hook 从不执行，已实测 `UNTRUSTED-HOOK-RAN` 标记不存在），属于先落盘可续跑的设计而非安全漏洞。`--no-open` 不查模板 trust 也在后续 `open` 时强制拦截。
5. **Snacks 在 insert 模式下需要按两次 `<Esc>` 才关闭选择器（第三方默认映射）**：第一次 `<Esc>` 退出 insert（浮窗仍在），第二次 `<Esc>` 关闭选择器并最终回调 `cb(nil)`（实测确认框最终正确触发 `stop cancelled`、浮窗归零）。这是 Snacks 默认键位行为，MuxGrove 未自定义 Snacks 键位。

## 5. 未验证与覆盖边界（明确标注）

- **真实 Agent 账号与真实凭据往返未测**：真实 Claude Code / Codex 模型交互、真实进程触发 hook、真实对话 `--resume` 恢复均未执行（严格遵守不触碰真实 `~/.claude`/`~/.codex` 与真实凭据的要求，全部用替身和脱敏合成 JSON）。
- **`display-popup` 内部字符画面未能直接抓屏**：tmux popup pane 不出现在 `list-panes` 中，`snapshot-pane` 抓不到弹窗网格；本轮通过真实 PTY 终端输入 FIFO 注键 + popup 进程退出状态（打开后 `<CR>` 退出码 0、`q` 退出码 0）+ 客户端焦点切换（仅 `/dev/ttys113` 移动、其余客户端不动）交叉验证了行为。逐字符画面文本属**部分验证**。
- **fzf `ctrl-s`/`ctrl-d`/`ctrl-f`/`ctrl-a` 的全流程实机按键**：单测/`ui_audit_spec` 已覆盖这些 action 绑定与回调（mock 层），本轮真实按键逐一重跑并全程核对的 fzf 键位是 `enter`、`ctrl-p`、`ctrl-b`、`ctrl-x`、`ctrl-r`、`Esc`；`ctrl-f` diff 通过 `:MuxGroveDiff` 与 `item_actions` 的 diff 分支交叉验证。
- **超时时包装脚本孙进程的即时清理细节**：300ms 超时返回了 `exit_code=124` 与清晰消息；测试脚本中的 `sleep 3` 子进程会在 3 秒后自然退出（最终清理时全量检查已确认 0 残留进程），未单独追踪 `vim.system` 超时瞬间孙进程是否被进程组一次杀掉。
- **外层环境变量卫生（测试夹具注意项，非缺陷判定）**：`internal/cli/context.go` 的 `CleanEnv` 会移除子进程 `TMUX` 与 `TMUX_TMPDIR`，但保留 `TMUX_PANE`。在 tmux pane 内运行 agent/hook 这是必需且正确的；从非目标 pane 的外部 shell 手工调试 hook 时需显式指定 `--pane` 或干净 `TMUX_PANE`，否则 pane 身份校验会按预期拒绝不匹配来源（本次首轮手工脚本即踩到此项，后改用正确 `TMUX_PANE`/`--pane` 后验证通过）。

## 6. 环境/测试夹具排障记录（不判为项目缺陷）

以下现象在排查中确认由测试环境配置或操作方式导致，记录以免后续重复误判：

1. Neovim 0.13 不支持 CLI 参数 `--shadafile=NONE`（需用 `-i NONE`），误用导致 nvim 启动即退出（pane 留 `status 1` 死亡，反而验证了 `remain-on-exit=failed` 保留非零退出 pane）。
2. `--noplugin` 下不会自动执行 `plugin/muxgrove.lua`，测试 `init.lua` 需显式 `runtime! plugin/muxgrove.lua`。
3. 单独 require `snacks.picker` 而不运行 `require("snacks").setup()` 会报 `global 'Snacks' is nil`，属测试配置缺失。
4. TUI 未启动前向 pane 发送的裸 `Escape`（`\x1b` 字节）残留在 PTY 输入队列，TUI 启动后读到立即按列表态 `esc` 退出并输出 `{"closed": true}`；启动前排空输入队列（`C-c` + 干净提示符）后 TUI 运行稳定。
5. `tmux display-popup` 会阻塞调用方 tmux client 进程直到弹窗关闭，测试脚本必须用 `Popen` 非阻塞调用（用 `subprocess.run` 同步等待再发关闭键会造成自死锁，已中止该后台任务并清理）。

## 7. 修改文件清单

| 文件 | 改动摘要 |
| --- | --- |
| `internal/app/editor.go` | `register-rpc` 保留前导 tab 分隔（只去尾部换行）；`locate` 支持 window 环境并在目标 window/受管 session pane 范围内查找 RPC |
| `internal/app/events.go` | hook pane 选项推导去掉 `TrimSpace` 对前导 tab 的吞噬 |
| `internal/app/template.go` | `template preview` 回退使用 `inv.Ctx.Template` |
| `internal/app/lifecycle.go` | `buildPreflight` 实时读取 git worktree 的 `locked`/`is_main` 状态 |
| `lua/muxgrove/client.lua` | 超时/空 stderr 错误消息非空回退（同步+异步）；`open`/`create`/`last` 透传 `socket` 等请求参数 |
| `lua/muxgrove/init.lua` | `stop`/`remove` 透传 `socket`/`timeout`/`placement`；`stop` 预检 `blocked` 直接报 conflict 不弹无效确认 |
| `lua/muxgrove/files.lua` | `diff_with_worktree` 透传 `socket`/`timeout`/`placement` |
| `lua/muxgrove/picker.lua` | fzf `ctrl-b`/`ctrl-p` 去掉异步不兼容的 `reuse=true`，反馈改到新 picker header 显示；fzf 默认通知非阻塞单行 echo |
| `tests/mcp_audit_regression_test.go`（新增） | 4 个 Go 回归测试（先红后绿） |
| `spec/muxgrove/mcp_audit_regression_spec.lua`（新增） | 5 个 Lua 回归测试（先红后绿） |
| `doc/muxgrove.txt`、`README.zh-CN.md`、`README.md` | 补充 fzf `ctrl-p`/`ctrl-b` header 反馈说明 |

## 8. 回归与静态检查结果

- 红测记录（未修复源码 + 新增回归测试）：
  - `go test -count=1 -run TestMCPRegression ./tests/ -v`：4 个测试全部失败于预期生产原因（`register-rpc ... window/pane does not match managed window`、`hook ... cannot determine workspace/role`、preview 返回 `minimal`、`locked=false blocked=false`），`go test` 非零退出码 1。
  - `make test-lua`：新增 4 个初始 Lua 回归用例全部失败（`Error 1`），其余原有 Lua 用例通过。
- 修复后全量门禁：
  - `go vet ./...`：通过（exit 0）。
  - `go test -race -count=1 ./...`：**全部通过**（exit 0；`internal/cli` 1.409s、`internal/git` 1.686s、`internal/template` 1.495s、`internal/tui` 1.516s、`tests` 60.013s，race 未检出数据竞争）。
  - `make test-lua`：全部 **35** 个 Lua 用例通过（`Failed: 0, Errors: 0`，退出码 0）。
  - `luacheck lua/muxgrove plugin/muxgrove.lua --globals vim`：**0 warnings / 0 errors**（8 个文件 OK）。

## 9. 本机部署替换与清理核验（交付后记录）

- 代码与测试修复提交：`d3d7588131bbff9e28b9135b88edb342b41160da`（`fix(open,editor,agent,client): resolve window RPC, hook role, socket and picker issues from MCP audit`，本报告在紧随其后的独立文档提交中入库；二进制源码与该提交一致）。
- 已按 `AGENTS.md` 执行完整部署：
  - `make build VERSION=d3d7588131bbff9e28b9135b88edb342b41160da` → 生成 `/Users/pittcat/Dev/lua/muxgrove/muxgrove`。
  - `make install VERSION=d3d7588131bbff9e28b9135b88edb342b41160da` → 安装 `/Users/pittcat/.local/bin/muxgrove` 及 bash/zsh/fish 补全。
- 实际加载路径确认与版本核验：
  - Space-Vim 配置（`core/lua/spacevim_plugins.lua:530`）为 `dir = "/Users/pittcat/Dev/lua/muxgrove"` 本地路径（`picker="fzf-lua", placement="window"`），因此插件实际加载的就是本仓库目录的 Lua 源码与根目录 `./muxgrove` 二进制，`make build` 已直接替换该二进制。
  - `./muxgrove --version` → `muxgrove d3d7588131bbff9e28b9135b88edb342b41160da (protocol 1)`。
  - `~/.local/bin/muxgrove --version` → `muxgrove d3d7588131bbff9e28b9135b88edb342b41160da (protocol 1)`。
  - 补全均包含 `placement` 参数：bash 补全 `--placement` 命中 7 处，zsh `_muxgrove` 命中 1 处，fish 补全含 `complete -c muxgrove -l 'placement'`（第 36 行）。

- 清理确认：本轮创建的临时根目录 `/tmp/mg-e2e-7741`（含测试仓库与 module cache）已删除；两个隔离 tmux socket 服务器按各自精确 `#{pid}` 终止且 socket 文件已不存在（`/tmp/tmux-501` 下无 `mge2e7741*`）；本轮启动的测试 Neovim 进程数为 0；PTY 附着客户端脚本已终止；未执行任何裸 `kill-server`（仅对临时 socket 的精确 server PID 发信号）。
- 未受影响证明：用户默认 tmux socket `/tmp/tmux-501/default` 仍可正常列出既有会话（如 `dotfiles`、`WT-muxgrove` 等，均原样保留）；真实仓库 `muxgrove` 的 `git worktree list` 不含任何 `/tmp/mg-e2e-7741` 路径；用户 `task.md` 的未提交修改保留在工作区未动。
