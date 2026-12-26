---
title: "MuxGrove Neovim Plugin UI / Interaction Audit Report"
type: report
date: 2026-12-26
---

# MuxGrove Neovim 插件 UI / 交互问题审计报告

## 1. 摘要（Executive Summary）

本次审计在用户正在使用的真实 Neovim 实例（PID 51715）中，通过 `nvim-pilot` MCP 对 MuxGrove Neovim 插件的主要界面与入口进行了实际操作与界面采样，并对照阅读了 `muxgrove` 插件源码（提交 `b6b3e0b`）以及宿主 Space-Vim 的 fzf-lua / dressing 配置。

核心结论：

1. **存在一个 P0 级全局弹窗失效问题（非 MuxGrove 独有，但直接重创 MuxGrove 的所有选择菜单）**：在当前 Space-Vim 环境下，用户在 `vim.ui.select` 选择列表中按一次 `<Esc>` 取消，会导致 **dressing 的全局串行 `select` 队列永久卡死（`consuming = true`）**，此后所有 `vim.ui.select` 调用静默排队、不再弹出任何窗口也不报错。根因在 Space-Vim 引入的 fzf-lua `'fzf-vim'` profile 默认开启了 `hide` profile（`<Esc>` 绑定为隐藏窗口而非正常 abort），与 dressing 的“只有回调执行才推进队列”机制叠加所致。
2. **MuxGrove 当前配置的 fzf-lua 主选择器过于简陋**：直接复用裸 `fzf_exec`，无窗口标题、无动作快捷键、无列对齐/颜色，且把 6 个功能入口与 worktree 混排在一个列表里；主选择器中选中 worktree 只能前台 `open`，无法完成后台打开/stop/remove/pin/diff。
3. **三套 UI 组件混用、反馈不一致且存在静默吞错**：主选择器用 fzf-lua，其余菜单/输入框硬编码调用全局 `vim.ui.select`/`vim.ui.input`（被 dressing 接管），通知走 Snacks；`stop`/`remove`/`diff` 的命令层默认回调是空函数，预检失败或参数 ID 无效时**完全静默无提示**；`item_actions` 中 `stop`/`pin` 成功后既不通知也不刷新列表。
4. **`snacks` picker 适配器同样不可直接作为替代启用**：实测默认开启了预览器但传入条目无 `file` 字段，右侧预览窗直接显示 `error: Item has no file` 及内部 Lua table 全字段 dump。

---

## 2. 测试对象、连接与验证方法

### 2.1 环境与被测实例

| 项 | 值 |
| --- | --- |
| 目标 Neovim 实例 PID | `51715` |
| Servername（`identity.servername`） | `/var/folders/7y/2grn5mbd2db8q044ms_1kt_80000gn/T/nvim.pittcat/2RnM5e/nvim.51715.0` |
| 启动方式 | `/Users/pittcat/.local/share/bob/v0.13.0/bin/nvim --embed`（内嵌于外层 Neovim 终端，tmux 内运行，`$TMUX` 非空） |
| Neovim 版本 | `0.13.0` |
| 实例 cwd / project_root | `/Users/pittcat/Dev/lua/muxgrove` |
| 当前文件 | `/Users/pittcat/Dev/lua/muxgrove/task.md`（测试全程 `modified = false`，内容未改动） |
| nvim-pilot `connection_id` | `075541d`（generation 1，已通过 `resolve_instance`、`inspect_instance`、连接时 `expected` 与 `connection_status` 校验身份） |
| MuxGrove 插件源码与 lazy 安装提交 | `b6b3e0b`（`~/.local/share/nvim/lazy/muxgrove`，二进制 `./muxgrove` 由 `./scripts/install.sh --local` 编译） |
| MuxGrove lazy spec（Space-Vim） | `picker = "fzf-lua"`，`cond` 为 `$TMUX` 存在；测试开始前实例处于懒加载未加载状态 |

### 2.2 宿主 Space-Vim 的相关 UI 接管现状（实测基线）

- `vim.ui.select` 与 `vim.ui.input` 均被 `dressing.nvim` 的 `lua/dressing/patch.lua` 替换接管。
- dressing `select` 默认后端优先级（`dressing.nvim/lua/dressing/config.lua:70`）：`{ "telescope", "fzf_lua", "fzf", "builtin", "nui" }`。
  - 其中 `telescope` 后端因 Space-Vim 给 `telescope.nvim` 配了 `module = false`（lazy.nvim 模块加载时直接报错，`is_supported()` 中的 `pcall(require, "telescope")` 失败）而被跳过，实际落到 `fzf_lua` 后端（`fzf-lua.providers.ui_select`）。
  - 注：`dressing.select.fzf_lua` 的 `is_supported` 只 `pcall(require, "fzf-lua.providers.ui_select")`，模块 require 成功即认为支持，并不会先调用 `register()`。
- `vim.notify` 被 `snacks.nvim` 的 notifier（`snacks/notifier.lua`）接管，弹窗为 Snacks toast。
- `<Space>` 本身存在 which-key v3 注册的回调映射（`desc = "which-key-trigger"`）。

### 2.3 已实际执行的界面操作与检查

