package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"muxgrove/internal/cli"
	"muxgrove/tests/support"
)

func writeLines(path string, n int, prefix string) {
	var lines []string
	for i := 1; i <= n; i++ {
		lines = append(lines, prefix+" line "+itoaSimple(uint64(i)))
	}
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func TestEditorContinuityTwoNeovimInstances(t *testing.T) {
	env := support.NewEnv(t)
	nvimBin := findRealNvim(t)
	repoRoot, _ := support.RepoRoot()

	repoA := env.NewRepo("edA")
	// Worktree B with branch on repoB? Use repoA worktree B so both share files/branches structure (two distinct worktrees of same project OR two projects; cross-worktree works for both). Use repoA main worktree A and linked worktree B.
	wtB := filepath.Join(env.Root, "edB-wt")
	support.Git(repoA, env.BaseEnv(), "worktree", "add", "-q", wtB, "-b", "feat/editor-b")

	writeLines(filepath.Join(repoA, "src", "foo.txt"), 30, "A30")
	writeLines(filepath.Join(wtB, "src", "foo.txt"), 5, "B5")
	writeLines(filepath.Join(repoA, "src", "only-in-a.txt"), 4, "onlyA")
	// Symlink inside B pointing outside worktree.
	outsideFile := filepath.Join(env.Root, "outside-secret.txt")
	writeLines(outsideFile, 3, "OUTSIDE")
	os.Symlink(outsideFile, filepath.Join(wtB, "src", "escape-link.txt"))
	for _, dir := range []string{repoA, wtB} {
		support.Git(dir, env.BaseEnv(), "add", ".")
		support.Git(dir, env.BaseEnv(), "commit", "-q", "-m", "files", "--allow-empty")
	}

	// Minimal init for target Neovim inside editor pane: load only new plugin (not legacy worktree-tmux).
	tmplInit := filepath.Join(env.Root, "target_nvim_init.lua")
	os.WriteFile(tmplInit, []byte(`
vim.opt.runtimepath:prepend(`+luaQuote(repoRoot)+`)
dofile(`+luaQuote(repoRoot)+` .. "/plugin/muxgrove.lua")
require("muxgrove.client").setup({ binary = `+luaQuote(support.Binary(t))+`, socket = `+luaQuote(env.Socket1)+`, state_dir = `+luaQuote(env.StateDir)+` })
`), 0o644)

	// Project template with editor pane running target nvim and agent role codex for waiting test.
	cfgDir := filepath.Join(env.XDGConf, "muxgrove")
	os.MkdirAll(cfgDir, 0o755)
	cfg := `
[templates.ed]
[[templates.ed.windows]]
name = "dev"
[[templates.ed.windows.panes]]
role = "editor"
command = [` + luaQuoteTOML(nvimBin) + `, "--headless", "-u", ` + luaQuoteTOML(tmplInit) + `, "--noplugin"]
focus = true

[[templates.ed.windows.panes]]
role = "claude"
command = ["sleep", "600"]
[templates.ed.windows.panes.split]
target = "editor"
direction = "right"

[[templates.ed.windows.panes]]
role = "codex"
command = ["sleep", "600"]
[templates.ed.windows.panes.split]
target = "editor"
direction = "down"
`
	// Note target nvim --headless has no UI client -> RPC server still runs and responds to rpcrequest!
	os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(cfg), 0o644)

	env.RunCLI(t, []string{"project", "add", repoA}, support.CLIOptions{})
	wsA := workspaceIDByPath(t, env, repoA)
	wsB := workspaceIDByPath(t, env, wtB)
	t.Logf("wsA=%s wsB=%s", wsA, wsB)

	// Open B with template ed on socket1.
	roB, codeB, _ := env.RunCLI(t, []string{"open", wsB, "--template", "ed", "--background"}, support.CLIOptions{Socket: env.Socket1})
	if codeB != 0 {
		t.Fatalf("open B with ed failed: %+v", roB.Error)
	}
	oB := openResult(t, roB)
	editorPane := oB.Panes["editor"]
	if editorPane == "" {
		t.Fatalf("editor pane missing")
	}

	// Wait for @muxgrove_nvim_rpc registered on editor pane via binding verification (condition polling).
	okReg := false
	for i := 0; i < 150; i++ {
		out, _, code := env.Tmux(env.Socket1, "display-message", "-p", "-t", editorPane, "#{@muxgrove_nvim_rpc}")
		rpc := strings.TrimSpace(out)
		if code == 0 && rpc != "" && strings.HasPrefix(rpc, "/") {
			okReg = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !okReg {
		cap, _, _ := env.Tmux(env.Socket1, "capture-pane", "-p", "-S", "-50", "-t", editorPane)
		info, _, _ := env.Tmux(env.Socket1, "list-panes", "-a", "-F", "#{pane_id}|#{pane_current_command}|#{pane_dead}|#{@muxgrove_role}|#{@muxgrove_nvim_rpc}")
		t.Fatalf("RPC not registered: cap=%q info=%s", cap, info)
	}
	rpcPath := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", editorPane, "#{@muxgrove_nvim_rpc}"))

	// Source Neovim script opens A's src/foo.txt with 30 lines, cursor line 25, unsaved edit,
	// then jumps via files.open_in_worktree to B -> clamps to 5, source buffer untouched.
	srcScript := `
local repo_root = vim.opt.runtimepath:get()[1]
dofile(repo_root .. "/plugin/muxgrove.lua")
local files = require("muxgrove.files")
local api = require("muxgrove")
local client = require("muxgrove.client")
client.setup({ binary = ` + luaQuote(support.Binary(t)) + `, socket = ` + luaQuote(env.Socket1) + `, state_dir = ` + luaQuote(env.StateDir) + `, cwd = ` + luaQuote(repoA) + ` })

local fileA = ` + luaQuote(filepath.Join(repoA, "src", "foo.txt")) + `
vim.cmd.edit(fileA)
local orig_buf = vim.api.nvim_get_current_buf()
vim.api.nvim_buf_set_lines(orig_buf, 0, 1, false, { "UNSAVED_SOURCE_SENTINEL" })
vim.api.nvim_win_set_cursor(0, { 25, 0 })

local jumped
files.open_in_worktree({ workspace_id = ` + luaQuote(wsB) + `, file = fileA, line = 25, open_env = true }, function(err, res)
    assert(err == nil, "open_in_worktree err: " .. tostring(err and err.message))
    jumped = res
end)
assert(vim.wait(10000, function() return jumped ~= nil end, 20), "jump RPC timed out")
assert(jumped.editor_jumped == true, "expected editor_jumped=true: " .. vim.inspect(jumped))
assert(jumped.line == 5, "expected line clamped to 5, got " .. tostring(jumped.line))
assert(jumped.line_count == 5, "expected line_count 5, got " .. tostring(jumped.line_count))

-- Source unsaved buffer unchanged (same buffer, 30 lines, modified=true, sentinel intact).
assert(vim.api.nvim_get_current_buf() == orig_buf, "source current buffer changed")
assert(vim.bo[orig_buf].modified == true, "source unsaved modified flag lost")
local cur_lines = vim.api.nvim_buf_get_lines(orig_buf, 0, -1, false)
assert(#cur_lines == 30, "source buffer line count changed: " .. #cur_lines)
assert(cur_lines[1] == "UNSAVED_SOURCE_SENTINEL", "source unsaved edit lost")

-- Verify target instance buffer and cursor via RPC.
local ch = vim.fn.sockconnect("pipe", ` + luaQuote(rpcPath) + `, { rpc = true })
assert(ch > 0, "connect target rpc failed")
local tname = vim.fn.rpcrequest(ch, "nvim_buf_get_name", 0)
local tcur = vim.fn.rpcrequest(ch, "nvim_win_get_cursor", 0)
local tlcount = vim.fn.rpcrequest(ch, "nvim_buf_line_count", 0)
vim.fn.chanclose(ch)
assert(tname:find("src/foo.txt", 1, true) and tname:find("edB-wt", 1, true), "target buffer wrong: " .. tostring(tname))
assert(tcur[1] == 5, "target cursor line wrong: " .. tostring(tcur[1]))
assert(tlcount == 5)

-- Read-only diff comparison: two nofile readonly buffers, original unsaved buffer untouched.
local diff_res
files.diff_with_worktree({ workspace_id = ` + luaQuote(wsB) + `, file = fileA }, function(err, res)
    assert(err == nil, "diff err: " .. tostring(err and err.message))
    diff_res = res
end)
assert(vim.wait(5000, function() return diff_res ~= nil end, 20), "diff timed out")
assert(diff_res.diff_opened == true, "diff not opened")
for _, b in ipairs(diff_res.buffers) do
    assert(vim.bo[b].readonly == true, "diff buffer not readonly")
    assert(vim.bo[b].modifiable == false, "diff buffer modifiable")
    assert(vim.bo[b].buftype == "nofile", "diff buffer not nofile")
end
assert(vim.bo[orig_buf].modified == true, "original buffer modified state changed by diff")

-- Missing target file: must not create buffer on target nor file on disk, while environment opened.
local onlyA = ` + luaQuote(filepath.Join(repoA, "src", "only-in-a.txt")) + `
local missRes
files.open_in_worktree({ workspace_id = ` + luaQuote(wsB) + `, file = onlyA, line = 3, open_env = true }, function(err, res)
    missRes = res
end)
assert(vim.wait(10000, function() return missRes ~= nil end, 20), "missing locate timed out")
assert(missRes.editor_jumped == false and missRes.file_created == false, "missing file wrongly opened")
assert(missRes.workspace_opened == true, "environment should still open on missing file")
local ch2 = vim.fn.sockconnect("pipe", ` + luaQuote(rpcPath) + `, { rpc = true })
local exists_missing = vim.fn.rpcrequest(ch2, "nvim_call_function", "bufexists", { ` + luaQuote(filepath.Join(wtB, "src", "only-in-a.txt")) + ` })
vim.fn.chanclose(ch2)
assert(exists_missing == 0, "missing target file buffer was created on target instance")

-- Symlink escape rejected.
local escFile = ` + luaQuote(filepath.Join(repoA, "src", "escape-link.txt")) + `
os.execute("ln -sf " .. ` + luaQuote(outsideFile) + ` .. " " .. ` + luaQuote(filepath.Join(repoA, "src", "escape-link.txt")) + `)
local escRes
files.open_in_worktree({ workspace_id = ` + luaQuote(wsB) + `, file = escFile, line = 1, open_env = false }, function(err, res)
    escRes = res
end)
assert(vim.wait(8000, function() return escRes ~= nil end, 20), "symlink locate timed out")
assert(escRes.editor_jumped == false, "symlink escape opened file")

-- RPC failure: point editor pane option to dead RPC socket -> graceful failure, no new local file.
local curBufBefore = vim.api.nvim_get_current_buf()
`
	srcScript += `
vim.system({ "tmux", "-S", ` + luaQuote(env.Socket1) + `, "set-option", "-p", "-t", ` + luaQuote(editorPane) + `, "@muxgrove_nvim_rpc", "/tmp/mg-dead-rpc-nonexistent.sock" }):wait()
local rpcFailRes
files.open_in_worktree({ workspace_id = ` + luaQuote(wsB) + `, file = fileA, line = 2, open_env = false }, function(err, res)
    rpcFailRes = res
end)
assert(vim.wait(10000, function() return rpcFailRes ~= nil end, 20), "rpc fail locate timed out")
assert(rpcFailRes.editor_jumped == false and rpcFailRes.rpc_failed == true, "expected graceful rpc_failed result")
assert(vim.api.nvim_get_current_buf() == curBufBefore, "current buffer changed on RPC failure")
print("EDITOR_CONTINUITY_OK")
`
	_ = cli.CleanEnv
	runNvimScript(t, env, srcScript, "PATH="+filepath.Dir(nvimBin)+":"+os.Getenv("PATH"))

	// 4. Waiting second agent focus from Neovim with socket & role IDs.
	// Send Notification events for claude and codex so both waiting.
	sendHook(t, env, env.Socket1, []string{"--provider", "claude", "--workspace", wsB, "--role", "claude", "--event-time", "10000"}, map[string]any{
		"session_id": "conv-c", "hook_event_name": "Notification",
	})
	sendHook(t, env, env.Socket1, []string{"--provider", "codex", "--workspace", wsB, "--role", "codex", "--event-time", "10001"}, map[string]any{
		"session_id": "conv-x", "hook_event_name": "Notification",
	})

	env.MustTmux(env.Socket1, "new-session", "-d", "-s", "focus-anchor", "sleep 600")
	cc := env.NewControlClient(env.Socket1, "focus-anchor")

	waitScript := `
local client = require("muxgrove.client")
local api = require("muxgrove")
client.setup({ binary = ` + luaQuote(support.Binary(t)) + `, socket = ` + luaQuote(env.Socket1) + `, state_dir = ` + luaQuote(env.StateDir) + `, cwd = ` + luaQuote(repoA) + ` })
local done, focusRes, focusErr = false, nil, nil
api.pick_waiting({
    client = ` + luaQuote(cc.Name) + `,
    all_sockets = false,
    ui_select = function(items, opts, on_choice)
        assert(#items >= 2, "expected >=2 waiting items, got " .. #items)
        local chosen
        for _, it in ipairs(items) do
            if it.role == "codex" then chosen = it end
        end
        assert(chosen ~= nil, "codex role not found in waiting items")
        assert(chosen.socket ~= nil and chosen.role ~= nil, "waiting item missing socket/role IDs")
        on_choice(chosen)
    end,
}, function(err, res)
    focusErr, focusRes, done = err, res, true
end)
assert(vim.wait(8000, function() return done end, 20), "pick_waiting timed out")
assert(focusErr == nil, "focus waiting agent failed: " .. tostring(focusErr and focusErr.message))
print("WAIT_FOCUS_OK")
`
	runNvimScript(t, env, waitScript)
	_, paneNow := support.ClientSessionPane(env, env.Socket1, cc.Name)
	codexPaneID := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", oB.Panes["codex"], "#{pane_id}"))
	if paneNow != codexPaneID {
		t.Fatalf("expected client focused on codex pane %s, got %s", codexPaneID, paneNow)
	}
}

func luaQuoteTOML(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}
