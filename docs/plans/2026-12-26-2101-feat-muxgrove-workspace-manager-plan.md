---
title: "MuxGrove Workspace Manager - Plan"
type: feat
date: 2026-12-26
deepened: 2026-12-26
artifact_contract: ce-unified-plan/v1
product_contract_source: ce-plan-bootstrap
execution: code
---

# MuxGrove Workspace Manager - Plan

## Goal Capsule

- **Objective** 开发者能从任意项目找到正在做的任务，进入对应编辑器和 Agent 对话，处理完再回到原来的工作位置。
- **Means** 单仓库交付独立 Go CLI、tmux Popup 与 Neovim 插件，参考 workmux 的行为，见 KTD1–KTD3。
- **Authority** 产品行为以 R 条款为准，技术取舍以 KTD 为准。仓库 tmux 安全规则适用于全部入口、测试和清理。上游源码仅供参考。
- **Execution profile** 一个 PR，按 U1–U12 的依赖分批验收。先贯通两个同名项目的创建、后台启动、跳转与返回，再扩展模板和 Agent。维护者负责合并、签发版本和发布。
- **Stop conditions** 无法证明操作对象归属、无法隔离测试 server 或可能丢失用户数据时停止相应操作，保留现场并报告下一步。真实 Agent 验证缺少凭据时单列未验证项。

---

## Product Contract

### Summary

MuxGrove 将本机项目、Worktree 和 tmux 工作环境放进同一份可搜索列表。用户选中任务即可复用或重建环境，也能用模板同时启动 Neovim 和 Claude Code 或 Codex。

### Problem Frame

当前插件将仓库目录名和分支名拼成窗口名。从子 Worktree 发起查询时，目录名变了，同一个仓库可能被识别为另一个项目。手动改名、不同仓库同名分支和 tmux 重启也会使关联失效。用户不得不先修复窗口，再寻找编辑位置和对话。

### Key Decisions

- **一个 Worktree 一个 Session**。Governs R3, R4. (session-settled: user-directed — chosen over one session per project: each task needs its own windows and agents)
- **三个入口共享行为**。Governs R1, R10, R11. (session-settled: user-directed — chosen over editor-only controls: switching must work from a terminal too)
- **任务和对话连续性**。Governs R7, R8. (session-settled: user-directed — chosen over launch-only support: users need to find waiting agents and resume their work)

### Requirements

**项目与导航**

- R1. CLI、Popup、Neovim 均可从当前项目切换到全局搜索。未启动 Agent 的仓库、主工作树以及离线工作树都可见。
- R2. 支持手动注册和扫描指定根目录，按项目别名、分组、分支和路径搜索。允许收藏、查看最近访问及归档已停止的任务。
- R3. 一棵工作树在选定 server 上至多对应一个受管 Session。重复打开复用运行中的窗口与进程，离线时按已选模板重建。
- R4. 前台打开只切换发起操作的客户端，后台创建保持原焦点。返回操作恢复该客户端之前的位置，原 Pane 不存在时退到仍在的窗口或 Session。

**创建与生命周期**

- R5. 支持基于选定起点创建新分支、检出已有本地分支、打开外部创建的工作树。已检出的分支提供跳转。创建失败显示已完成阶段、残留路径和可行的恢复动作。
- R6. 支持全局和项目默认模板、创建时覆盖、预览及多窗口分屏。内置 minimal、claude、codex、multi-agent。初始化支持明确列出的复制、软链接、环境变量和生命周期 Hooks。
- R7. 用户可选择 Agent Pane 并传入一次性任务。支持 Claude Code 和 Codex，能按项目或全局查看状态、筛选等待输入的任务并直接聚焦。
- R8. 重开时区分复用进程、恢复已记录的对话和启动新对话。缺失或失效的会话标识必须提示，禁止静默续接另一段对话。
- R9. 离开保留进程，停止保留代码和对话索引，归档仅改变可见性。移除工作树前展示影响并确认，保留分支。禁止删除主工作树、锁定项和有本地改动的工作树。

**交互与交付**