1. `:MuxGrove` 主选择器（fzf-lua 适配器）：打开、观察窗口几何/边框/标题/候选项行内容、输入过滤词 `Switch`、选中 `Switch to global search` 回车执行、观察重开行为、`<Esc>` 关闭并核对无残留浮窗。
2. `<Space>t`（which-key 前缀）：实测 which-key 弹出层行内容与布局。
3. `:MuxGroveNew`（即 `<leader>tc` 映射的命令）：打开新建分支 `DressingInput` 输入框，检查尺寸/位置/标题/插入模式；按一次 `<Esc>` 观察行为；后续清理残留输入框并核对无副作用。
4. `MuxGroveActions`（即 `<leader>td` 映射的命令）：打开第一步工作区选择列表、输入过滤词测试过滤生效、观察菜单类型。
5. `vim.ui.select` 队列状态只读诊断：通过 `debug.getupvalue` 只读读取 `dressing.select` 内部 `queue`/`consuming` 与 `dressing.input` 内部队列（测试前后均核实）。
6. `<Esc>` 与 `<C-c>` 对照实验：在干净复位后的选择列表上分别按 `<Esc>` 和 `<C-c>`，核对 `on_choice` 是否被调用、队列 `consuming` 是否恢复、是否有残留窗口或隐藏 fzf buffer。
7. `MuxGroveWaiting`（即 `<leader>tw` 命令）：无等待 agent 场景下的通知表现。
8. 无参数调用 `:MuxGroveStop` / `:MuxGroveRemove` / `:MuxGroveDiff` 的报错形态；对不存在的 workspace ID 调用三者的实际反馈（临时拦截 `vim.notify` 捕获消息，事后恢复 `vim.notify`）。
9. 临时以 `adapter = "snacks"` 打开一次主选择器用于横向对比（不改动持久配置），观察列表/输入/预览三个窗口内容后关闭并核对清理。

### 2.4 安全边界与未执行项（未验证清单）

为避免对真实仓库和真实 tmux 会话产生不可逆副作用，以下操作**有意未执行真实确认**：

- 未输入真实分支名提交 `:MuxGroveNew`（未创建任何 git branch / worktree）；未确认任何模板 trust。
- 未执行任何真实的 `stop`、`remove` 确认（伪造 ID 的调用在预检阶段即失败，不会触及 tmux 会话）。两步 stop/remove 中真实存在 workspace 的交互确认流程未做端到端点击确认。
- 未执行真实的 `open`（会 `switch-client` 切换用户的 tmux 客户端焦点）与 `MuxGroveLast`（同样切换 tmux 客户端 pane）。因此前台 `open` 切换后的界面表现未做实测。
- 未在真实物理键盘上逐键敲击 `<Space>td`（原因见附录 A.1 关于 RPC 注键伪影的说明）；已核实映射本身存在且 `rhs` 指向正确命令，命令执行路径已单独实测。
- 跨 worktree 文件跳转 RPC（`edit_in_worktree`）和 `MuxGroveDiff <真实存在的其他 workspace_id>` 成功打开双 diff buffer 的界面排版未实测。

---

## 3. 问题总览（按优先级）

| 编号 | 级别 | 问题 | 归属位置 | 证据类型 |
| --- | --- | --- | --- | --- |
| UIX-01 | **P0** | `<Esc>` 取消 `vim.ui.select` 导致 dressing 全局 `select` 串行队列永久卡死，后续选择菜单全部静默不弹 | Space-Vim fzf-lua `'fzf-vim'`/`hide` profile + dressing 队列机制 | 实例实测（`<Esc>` 与 `<C-c>` 对照 + 队列内部状态）+ 源码 |
| UIX-02 | **P1** | 主选择器 fzf-lua 适配器过于简陋：无标题/header 提示/动作快捷键，伪动作与 worktree 混排 | `lua/muxgrove/picker.lua:34-43, 75-99, 147-168` | 实例实测 + 源码 |
| UIX-03 | **P1** | 主选择器对单个 worktree 只能前台 `open`，无后台打开/stop/remove/pin/diff 入口；切范围/刷新采用销毁重建整个 fzf 窗口导致查询与光标丢失 | `lua/muxgrove/picker.lua:192-245` | 实例实测（win/buf 句柄变更、查询清空）+ 源码 |
| UIX-04 | **P1** | 三套 UI 组件混用（fzf-lua 主列表、dressing `vim.ui.select`/`vim.ui.input`、Snacks notify），子菜单不跟随 `picker` 适配器设置；`DressingInput` 按一次 `<Esc>` 不关闭输入框 | `lua/muxgrove/init.lua:108, 158, 204, 234-254`；`picker.lua` | 实例实测 + 源码 |
| UIX-05 | **P1** | `stop`/`remove`/`diff` 默认回调为空函数且命令层不传回调，导致预检失败、参数 ID 错误时完全静默无提示 | `lua/muxgrove/init.lua:71, 122`、`lua/muxgrove/files.lua:132` | 实例实测（伪造 ID 三命令零通知）+ 源码 |
| UIX-06 | **P1** | `item_actions` 二级菜单中 `stop`/`pin` 成功后既不通知也不刷新列表（与 `remove` 不一致），动作项为裸英文文本且菜单缺 `diff` | `lua/muxgrove/picker.lua:295-325` | 源码核实 |
| UIX-07 | **P2** | `MuxGroveStop`/`Remove`/`Diff` 声明 `nargs = 1` 强制 `<id>`，无参执行直接报原生 `E471`，无交互选择工作区的回退路径 | `plugin/muxgrove.lua:67-83` | 实例实测 + 源码 |
| UIX-08 | **P2** | 新建流程两个入口行为不一致（是否问 start point、先后台还是前台 open），且均缺少模板（template）与任务 prompt（task）输入界面 | `plugin/muxgrove.lua:35-64` 对比 `picker.lua:273-293` | 实例实测首步输入框 + 源码 |
| UIX-09 | **P2** | `snacks` 适配器默认开启预览器但 item 无 `file`，预览窗显示 `error: Item has no file` 与内部 table dump；伪动作仍混在列表中 | `lua/muxgrove/picker.lua:125-145` | 实例实测预览窗逐行内容 |
| UIX-10 | **P3** | `Session:close()` 只设置内部标志，不关闭已打开的 fzf/snacks 窗口；`client.list` 并发默认共享 `tag = "muxgrove:list"` 导致并发不同范围请求互相丢弃回调 | `picker.lua:49-52`；`lua/muxgrove/client.lua:236-251` | 源码核实 + 实例并发回调丢弃实测 |

