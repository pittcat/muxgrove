# Agent 协作规则

本仓库开发约定详见 `CLAUDE.md`（安全隔离规则、目录结构、测试命令同样适用于所有 AI agent）。以下是必须遵守的交付规则：

## 交付后本机版本更新规则（强制）

每当完成 **MuxGrove CLI 工具**（Go 代码、CLI 命令/参数、JSON 输出协议、安装脚本，或与其配套的 Lua 插件修改）的修改后，必须在**全部代码、文档与测试最终完成并通过之后**，在本机执行完整的 build + install + 部署替换，让当前电脑用上最新版本，不得只停留在改源码或只跑测试：

1. 执行 `make build`（生成仓库根目录 `./muxgrove`）与 `make install`（默认安装到 `~/.local/bin/muxgrove` 及 `~/.local/share` 下的 shell 补全）。
2. 同步替换当前电脑 Neovim 插件**实际加载路径**里的版本（先查 Space-Vim `core/lua/spacevim_plugins.lua` 中 muxgrove spec：若是 `dir` 本地路径，则实际加载的就是该仓库目录，第 1 步的 `make build` 已更新其二进制；若是 GitHub lazy 安装目录如 `~/.local/share/nvim/lazy/muxgrove`，则按以下步骤更新）：
   - 提交并推送远端后，更新该 lazy 插件目录的 git checkout 到刚提交的最新提交（保持工作区干净、不覆盖他人改动）；
   - 在该目录执行 `./scripts/install.sh --local`（或 `make build`）重新编译插件自带的 `./muxgrove`（Lua 插件默认优先使用插件根目录自带的二进制）。
3. 最后核对 `~/.local/bin/muxgrove --version`、仓库 `./muxgrove --version` 以及插件目录内 `./muxgrove --version` 均为包含本次修改的版本，并确认 shell 补全包含新增参数。只在本机仓库 build 而不更新插件实际加载目录，视为交付未完成。