- R10. CLI 提供稳定的机器输出和非交互操作。TUI 与 Popup 支持搜索、创建、预览、打开、停止、移除、刷新、返回及等待列表。
- R11. Neovim 支持异步选择器、当前文件跨工作树定位、只读差异对比、Agent 状态栏和通知。缺少第三方选择器时仍可用。
- R12. 在 macOS 与 Linux 上可分别安装 CLI 和插件。提供诊断、Shell 补全、中英文文档和可复现的隔离测试。普通工作流无需登录 Agent。
- R13. 后续增量支持显式合并、清理候选和按工作树分配开发端口及环境变量，均由用户启用。

### Key Flows

- F1. 从子目录打开当前项目列表，切换全局搜索，选中同名项目中的目标路径，进入任务，处理后返回。Covers R1–R4.
- F2. 选择起点和模板，预览文件、脚本与目标 Pane，填写任务，后台创建，收到等待提示后跳入正确 Pane。Covers R4–R7.
- F3. 停止后重开，展示可恢复的对话，明确选定后恢复。移除时重新检查 Git 和进程状态。Covers R8–R9.

### Acceptance Examples

- AE1. 两个名为 api 的仓库都有 fix/auth。在 A 的子工作树里选择 B 后，B 的编辑器成为目标，返回仍定位 A 的原 Pane。Covers R1–R4.
- AE2. 后台创建时预检通过，首个 Agent 收到任务后第二个 Pane 在运行时退出。用户能看到故障位置，修复后重试不会重建分支或向已启动的 Agent 重发任务。Covers R5–R7.
- AE3. 同一工作树的两个 Agent 只有一个记录了对话 ID。重启后仅该 Pane 可精确恢复，另一个等待用户选择。Covers R8.
- AE4. 确认框打开后有新文件写入，移除被拒绝，文件与会话均保留。Covers R9.

### Scope Boundaries

- 全新接口，不提供旧命令、配置、Rockspec 或共享 Session 的迁移层。保留用户现有仓库、窗口及配置文件，不自动接管。
- 聚焦本地 Git 与 tmux。排除其他复用器、远程主机、容器、JJ、Web UI、内置推理及自动批准 Agent 权限。
- 暂无常驻服务。仅在事件写入和按需读取不能满足实测刷新需求时重新评估。禁止自动清空目录或以终端文字猜测授权状态。

#### Deferred to Follow-Up Work

R13 属于 P2，不阻塞本次交付。合并仅在明确选择目标并完成预检后发起，冲突交给用户处理。清理只列候选并复用 R9。端口方案需先验证并行占用、释放及崩溃回收，再引入分配记录。

---

## Planning Contract

### Key Technical Decisions