---

## 4. 详细发现与证据

### UIX-01（P0）`<Esc>` 取消选择列表 → dressing `select` 队列永久卡死

**现象与实测证据**

1. 基线检查：`vim.ui.select` 指向 `dressing/patch.lua`（dressing 接管），`dressing.select` 通过其默认后端列表落到 `fzf_lua` 后端。
2. **干净 `<Esc>` 测试**（测试前先复位队列为 `consuming=false, queue_len=0`）：
   - 执行 `vim.ui.select({ "opt1", "opt2" }, { prompt = "clean-esc-probe" }, cb)`，确认弹出 fzf 窗口（win `1072`，prompt 为 `clean-esc-probe> `）。
   - 仅发送一次正常 `<Esc>`（不调用任何 `nvim_win_close` / `:close`）。
   - 结果：浮窗关闭（`floats = 0`），模式回到 `n`，当前窗口回到原文件窗口（win `1000`）；**但回调 `cb` 从未执行（`probe_cb` 记录为 nil）**，只读检查 dressing 内部队列得到 `consuming = true`。
3. **队列积压证据**：在队列卡死状态下重复触发 `MuxGroveActions` / `vim.ui.select` 多次，读取 dressing 内部 `queue` 表得到 **`queue_len = 7`、`consuming = true`**，示例积压项 `opts.prompt` 均为 `"Select workspace for actions"`。这 7 个调用在用户侧表现为：按了快捷键，什么窗口都不弹，也没有任何报错提示。
4. **对照 `<C-c>` 测试**：同样复位队列后弹出选择框，按一次 `<C-c>`：
   - 回调正常执行（记录到 `{ called = true, chosen = "nil" }`）；
   - 队列恢复 `consuming = false, len = 0`；
   - `fzf` 类型 buffer 数量为 0（无残留后台 fzf buffer/job），浮窗数量为 0，模式回到 `n`。
5. **后端行为定位**：`require("fzf-lua.config").normalize_opts({}, "ui_select")` 返回的 `actions.esc` 为 `{ desc = "hide", fn = <function> }`。传入 `no_hide = true` 后再次 `normalize_opts({ no_hide = true }, "ui_select")`，`actions.esc` 为 **`nil`**（即恢复 fzf 原生 `<Esc>` abort）。

**代码根因**

1. Space-Vim `core/lua/fzflua_conf.lua` 使用 `'fzf-vim'` profile；`fzf-lua/lua/fzf-lua/profiles/fzf-vim.lua:49` 声明 `{ "default-prompt", "hide" }`，即默认加载 `hide` profile。
2. `fzf-lua/lua/fzf-lua/profiles/hide.lua` 的 `enrich(opts)`：当 `opts.no_resume` 或 `opts.no_hide` 为真时跳过（`return opts`）；否则给 buffer 绑定 `"t"`/`"n"` 模式下的 `<Esc>` 调用 `fzf.hide()` 并向通道发送 `\027`，同时设置 `opts.actions["esc"] = { fn = fzf.actions.dummy_abort, desc = "hide" }`。
3. `fzf-lua/lua/fzf-lua/providers/ui_select.lua:178-180` 只在 `ui_opts.kind == "codeaction"` 时自动设置 `opts.no_hide = true`；对 MuxGrove 这类普通 `kind`（如 `"muxgrove"` 或 nil）不设置，于是继承了 `hide` profile 的 `<Esc>` 行为，隐藏界面而不触发选择回调。
4. `dressing.nvim/lua/dressing/select/init.lua:42` 将 `select` 包装在 `util.make_queued_async_fn(3, ...)` 中（`dressing/util.lua:183-214`）：该队列是串行队列，`consume()` 只会在上一个请求的 `on_choice` 回调执行后才被下一次调度触发（`util.lua:200-208`）。`on_choice` 不被调用时，`consuming` 永久保持 `true`，队列中后续请求永远不被消费。

**影响面**

- 直接影响所有 MuxGrove 走 `vim.ui.select` 的界面：`MuxGroveActions` 第一步选工作区、`item_actions` 二级动作选择、`M.stop`/`M.remove` 的两步确认（`init.lua:108, 158`）、`pick_waiting`（`init.lua:204`）、`offer_trust`（`picker.lua`）。
- 同样影响宿主中其他所有调用 `vim.ui.select` 的插件（如 LSP 非 codeaction 类型选择、neo-tree 等），属于 Space-Vim 级别的严重可用性缺陷。

**修复建议**

- Space-Vim 侧立即可做：在 `core/lua/fzflua_conf.lua` 的 setup 表中增加 `no_hide = true`（全局关闭 hide profile，恢复所有 fzf 选择器的正常 abort），或最小范围增加 `ui_select = { no_hide = true }`。
- 验证用例：在干净实例中打开 `vim.ui.select` → 按 `<Esc>` → 再打开 `vim.ui.select`，确认第二次能立即弹出，且第一次的回调收到 `nil`。

---

### UIX-02（P1）fzf-lua 主选择器过于简陋，伪动作与 worktree 混排

**实测界面证据**

打开 `:MuxGrove` 后，fzf 窗口参数：

- `win 1051`、`buf 41`、`filetype = "fzf"`、宽度 `130`、高度 `18`（位于 166 列编辑器中央，另有 `fzflua_backdrop` 背景遮罩窗 `win 1050`）。
- 边框 title 字段为 `[["", "FzfLuaTitle"]]`（空字符串标题，窗口上框没有 MuxGrove 标题）。
- 未配置 `--header`，窗口内没有任何快捷键说明；也没有 preview 窗口。
- 候选共 `7/7` 行，其中**只有 1 行是 worktree**，另外 **6 行是伪动作项**：
  - `Switch to global search`
  - `+ New worktree...`
  - `+ Register current project`
  - `Return to previous location (last)`
  - `Show waiting agents`
  - `Refresh list`
- 伪动作行格式仅为 `"  " .. label`（两个前导空格），而 worktree 行格式为 `string.format("%s [%s] %s:%s  (%s)", pin, st, proj, branch, path)`（如 `[offline] muxgrove:main  (/Users/pittcat/Dev/lua/muxgrove)`）。两者视觉上都是普通文字行，没有分隔线、颜色区分或图标；fzf 默认自下而上的排布使这些功能行穿插显示在 worktree 上方区域。

**代码根因**

- `lua/muxgrove/picker.lua:34-43` `format_item`：纯文本拼接，长绝对路径全部展开显示，没有宽度截断或字段对齐。
- `lua/muxgrove/picker.lua:75-99` `build_entries`：无条件把 6 个 `_kind = "action"` 的伪动作表追加在 workspaces 后面，共用同一个候选数组。
- `lua/muxgrove/picker.lua:147-168` fzf-lua 分支：直接 `fzf.fzf_exec(lines, { prompt = ..., actions = { ["default"] = ... } })`。
  - 没有设置 `--header`、窗口 border `title`（fzf-lua `winopts.title`）、列分隔符/`--with-nth` 排版、颜色高亮或 previewer。
  - `actions` 里只绑了 `default`（回车），没有任何 `ctrl-*` 或 `alt-*` 动作键。

---

### UIX-03（P1）主选择器无法触发 worktree 动作；切范围/刷新销毁重开丢查询

**实测证据**

- 在主 fzf 选择器中输入 `Switch`，窗口过滤为 `1/7`，prompt 显示 `MuxGrove (project)> Switch`。
- 按 `<CR>` 执行 `Switch to global search` 后（实测采样）：
  - 旧窗口 `win 1051` / 旧 buffer `buf 41` 已不存在，弹出的是全新窗口 `win 1054` / 全新 buffer `buf 43`；
  - prompt 变为 `MuxGrove (global)> `，**`Switch` 查询词被清空**，光标回到默认首行。
- 注：测试初期 global 下显示 1 个 worktree 是当时已注册 store 的数据情况，不是 UI 漏显（后续独立 `client.list({ scope = "global" })` 确认可正确返回 2 个路径）。

**代码根因**

- `picker.lua:192-206` `Session:on_choice`：若选中 workspace 则只调用 `self:open_item(item, false)`（固定前台打开）；没有 `item_actions` 入口，也没有把 `item_actions` 暴露为选中项的快捷键或二级菜单。
- `picker.lua:247-271` `run_action("toggle_scope" | "refresh")`：直接调用 `self:refresh()`；`show_entries` 每次都重新调用 `fzf.fzf_exec` 开一个新窗口，没有缓存/保留当前查询词或 `reload(...)` 原地刷新机制。

---

### UIX-04（P1）三套 UI 框架混用；`DressingInput` 一次 `<Esc>` 不关闭

**实测证据**