- KTD1. **Go 直接调用 Git 与 tmux**。同一仓库的 Go 应用层负责工作流，Bubble Tea TUI 直接调用它，Lua 经异步子进程使用 JSON。构建和运行均无需 workmux。对应 R1, R10, R11. (session-settled: user-directed — chosen over a required workmux backend: own the selected behavior in Go)
- KTD2. **稳定身份**。Git 公共目录的规范绝对路径定位项目，工作树管理目录与规范工作树路径共同校验实例。SQLite 分配持久 ID。分支名、显示名、目录简称只参与搜索。移动后仅在管理记录可核实时更新路径，路径复用或身份冲突标为待确认。使用 [Git 的 NUL 分隔 porcelain 格式](https://git-scm.com/docs/git-worktree)保留主树顺序、detached、bare、locked、prunable。
- KTD3. **显式 tmux 目标**。见 R3, R4 和 [tmux 手册](https://man.openbsd.org/tmux.1)。先解析显式 `--socket`，其次解析调用端已知的 socket，独立终端无上下文时使用用户私有路径。所有 tmux 调用显式传 `-S`，启动前移除继承的 `TMUX`、`TMUX_TMPDIR`。以 Session 用户选项记录 workspace ID 和运行代次，精确校验 socket、Session ID、代次和路径。创建直接取得稳定 ID，禁止名称前缀和索引推断。客户端不明确时只准备环境并返回可选目标。 (session-settled: user-directed — chosen over shared window naming: independent sessions must survive renames)
- KTD4. **数据归属**。Git 决定工作树是否存在，tmux 决定当前进程和布局，Agent 事件提供对话证据。SQLite 使用纯 Go 驱动 modernc.org/sqlite 保存下表信息。短事务、唯一约束、有限 busy 等待，外部命令期间不持有写事务。数据库丢失可重新发现 Git 和受管 Session，但不承诺恢复收藏或对话。
- KTD5. **并发与失败**。按项目和目标工作树固定顺序获取本机文件锁。创建前记录操作 ID、目标及阶段，先复查真实资源再推进。进程中断后重读外部状态。仅清理本次创建且归属可证的空资源，保留工作树与用户内容。焦点切换单独报告。对不确定是否已投递的任务标为待核实，禁止自动重放。
- KTD6. **可信配置**。统一使用 TOML，优先级为内置、用户、可信项目、显式选择。命名模板整份覆盖，避免隐式合并两套启动命令。配置预览纯解析。项目配置按路径和内容摘要授权，变化后重新确认。Git、tmux、Agent 使用参数数组，只有显式受信任的 Hook 可启动脚本。拒绝越界目标、覆盖现有文件和经软链接逃逸。任务正文不写入日志、数据库或持久模板。
- KTD7. **事件与恢复**。按 socket、workspace、运行代次、Pane 角色和 Provider 关联事件。通过 [Claude Code Hooks](https://code.claude.com/docs/en/hooks) 与 [Codex Hooks](https://developers.openai.com/codex/hooks/) 分别验证事件字段。只接受能匹配当前绑定的事件，重复事件去重、旧代次隔离。缺少可靠顺序时重新核实或显示 unknown。每个 Pane 单独保存会话 ID。对应 R7, R8. (session-settled: user-directed — chosen over launch-only support: preserve task context across restarts)
- KTD8. **移除分两步**。先校验主树、锁、已跟踪修改、未跟踪和忽略文件、关联 Pane 及客户端。活动环境先显式停止，再重新确认移除。执行前重查身份和状态，使用 Git 普通移除语义，拒绝强制删除和递归兜底。Git 拒绝时保留记录和路径。工作树被外部移除时只报告失联。

### System-Wide Impact

- 三个入口共用预检、配置授权和错误返回。Hook 事件仅更新状态，不能凭事件载荷授权、删除或切换客户端。
- 多 server 共享工作树文件。移除前核查所有绑定，运行中或不可核实时阻止移除并列出待核实的环境。正常停止时撤销活动绑定。server 重启后，核对新代次和全部受管 Session 再清理旧绑定。永久失联时提供明确标注影响的手动解绑，保留对话索引，不对失联 server 发关闭指令。
- 选择器打开或编辑器活跃时异步刷新，关闭后取消刷新。无后台进程时不承诺系统级推送。

### High-Level Technical Design

**组件关系**

```mermaid
flowchart TB
  N[Neovim] -->|JSON v1| C[Go CLI]
  P[tmux Popup] --> T[Bubble Tea]
  T --> A[Workspace service]
  C --> A
  A --> G[Git]
  A --> M[tmux socket]
  A --> D[(SQLite)]
  A --> L[Template and Provider]
  L --> M
  H[Agent hooks] -->|event| C
```

**创建协议**

```mermaid
sequenceDiagram
  participant UI
  participant Core
  participant Git
  participant Mux
  UI->>Core: project ID, branch, template, task target
  Core->>Core: trust, preflight, lock, recheck
  Core->>Git: resolve or create worktree
  Git-->>Core: registration and path
  Core->>Core: provision files and hooks
  Core->>Mux: detached session and panes
  Mux-->>Core: runtime IDs
  Core->>Core: persist binding then dispatch task
  opt foreground
    Core->>Mux: focus requesting client
  end
  Core-->>UI: workspace, phase, focus result
```

**工作树与运行环境**

```mermaid
stateDiagram-v2
  [*] --> Offline: discovered
  Offline --> Starting: open
  Starting --> Running: verified
  Starting --> Partial: failed after creation
  Partial --> Starting: repair
  Running --> Offline: stop or server lost
  Offline --> Archived: archive
  Archived --> Offline: restore
  Offline --> Removed: verified remove
  Removed --> [*]
```

**打开时的决策**

```mermaid
flowchart TB
  A{Unique workspace?} -->|No| B[Choose by path]
  A -->|Yes| C{Binding verified?}
  C -->|Conflict| D[Report conflict]
  C -->|Yes| E[Reuse live session]
  C -->|Absent| F{Trusted template?}
  F -->|No| G[Review or minimal]
  F -->|Yes| H[Restore layout]
  H --> I{Exact conversation available?}
  I -->|Yes| J[Offer exact resume]
  I -->|No| K[Offer new conversation]
```

**列表数据流**　注册项目 → 每仓库一次 Git 清单 → 每个 socket 批量读取 Session 与 Pane → 按身份合并事件与收藏 → 当前范围过滤并排序。变更统计与 Diff 按需加载，失败项目单独标记，不以空列表覆盖历史。

**命令与模式**　以下是接口约定，具体参数拼写在 U1 固定。

| 命令族 | 输入 | 返回与限制 |
|---|---|---|
| project | add、scan、list、alias、group | 项目 ID、路径及不可用原因 |
| list、status | 当前项目、全局、等待、归档 | 工作树 ID、路径、分支、运行和 Agent 状态 |
| new、open | 项目、起点、模板、任务、后台模式 | 工作树与焦点结果分别返回 |
| last、focus | 客户端、工作树或 Pane 角色 | 实际命中的目标 |
| stop、remove | 目标 ID、预检结果、确认 | 状态变化后要求重新预检 |
| pin、archive、restore | 工作树 ID | 更新个人元数据 |
| template、agent | 预览、事件、恢复 | 返回能力与可选动作 |
| pick、doctor、completion | 范围、环境或 shell | 交互列表、诊断或补全 |

JSON v1 的 stdout 只含一个文档，包括版本、结果、警告、错误码、失败阶段及可重试动作。日志走 stderr。退出码区分成功、无效输入、冲突、依赖缺失、部分成功。机器模式不读交互确认，缺少确认返回预检信息。选择器保存 ID，禁止反解析显示行。

**持久化边界**

| 记录 | 唯一标识 | 保存内容 |
|---|---|---|
| projects | project_id，公共目录唯一 | 别名、分组、根目录、默认模板 |
| workspaces | workspace_id，项目内活动路径唯一 | Git 管理目录、模板、收藏、归档 |
| bindings | workspace_id + socket | 运行代次、Session ID、Pane 角色映射 |
| visits | socket + 客户端实例 + 序号 | 成功跳转的位置和时间 |
| conversations | workspace_id + socket + provider + role | 对话 ID、事件时间、状态、代次 |
| operations | operation_id | 阶段、目标、投递标记、错误类别 |

**模板结构**　模板名 → 有序窗口 → 有唯一角色的 Pane → 分屏目标、方向、比例、工作目录、命令或 Provider。每个分屏目标必须先存在。聚焦角色只能有一个。初始化清单独立于布局，重开默认只恢复布局。

### Sources and Research

以 [workmux v0.1.290 固定提交](https://github.com/raine/workmux/tree/ed6f3ac961a3ffb132f547fbc3e72603a8322250) 为基准。表中路径相对该上游版本。独立编写 Go 实现，若移植代码或测试内容，按 [上游 MIT 声明](https://github.com/raine/workmux/blob/ed6f3ac961a3ffb132f547fbc3e72603a8322250/LICENSE) 保留版权与许可。

| 上游源码或测试 | 可借鉴行为 | MuxGrove 取舍 |
|---|---|---|
| `src/git/worktree.rs` | 保留主工作树身份 | KTD2 增加跨仓库校验 |
| `src/workflow/setup.rs`、`src/workflow/file_ops.rs` | 文件、Hook、布局分阶段 | KTD5–KTD6 明确重试边界 |
| `src/multiplexer/tmux.rs`、`tests/test_pane_base_index.py` | 获取 Pane ID 与所有权 | KTD3 只实现 tmux |
| `tests/test_popup_navigation.py`、`tests/test_session_navigation.py` | Popup 上下文和切换失败 | U3、U9 保留已创建的环境 |
| `src/agent_setup/claude.rs`、`src/agent_setup/codex.rs` | 分别接入事件 | U8 按能力降级 |
| `src/workflow/resurrect.rs`、`tests/test_resurrect_session.py` | 有 ID 时精确恢复，缺失时可续最近对话 | R8 要求显式选择，避免串任务 |

现仓库 `lua/worktree-tmux/git.lua`、`tmux.lua` 和 `core.lua` 分别提供目录名漂移、名称匹配和重复查询的回归场景。旧版 `plugin/worktree-tmux.lua` 与 `spec/worktree-tmux/config_spec.lua` 仅用于核对替换范围。

### Output Structure

```text
cmd/muxgrove/            CLI 入口
internal/
  app/ cli/              业务操作及输出协议
  git/ tmux/ store/      外部系统与本地状态
  template/ agent/       布局、初始化、事件
  tui/                   终端和 Popup 共用界面
lua/muxgrove/ plugin/    Neovim 客户端
templates/ integrations/ 预设和接入示例
tests/ spec/             系统场景和编辑器测试
```

---

## Implementation Units

P0 完成 U1–U7 和 U10，可从 Neovim 创建并切换工作环境。P1 完成 U8、U9、U11、U12。两阶段在同一 PR 内验收。

| ID | 单元 | 主要路径 | 依赖 |
|---|---|---|---|
| U1 | 固定命令协议并提供隔离环境 | `cmd/muxgrove/main.go` | 无 |
| U2 | 从任意目录列出已登记项目 | `internal/git/inventory.go` | U1 |
| U3 | 打开和返回已有工作树 | `internal/tmux/client.go` | U1, U2 |
| U4 | 从新建分支到进入工作环境 | `internal/git/create.go` | U2, U3 |
| U5 | 配置可预览、可重开的多窗口环境 | `internal/template/resolve.go` | U4 |
| U6 | 安全停止、归档和移除 | `internal/app/lifecycle.go` | U3, U4, U5 |
| U7 | 把任务送到用户选定的 Agent | `internal/agent/launch.go` | U4, U5 |
| U8 | 查看等待状态并恢复指定对话 | `internal/agent/events.go` | U3, U7 |
| U9 | 在终端和 Popup 复用交互式管理器 | `internal/tui/model.go` | U6, U8 |
| U10 | 提供 Neovim 入口和异步选择器 | `plugin/muxgrove.lua` | U6, U7 |
| U11 | 恢复编辑位置并比较文件 | `lua/muxgrove/files.lua` | U8, U10 |
| U12 | 验证独立安装并替换旧插件 | `README.md` | U9, U10, U11 |

### U1. CLI and isolation

- **Goal** 固定命令协议并提供隔离环境。
- **Requirements** R10, R12
- **Dependencies** 无
- **Files** `go.mod`、`go.sum`、`cmd/muxgrove/main.go`、`internal/cli/output.go`、`internal/cli/output_test.go`、`tests/support/server.go`、`tests/isolation_test.go`
- **Approach** KTD1、KTD3。先建临时 HOME、XDG、Git 仓库和双 socket 夹具，再实现 doctor 与版本查询。输出快照只证明协议，双 server 夹具证明目标隔离。
- **Test scenarios**
  - 缺少 tmux 时 doctor 标注能力受限，仍输出合法 JSON。
  - 父进程注入另一个测试 socket 时，显式目标生效，旁路 server 无变化。
  - 子命令失败后执行清理，仍保留原始失败码和 stderr。
- **Verification** CLI 的诊断和错误返回遵守同一协议，测试进程不接触用户配置。

### U2. Project inventory

- **Goal** 从任意目录列出已登记项目。
- **Requirements** R1, R2
- **Dependencies** U1
- **Files** `internal/git/inventory.go`、`internal/store/schema.sql`、`internal/store/registry.go`、`internal/app/list.go`、`internal/git/inventory_test.go`、`tests/projects_test.go`
- **Approach** KTD2、KTD4。限定扫描深度并跳过循环链接。将注册与扫描结果去重，按项目限制并发。先用真实 Git 固定身份，列表测试不推断运行状态。
- **Test scenarios**
  - 同仓库主树和子树注册两次只出现一个项目。
  - 两个同名仓库、带空格路径及 detached 项均能按 ID 选中。
  - 主树分支改名、目录缺失或锁定不会误删记录。
  - 两个进程同时首次注册，数据库仅一行且无半完成迁移。
- **Verification** 未启动 Agent 的工作树也能在全局列表定位。

### U3. Session navigation

- **Goal** 打开和返回已有工作树。
- **Requirements** R3, R4
- **Dependencies** U1, U2
- **Files** `internal/tmux/client.go`、`internal/tmux/session.go`、`internal/app/open.go`、`internal/store/visits.go`、`tests/navigation_test.go`
- **Approach** KTD3。先用单 Shell 验证创建与复用。Popup 保留调用端 client 标识，非 tmux 终端可附着指定 server。历史只在成功切换后更新。真实双客户端测试覆盖焦点，尚不验证 Agent。
- **Test scenarios**
  - Covers AE1. 从第二个客户端切换 B 再返回 A，首个客户端保持不动。
  - 窗口改名且初始索引为 1，重复打开返回同一 ID。
  - 后台打开或失去目标 client 时保留 Session，分别报告未请求和切换失败。
  - 重启后 ID 重用但代次不同，拒绝操作旧绑定。
- **Verification** 能从现有项目直达另一项目并返回，列表查询次数不随每棵工作树增加 tmux 调用。

### U4. Worktree creation

- **Goal** 从新建分支到进入工作环境。
- **Requirements** R3, R4, R5
- **Dependencies** U2, U3
- **Files** `internal/git/create.go`、`internal/app/create.go`、`internal/store/operations.go`、`tests/create_test.go`
- **Approach** KTD2、KTD5。明确区分创建分支和检出现有分支。生成可读目录前缀加唯一短 ID。所有入口复用同一创建操作。故障注入覆盖阶段边界，真实 Git 校验残留。
- **Test scenarios**
  - feature/a 和 feature-a 创建后路径不同。
  - 同一分支并发请求只有一棵工作树，后到请求提供打开动作。
  - 无效起点或占用目录返回冲突且无覆盖。
  - Git 成功后中断，再打开复用原目录且不会删除分支。
- **Verification** 新建、检出、重复打开均能从 CLI 验证，部分成功可继续。

### U5. Templates and hooks

- **Goal** 配置可预览、可重开的多窗口环境。
- **Requirements** R5, R6
- **Dependencies** U4
- **Files** `internal/template/resolve.go`、`internal/template/provision.go`、`internal/tmux/layout.go`、`templates/minimal.toml`、`templates/claude.toml`、`templates/codex.toml`、`templates/multi-agent.toml`、`internal/template/resolve_test.go`、`tests/layout_test.go`
- **Approach** KTD5、KTD6。先校验命令、目录和角色图。初始化按文件、创建后 Hook、布局顺序执行，另提供停止前与移除前 Hook。脚本失败中止后续步骤。用替身程序验证布局，不证明真实 Provider 登录。
- **Test scenarios**
  - 预览陌生项目或配置摘要变化时没有脚本和文件副作用。
  - 越界链接、循环分屏及重复角色均在创建前报错。
  - 复制、链接及 Hook 完成后重开，不重复初始化。
  - 某个 Pane 启动失败时保留其他 Pane，修复只补缺口。
- **Verification** 可检查每个 Pane 的目录、角色、命令和焦点。

### U6. Stop and remove

- **Goal** 安全停止、归档和移除。
- **Requirements** R2, R9
- **Dependencies** U3, U4, U5
- **Files** `internal/app/lifecycle.go`、`internal/git/remove.go`、`internal/store/preferences.go`、`tests/lifecycle_test.go`
- **Approach** KTD8。预检生成绑定身份和状态的短期确认凭据。停止前列出受影响客户端与进程，移除前 Hook 后再检查。收藏、分组和归档独立持久化。真实测试能检查磁盘，无法证明进程内未保存内容。
- **Test scenarios**
  - Covers AE4. 确认后新增文件，重新检查阻止删除。
  - 主树、锁定树、含忽略文件、同名非受管 Session 均保留。
  - 当前 socket 已停止但另一 socket 仍绑定，移除预检返回另一环境的标识。
  - 已重启 server 上的陈旧绑定可核验后解除，新代次的同名 Session 保持不变。
  - 停止后归档并恢复可见性，工作树内容不变。
  - 干净树移除后分支仍在，Git 拒绝时保留工作树记录。
- **Verification** 停止和移除分开确认，机器模式缺凭据无破坏性副作用。

### U7. Agent launch

- **Goal** 把任务送到用户选定的 Agent。
- **Requirements** R6, R7
- **Dependencies** U4, U5
- **Files** `internal/agent/launch.go`、`internal/agent/claude.go`、`internal/agent/codex.go`、`tests/agent_launch_test.go`
- **Approach** KTD5–KTD7。先解析 Provider 能力，再将任务通过标准输入或私有临时文件交给启动器。按 Provider 支持的参数传递，提示参数可见性。使用替身记录投递次数，不向真实服务发请求。
- **Test scenarios**
  - Covers AE2. 修复失败 Pane 后首个任务投递次数仍为一。
  - 中文、多行和 shell 特殊字符原样到达指定角色。
  - 多 Agent 未指定目标时先提示选择，取消无投递。
  - 发送后崩溃，重启提示核实，日志和临时文件无残留正文。
- **Verification** 两类启动器都能选择目标、传递任务并报告失败。

### U8. Agent events and resume

- **Goal** 查看等待状态并恢复指定对话。
- **Requirements** R7, R8
- **Dependencies** U3, U7
- **Files** `internal/agent/events.go`、`internal/agent/resume.go`、`internal/store/conversations.go`、`integrations/agents/README.md`、`tests/agent_events_test.go`
- **Approach** KTD7。提供可审阅、可撤销的 Hook 接入说明。事件命令只保存白名单字段。区分进程存活和 working、waiting、idle、unknown。主任务结束与子任务结束分开处理。固定事件样本验证映射，真实版本差异在 U12 核验。
- **Test scenarios**
  - Covers AE3. 两个 Pane 只有一个 ID 时仅该角色显示精确恢复选项。
  - 旧代次、重复和子任务事件不覆盖主任务等待状态。
  - 两个 socket 上同角色同时运行，重开其中一个只提供该 socket 的对话。
  - 无 Hook、过期数据或未知事件显示 unknown，进程退出显示 stopped。
  - 拒绝恢复已删除的对话时给出新建选项，不传递旧任务。
- **Verification** 等待列表能聚焦到正确角色，重复进入不重启进程。

### U9. Terminal and popup

- **Goal** 在终端和 Popup 复用交互式管理器。
- **Requirements** R1, R2, R4, R7, R10
- **Dependencies** U6, U8
- **Files** `internal/tui/model.go`、`internal/tui/view.go`、`integrations/tmux/muxgrove.conf`、`internal/tui/model_test.go`、`tests/popup_test.go`
- **Approach** KTD1、KTD3。当前范围和全局范围共享筛选。无项目时展示注册入口，空列表允许创建。后台刷新按 ID 保留选中项。状态模型测试覆盖键盘操作，真实 Popup 校验来源客户端。
- **Test scenarios**
  - 按项目和分支联合搜索后切换范围，目标不被同名项替换。
  - 刷新中目标消失，禁止对下一行执行旧动作。
  - 从两个客户端分别唤起 Popup，取消时焦点不变。
  - 窄窗口及中文长路径下仍显示动作和冲突原因。
- **Verification** F1、F2、F3 可在普通终端和 Popup 完成。

### U10. Neovim client

- **Goal** 提供 Neovim 入口和异步选择器。
- **Requirements** R1, R7, R9, R10, R11
- **Dependencies** U6, U7
- **Files** `plugin/muxgrove.lua`、`lua/muxgrove/init.lua`、`lua/muxgrove/client.lua`、`lua/muxgrove/picker.lua`、`lua/muxgrove/health.lua`、`spec/muxgrove/client_spec.lua`、`tests/nvim_test.go`
- **Approach** KTD1。用 vim.system 参数数组调用 CLI，固定调用目录和 socket。默认 vim.ui.select，按需接入 Snacks、fzf-lua。按请求代次丢弃过期响应。替身测试协议异常，真实 CLI 测跨层选择。
- **Test scenarios**
  - 旧请求晚返回不会替换新项目列表。
  - 缺少 CLI 或版本不符时 health 给出修复提示。
  - 无第三方插件时能创建、跳转、取消删除。
  - Neovim 与 CLI 同时打开同一项只创建一个 Session。
- **Verification** 不阻塞编辑器，选择同一 ID 可得到与终端一致的目标。

### U11. Editor continuity

- **Goal** 恢复编辑位置并比较文件。
- **Requirements** R7, R8, R11
- **Dependencies** U8, U10
- **Files** `lua/muxgrove/files.lua`、`lua/muxgrove/status.lua`、`internal/app/editor.go`、`spec/muxgrove/files_spec.lua`、`tests/editor_test.go`
- **Approach** 按工作树相对路径定位目标，仅连接受管且绑定匹配的 Neovim 本地 RPC。Diff 使用只读缓冲区。状态栏只读缓存，通知按状态变化去重。双实例测试覆盖传递，交互外观需人工复核。等待列表和恢复选择调用 U8 的同一接口，必须回传 socket 与角色 ID。
- **Test scenarios**
  - 目标文件较短时行号限制在末行，原未保存缓冲区保持不变。
  - 目标缺失、链接越界或 RPC 失效时不新建文件，仍可打开环境。
  - 同一等待事件只通知一次，状态栏重绘不生成子进程。
  - 从 Neovim 选择等待中的第二个 Agent 时聚焦该 Pane，缺失会话 ID 时遵守 R8。
- **Verification** 两个隔离 Neovim 实例间跳转和 Diff 均不会覆盖编辑内容。

### U12. Distribution and cutover

- **Goal** 验证独立安装并替换旧插件。
- **Requirements** R10, R11, R12
- **Dependencies** U9, U10, U11
- **Files** `README.md`、`README.zh-CN.md`、`doc/muxgrove.txt`、`.github/workflows/test.yml`、`.github/workflows/release.yml`、`tests/install_test.go`、`plugin/worktree-tmux.lua`、`lua/worktree-tmux/`、`spec/worktree-tmux/`、`spec/minimal_init.lua`、`doc/worktree-tmux.txt`、`worktree-tmux.nvim-scm-1.rockspec`
- **Approach** KTD1。按同一版本交付二进制和根目录插件，补全覆盖 bash、zsh、fish。验证后移除旧入口、包定义和旧测试，更新 CI。安装测试只证明分发，真实 Agent 单列。
- **Test scenarios**
  - 干净的 macOS 和 Linux 环境未安装 workmux 仍可完成 F1。
  - 旧插件配置不被执行，旧 Session 不被接管。
  - 从发行包安装后补全可加载，CLI 和插件协议一致。
  - 两种真实 Agent 分别验证启动、等待和恢复，记录版本与未覆盖能力。
- **Verification** 安装文档可独立复现，发布清单明确破坏性变化和可回退版本。

---

## Verification Contract

| 层级 | 单元 | 验收证据 |
|---|---|---|
| Go 核心 | U1–U8 | Go 单元测试、竞态检测、静态检查。记录并发创建、锁竞争和失败恢复的资源数量 |
| 跨项目 | U2–U6 | 两个同名仓库和各自同名分支，比较操作前后 Git 清单、路径与运行绑定 |
| 真实 tmux | U3–U9 | 两个临时 server、两个客户端、索引 0 和 1。用 display-message 与 capture-pane 断言实际目标及内容，验证旁路 server 不变 |
| Agent | U7–U8 | CI 使用替身与脱敏事件。发行前经授权在专用空仓库分别核对真实对话 ID、等待事件和恢复结果 |
| 编辑器 | U10–U11 | 独立 Neovim 无用户配置，覆盖内置选择器和可选适配器。比较窗口、光标、缓冲区和事件次数 |
| 发布 | U12 | macOS、Linux 干净安装，记录 Go、Git、tmux、Neovim 及两类 Agent 的实测版本矩阵 |

所有测试入口遵守 KTD3。临时 server 使用测试专属 socket 和空配置。隔离 HOME、XDG、Git 配置与插件数据，清理仅作用于本次创建的资源。保留原始退出码和错误输出，不以固定等待或命令退出码代替状态断言。无法证明隔离时禁止运行集成测试。

### Risks and Rollout

- Git 与 tmux 之间没有跨进程事务。U4 和 U6 必须在每个外部副作用前后注入中断，核对重试不会误删或重复启动。
- 多个客户端共同观看同一 Session 时窗口选择可能共享。只保证不主动切换其他客户端所属 Session。需要改变共享视图时提前提示。
- Agent 事件随版本变化。发布说明区分已验证能力和降级路径，禁止把模拟事件结果写成实机验证。
- 升级前标记可回退的旧版本。回退时停止使用新入口、移除用户启用的集成并恢复旧插件版本，保留新数据库与工作树，不自动改写用户 dotfiles。

---

## Definition of Done

- U1–U12 均满足各自 Verification，F1–F3 与 AE1–AE4 有可追溯结果。R13 单独排期。
- 三个入口指向相同项目、工作树与运行身份。未安装 workmux 时仍能完成完整主流程。
- 无越界操作、真实用户 tmux 干扰、重复投递或未披露的验证缺口。真实 Agent 未验证时不得宣称相应能力已通过验收。
- 新文档、帮助页、CI 与发行物一致。清除废弃实现、试验代码和测试遗留物，保留用户原有文件。