1. 窗口/UI 来源基线：主选择器走 fzf-lua（`ft = "fzf"` 的终端 buffer）；`vim.ui.select` 由 dressing patch 接管并落回另一个 prompt 不同的 fzf `ui_select` 窗口（例如 `Select workspace for actions> `）；`vim.ui.input` 走 `DressingInput`（`filetype = "DressingInput"` 的 nofile buffer）；消息通知由 Snacks notifier 弹出。
2. `MuxGroveActions`（`init.lua:234-254`）内部硬编码调用 `vim.ui.select(ws, ...)`，不使用 `Session.ui_select` 也不使用 `picker` 配置的适配器（`M.actions` 没有 `Session` 实例的 `ui_select` 上下文）。
3. `DressingInput` 实测：`:MuxGroveNew` 打开的是 `relative = "win"`、`width = 40`、`height = 1`、`row = 2`、`col = 7`（当前窗口左上角小浮框）、title 为 ` New branch name ` 的输入框。
   - 在插入模式下按**一次** `<Esc>`：输入框**没有关闭**（`win 1056` 仍在浮窗列表里、仍然聚焦），模式仅从 `i` 变为 `n`。
   - 必须在普通模式下再按一次 `<Esc>`（或关闭该窗口）才真正取消回调。

**代码根因**

- `lua/muxgrove/init.lua:204, 247` 与 `picker.lua` `item_actions`/`offer_trust`/`prompt_new` 均直接调用 `vim.ui.select` / `vim.ui.input`（dressing 已全局替换它们），未与 `Session` 的 `ui_select` 统一或提供配置项。
- 输入框体验属于 dressing 的默认输入框映射行为（插入模式 `<Esc>` 退回普通模式），但 muxgrove 没有提供自定义输入窗口或明确的取消提示文案（如 `"New branch name (<C-c>/Esc twice to cancel)"`）。

---

### UIX-05（P1）`stop` / `remove` / `diff` 命令层静默吞错，零反馈

**实测证据**

临时在脚本内包装 `vim.notify` 捕获所有通知（结束后恢复原函数），执行：

1. `pcall(vim.cmd, "MuxGroveStop __no_such_workspace_id__")` 与 `MuxGroveRemove __no_such_workspace_id__`，随后 `vim.wait(2000)`：
   - `stop_ok = true`（无 Lua/Vim 异常抛出）、`rem_ok = true`；
   - `notifications` 为 **`[]`**（没有任何成功、失败或警告通知）。
2. 执行 `MuxGroveDiff __no_such_workspace_id__`：
   - `diff_ok = true`（无异常抛出）；
   - 同样**没有任何通知或新窗口**。

**代码根因**

- `lua/muxgrove/init.lua:69-71`（`M.stop`）：`cb = cb or function() end`。
- `lua/muxgrove/init.lua:120-122`（`M.remove`）：`cb = cb or function() end`。
- `lua/muxgrove/files.lua:130-132`（`M.diff_with_worktree`）：`cb = cb or function() end`。
  - `files.lua:144-151` 当 `client.request` 返回 `err` 时仅调用 `cb(err, nil)`；当目标文件不存在或 symlink 不安全时返回 `cb(nil, { diff_opened = false, reason = ... })` —— 两者遇到默认空回调都直接丢弃。
- `plugin/muxgrove.lua:67-83` 注册命令时调用 `require("muxgrove").stop({ workspace_id = args.args })`、`remove(...)`、`diff_worktree(...)` 均**不传第三个/第二个回调参数**，因此全部落到默认空回调。
- 对比：`M.open`（`init.lua:33-37`）、`M.create`（`init.lua:42-46`）、`M.last`（`init.lua:51-55`）都有默认的 `notify(... failed ...)` 错误提示回调——同模块内接口设计不一致。

**影响**

- 真实用户预检失败场景（worktree 有未提交改动、被锁定、存在活跃客户端、跨 socket 绑定不可验证、文件不存在、路径不在同一 worktree 等）全部表现为“按了命令，屏幕完全没反应”。
- `M.stop` 完成两步确认后的成功回调同样走默认 `cb(cerr, cres)`，默认情况下连成功停止也没有确认消息。

---

### UIX-06（P1）`item_actions` 二级菜单反馈不一致、缺 `diff` 与可读性

**代码位置**：`lua/muxgrove/picker.lua:295-325`

- 动作数组固定为 `{ "open", "open background", "pin", "stop", "remove", "cancel" }`：纯英文单词、无图标、无快捷键标注；prompt 仅为 `"Action for " .. (item.branch or item.workspace_id)`（两个项目同名 branch 时只有 `main` 字样无法区分）。
- **`stop` 分支（`picker.lua:310-313`）**：`self.api.stop({ workspace_id = item.workspace_id }, function(err) if err then self.notify("stop failed: ...", ERROR) end end)` —— 只在失败时通知；**成功后既无通知也不调用 `self:refresh()`**。
- **`pin` 分支（`picker.lua:305-309`）**：`client.request({ "pin", ... }, function(err) if err then ... end end)` —— 同样静默成功、不刷新。
- **`remove` 分支（`picker.lua:314-322`）**：成功或取消后调用 `self:refresh()` 或通知 `remove cancelled` —— 行为与上两者不一致。
- 二级菜单没有 `diff` 选项（尽管插件已提供 `diff_worktree` 能力）。

---

### UIX-07（P2）无参子命令直接报 `E471`，无交互选择器回退

**实测结果**

- `pcall(vim.cmd, "MuxGroveStop")` → `ok = false`，错误 `Vim:E471: Argument required: MuxGroveStop`
- `pcall(vim.cmd, "MuxGroveRemove")` → `ok = false`，`E471: Argument required: MuxGroveRemove`
- `pcall(vim.cmd, "MuxGroveDiff")` → `ok = false`，`E471: Argument required: MuxGroveDiff`

**代码位置**

- `plugin/muxgrove.lua:67-83`：三个命令均为 `{ nargs = 1 }`，且 handler 内只判断 `if args.args ~= "" then ... end`（该判断在 `nargs = 1` 下永不走到空串分支）。
- `lua/muxgrove/init.lua:73-76, 124-127`：`M.stop`/`M.remove` 内部当 `workspace_id` 为空时只回调 `{ code = "invalid_input", ... }` 错误，而不是像注释里写的“Resolve from CLI list current item or ask picker”那样真正去弹 picker。注释与实现不符。

---

### UIX-08（P2）新建流程两个入口不一致，缺模板与任务字段

**代码对比**

| 入口 | 位置 | 询问字段 | 创建参数 | 创建后行为 |
| --- | --- | --- | --- | --- |
| `:MuxGroveNew` / `<leader>tc` | `plugin/muxgrove.lua:35-64` `create_and_open` | 仅 `New branch name:`（无则 `vim.ui.input` 问一次） | `mg.create({ branch = branch })`（不传 `start`、`background`） | 直接 `mg.open({ workspace_id = ... })`（前台打开） |
| 主选择器伪动作 `+ New worktree...` | `picker.lua:273-293` `Session:prompt_new` | 先 `New branch name:`，再 `Start point (optional):` 两步输入 | `api.create({ branch = branch, start = start, background = true })` | `self:refresh()` 后再 `self:open_item(..., false)`（又切回前台） |

- 两处都没有让用户选择 `template`（内置 `minimal`/`claude`/`codex`/`multi-agent` 或自定义 TOML 模板）和 `task`（初始任务正文）的输入步骤，而这两者恰是 MuxGrove 产品契约中的核心能力（见仓库 `CLAUDE.md` 与 `README.md`）。

---

### UIX-09（P2）`snacks` 适配器预览窗报错并打印内部 table

**实测窗口布局（临时 `adapter = "snacks"`）**

- 打开速度快：从 `picker.open` 到 `snacks_picker_input` 窗口出现约 `131 ms`；列表正序显示，worktree 与 6 个动作行自上而下排列。
- 同时出现 3 个窗口：
  - `snacks_picker_input`（宽 `64`、高 `1`，`col = 1`、`row = 1`）；
  - `snacks_picker_list`（宽 `64`、高 `20`）；
  - `snacks_picker_preview`（宽 `64`、高 `22`）。
- **预览窗口（`win 1087`）前几行原文**：
  ```text
  error: Item has no `file`

  {
    entry = <1>{
      _kind = "workspace",
      ...
      workspace_id = "58ca8145-61b0-4b93-807a-e22064948878"
    },
    ...
    text = "  [offline] muxgrove:main  (/Users/pittcat/Dev/lua/muxgrove)"
  ```
  预览器因 item 缺少 `file` 字段而显示错误，并把内部 table（含 `project_id`、`workspace_id`、git 元数据等）完整 dump 在右半屏，既难看又泄露内部结构，对选择 worktree 毫无帮助。

**代码位置**：`lua/muxgrove/picker.lua:128-144` 调用 `snacks_p.pick({ items = sitems, title = title, format = ..., confirm = ... })` —— 未关闭预览（如 `preview = "none"` 或未传 `file` 时显式关闭 preview layout），也未自定义格式化高亮字段。

---

### UIX-10（P3）窗口句柄未保存导致 `close` 无效；并发 `client.list` tag 冲突丢弃回调

1. **句柄未保存（源码核实）**
   - `picker.lua:49-52` `Session:close` 只做 `self.closed = true; self.gen = self.gen + 1`，仅让后续异步回调失效。
   - fzf-lua 分支（`picker.lua:157`）的 `fzf.fzf_exec` 返回值与 snacks 分支（`picker.lua:133`）的 `snacks_p.pick` 返回值均未被赋给 `self.picker` / 句柄变量。因此当 picker 窗口已经打开时调用 `session:close()` 不会把窗口关掉（在 `open_item` 成功后调 `self:close()` 主要依赖 fzf 自身 `default` 动作先关窗的机制，属于隐式依赖）。

2. **并发 `client.list` 默认 tag 冲突（实测验证）**
   - `client.lua:250` `M.list` 使用 `{ tag = opts.tag or "muxgrove:list", ... }`，经 `default_gate` 代次去重：后发起的同 tag 请求会让先前请求的结果被静默丢弃（`client.lua:148-150`）。
   - 实测同时并发调用两次 `client.list`（一次 `scope="project"`、一次 `scope="global"`，均不传自定义 `tag`）：第二个请求正常返回 2 个 workspace，第一个请求的回调**始终没有执行**（直到 4 秒等待超时）。
   - 插件内部 `Session:refresh` 已显式传 `tag = "muxgrove:picker"` 规避了同 session 冲突，但外部 Lua API 调用者并发查询两个 scope 时容易踩坑。建议在 `M.list` 内部自动附带 scope 区分 tag，或文档注明需调用方传唯一 `tag`。

---

## 5. 非本插件缺陷的测试伪影与已排除项（避免误判）

为保证后续修复者不误改正确的代码，特将测试过程中出现、但经核实属于测试注入方式伪影的现象单独列出：

1. **RPC `nvim_input("<Space>td")` / `nvim_feedkeys(" td", ...)` 未触发 `<leader>td` 映射**
   - 原因：which-key v3 给 `<Space>` 绑定了 `which-key-trigger` Lua 回调映射，从 RPC 上下文批量注键时 `<Space>` 回调先消费 `<Space>`，后续字符流在回调重读输入机制中被吞/截断。而仅按 `<Space>t`（前缀）可正常弹出 which-key 面板。
   - 已核实 `<leader>td` 等 6 个 `<leader>t*` 全局映射均真实存在，`rhs` 分别为 `<Cmd>MuxGrove...<CR>`（普通 `<Cmd>` 字符串），直接执行对应命令可用，因此**不认定 `<leader>t*` 映射本身损坏**。后续自动化测试用户真实键盘映射建议使用受管 PTY 终端原始输入（`agent_tty` 或 PTY sandbox 的 terminal `input`），避免用 `nvim_input` 走 RPC 注 `<leader>`。
2. **`:execute "normal \<Space>td"` 与 `vim.cmd.normal({ args = { " td" } })` 未触发**
   - Vim `:normal` 解析器会裁掉命令名后的前导空白，导致前导空格丢失。属于 `:normal` 语义特性，非插件问题。
3. **脚本同步阻塞采样时看到 fzf 窗口 `mode = "nt"`**
   - 原因：fzf-lua 在 `TermOpen`/调度回调里安排的进入终端插入模式（`t`）尚未在 `exec_lua` 同步 `vim.wait` 内执行完。待 `exec_lua` 返回主循环后再测，`mode` 正常为 `"t"`，键入过滤词可正常进入搜索框（实测 `0/1` 过滤生效）。**不认定为终端模式无法输入的问题。**
4. **which-key `<Esc>` 后短暂残留 1 个浮窗**
   - 下一次检查时浮窗已自行关闭（`floats = []`），属于弹出层延迟关闭的中间采样。

---

## 6. 测试后环境核对与副作用记录

### 6.1 目标实例现场核对（测试结束时）

- 所有测试打开的浮窗已全部关闭（最终核对 `closed_floats = []`，当前窗口为原窗口 `win 1000`、buffer 为 `task.md`，普通模式 `mode = "n"`）。
- `task.md` 内容未改动（`modified = false`，首行文本与初始一致）。
- `vim.notify` 已恢复为原始函数（每次测试均临时包装并还原）。
- 隐藏/残留的 `fzf` 类型 buffer 数量为 `0`。
- `dressing.select` 队列已恢复干净状态（`consuming = false`、`queue_len = 0`），不会影响用户后续正常使用菜单。
- 测试中使用的临时全局变量（`_G.__esc_probe_done`、`_G.__ctrlc_probe_done`）已置 `nil` 清理。

### 6.2 本地 MuxGrove store 的一次被动变更（需维护者知悉）

- 在诊断 `list` 输出时，曾在 Bash 的默认工作目录 `/Users/pittcat/.space-vim` 下直接执行了一次 `muxgrove list --scope project --json --socket /private/tmp/tmux-501/default`。
- MuxGrove CLI 的 `list` 命令在仓库目录下执行时**会自动将当前 git 项目注册到本地 store**：观察到 `.space-vim` 记录的 `created_at` 与该次命令执行时间完全吻合。
- 被自动注册的记录：
  - `project_id`: `7b16865a-4262-4c71-931e-1851299d1b09`
  - `common_dir` / `path`: `/Users/pittcat/.space-vim` / `branch: main`
- 除此之外未对 store 做其他写入（未新建 worktree、未 pin、未创建会话绑定）。如不希望 store 保留 `.space-vim` 这条被动注册记录，可由维护者决定清理方式。

---

## 7. 建议修复方案与验收标准

### 7.1 第一阶段（紧急止血：P0 配置层修复，Space-Vim 侧）

1. 修改 Space-Vim `core/lua/fzflua_conf.lua`，在 `setup` 顶层加 `no_hide = true`（若希望保留其他普通搜索选择器的 `hide` 行为，则最小范围只加 `ui_select = { no_hide = true }` 以保证所有 `vim.ui.select` 弹窗 `<Esc>` 走正常 abort）。
2. 同步更新 Space-Vim `update_log.md`。
3. 验收用例：
   - 在实例中打开一个 `vim.ui.select` → 按 `<Esc>` → 确认 `on_choice` 收到 `nil`；
   - 紧接着再打开一个 `vim.ui.select` → 确认窗口立即弹出，队列 `consuming` 在关闭后回到 `false`；
   - 重复对 `MuxGroveActions` 执行“打开 → `<Esc>` → 再打开 → 选一个安全菜单（`<C-c>` 退出）”验证不会卡死。

### 7.2 第二阶段（MuxGrove Lua 插件 UI 改进，本仓库内修复）

按优先级建议拆分为以下工作单元：

- **U1（静默吞错与参数回退，对应 UIX-05、UIX-07、UIX-06）**
  - 为 `M.stop`、`M.remove`、`diff_with_worktree` 提供与 `M.open`/`M.create` 一致的默认 `notify` 回调（错误用 `ERROR`，取消用 `INFO`，成功给出明确动作完成消息）。
  - `plugin/muxgrove.lua` 中 `MuxGroveStop`/`MuxGroveRemove`/`MuxGroveDiff` 的 `nargs` 改为 `"?"`：有 `<id>` 时直接执行；无 `<id>` 时弹出当前 scope 的 workspace 选择器（复用 `client.list` + 统一的选择器封装）后再执行对应操作。
  - `item_actions` 增加 `diff` 项；统一 `open`/`open background`/`pin`/`stop`/`remove` 完成后的通知与 `refresh()` 策略（避免选择器已关闭时调用不存在的 `self:refresh` 开新窗口——注意区分“来自选择器的 action”与“独立 `MuxGroveActions` 命令”的刷新上下文）。

- **U2（选择器 UI 统一与 fzf-lua 适配器增强，对应 UIX-02、UIX-03、UIX-04）**
  - 在 `M.actions`、`M.pick_waiting`、确认提示中复用统一的选择器入口（支持显式 `opts.ui_select` 透传：目前 `M.stop` 内传给 `api.stop` 的调用没有透传 `opts.ui_select`，`init.lua:100` 已支持 `opts.ui_select`，但 `item_actions` 调用 `self.api.stop` 时没传），并将自定义 `picker` 适配器选项贯通到 `M.actions` 与 `item_actions`。
  - fzf-lua 主选择器：
    - 使用 `--with-nth` 或格式化 tab 分隔字段对齐显示列（状态图标/颜色、分支、项目名、缩短后的路径），窗口设置明确 `winopts.title = "MuxGrove (<scope>)"` 与 header 按键说明。
    - 增加 `ctrl-*`/`alt-*` 动作快捷键（避免绑定普通字母如 `b`/`r` 导致用户无法输入搜索词）：建议 `ctrl-b` 后台打开、`ctrl-s` 停止、`ctrl-d` 移除、`ctrl-r` 刷新、`ctrl-x` 切换 scope、`ctrl-o`/`enter` 前台打开；对 worktree 与动作入口分组或在动作项前加醒目前缀。
    - 切换 scope/刷新使用 `fzf-lua` 的 `reload` 或保存并恢复 query 的方式，避免销毁重开导致光标与过滤词丢失。
  - 明确统一输入提示框行为：若继续使用 dressing 默认输入框，在 prompt 文案中写明取消方式；或基于 fzf/builtin 提供一致输入体验。

- **U3（新建流程一致性与模板/任务支持、snacks 适配器修复，对应 UIX-08、UIX-09、UIX-10）**
  - 统一 `MuxGroveNew` 与选择器内 `New worktree` 的创建逻辑（共用同一个 `prompt_create(opts)` 函数），增加可选择的步骤：
    1. 分支名（支持留空说明默认行为）；
    2. 起点（默认 HEAD/主分支，可空跳过）；
    3. 模板选择（列出内置模板 `minimal`/`claude`/`codex`/`multi-agent` + 已信任自定义模板）；
    4. 可选任务正文输入（支持留空直接打开）。
    并为新建流程明确默认打开策略（例如创建后前台打开，或提供开关）。
  - `snacks` 适配器：关闭默认预览或提供基于 `path` 的 `preview` 内容格式（如 `preview = "none"` 或自定义 `snacks_picker` format/preview 函数），移除 `error: Item has no file` 与内部 table dump；使用 snacks 的 highlight 分段格式化 `[status]`、`branch`、`path`。
  - `Session` 保存已打开的 picker 句柄（`self.picker` / `self.close_fn`），让 `close()` 能真正关闭窗口；`client.list` 默认 tag 附带 `scope`（如 `"muxgrove:list:" .. tostring(opts.scope)`）避免不同 scope 并发互相取消。

### 7.3 验证建议

- 每个 UI 流程均在隔离 Neovim + 隔离 tmux socket + 临时 git 仓库（遵守本仓库 `CLAUDE.md` 的 tmux 隔离与真实 socket 禁触规则）中做端到端测试。
- 重点覆盖以下交互序列：
  1. 任意 `vim.ui.select` 按 `<Esc>` 取消后，下一个 `vim.ui.select` 立即弹出；
  2. 主选择器中对选中 worktree 执行后台打开/停止/移除/置顶/diff 均可达，取消时零副作用；
  3. 停止/移除预检失败与目标文件不存在时都有明确错误消息，不静默；
  4. `:MuxGroveStop` 不带参数自动进入 workspace 选择器，取消选择器后队列不卡死；
  5. 新建流程两个入口行为一致，能选择模板与输入任务；
  6. 切换 scope / 刷新后保留搜索词或提供明确反馈，且不残留隐藏 fzf buffer。
