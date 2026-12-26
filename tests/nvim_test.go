package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"regexp"
	"testing"

	"muxgrove/internal/cli"
	"muxgrove/tests/support"
)

func findPlenaryDir() string {
	if p := os.Getenv("PLENARY_PATH"); p != "" {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{
		filepath.Join(home, ".local", "share", "nvim", "lazy", "plenary.nvim"),
		filepath.Join(home, ".vim", "plugged", "plenary.nvim"),
	} {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
	}
	return ""
}

func TestPlenaryClientSpecRunsClean(t *testing.T) {
	repoRoot, err := support.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	plenary := findPlenaryDir()
	if plenary == "" {
		t.Skip("plenary.nvim not found (set PLENARY_PATH); CI installs plenary.nvim")
	}
	if _, err := exec.LookPath("nvim"); err != nil {
		t.Skip("nvim not found in PATH")
	}
	nvimBin := findRealNvim(t)
	cmd := exec.Command(nvimBin, "--headless", "-u", filepath.Join(repoRoot, "spec/muxgrove_minimal_init.lua"),
		"--noplugin", "-i", "NONE", "-c", "runtime! plugin/plenary.vim",
		"-c", "PlenaryBustedDirectory spec/muxgrove { minimal_init = '"+filepath.Join(repoRoot, "spec/muxgrove_minimal_init.lua")+"' }")
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	text := regexp.MustCompile(`\[[0-9;]*m`).ReplaceAllString(string(out), "")
	okFailed := regexp.MustCompile(`Failed\s*:\s*0`).MatchString(text)
	if err != nil || !okFailed {
		t.Fatalf("Plenary spec failed: err=%v\n%s", err, text)
	}
}

func runNvimScript(t *testing.T, env *support.Env, script string, extraEnv ...string) string {
	t.Helper()
	repoRoot, err := support.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	fullScript := "vim.opt.runtimepath:prepend(" + luaQuote(repoRoot) + ")\n" + script + "\n"
	path := filepath.Join(env.Root, "nvim-script-"+shortRand(t)+".lua")
	if err := os.WriteFile(path, []byte(fullScript), 0o644); err != nil {
		t.Fatal(err)
	}
	nvimBin := findRealNvim(t)
	cmd := exec.Command(nvimBin, "--headless", "-u", "NONE", "-i", "NONE", "--noplugin", "-n", "-l", path)
	cmd.Env = append(cli.CleanEnv(env.BaseEnv()), append(extraEnv, "PATH="+filepath.Dir(nvimBin)+":"+os.Getenv("PATH"))...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("nvim script failed: %v\nscript:\n%s\noutput:\n%s", err, fullScript, out)
	}
	return string(out)
}

func luaQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "\\'") + "'"
}

var counter uint64

func shortRand(t *testing.T) string {
	counter++
	return strings.ReplaceAll(strings.TrimSpace(t.Name())+"-"+itoaSimple(counter), "/", "-")
}

func itoaSimple(n uint64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestNeovimCrossLayerOpenConcurrencyNonBlockingAndCancelRemove(t *testing.T) {
	env := support.NewEnv(t)
	repo := env.NewRepo("nvim-proj")
	mgBin := support.Binary(t)

	// Register project and get workspace ID via list.
	env.RunCLI(t, []string{"project", "add", repo}, support.CLIOptions{})
	lst, _, _ := env.RunCLI(t, []string{"list", "--project", repo}, support.CLIOptions{WorkDir: repo})
	wsList := lst.Result.(map[string]any)["workspaces"].([]any)
	wsID := wsList[0].(map[string]any)["workspace_id"].(string)

	script := `
local repo_root = vim.opt.runtimepath:get()[1]
dofile(repo_root .. "/plugin/muxgrove.lua")
assert(vim.g.loaded_muxgrove == 1, "muxgrove plugin not loaded")
assert(vim.fn.exists(":MuxGrove") == 2, ":MuxGrove command missing")
assert(vim.fn.exists(":WorktreeJump") == 0, "legacy worktree-tmux commands should not be loaded")

local client = require("muxgrove.client")
local api = require("muxgrove")
local mg_bin = os.getenv("MG_TEST_BIN")
local sock = os.getenv("MG_TEST_SOCK")
local state_dir = os.getenv("MG_TEST_STATE")
local work_dir = os.getenv("MG_TEST_CWD")
local ws_id = os.getenv("MG_TEST_WS")

client.setup({ binary = mg_bin, socket = sock, state_dir = state_dir, cwd = work_dir })

-- 1. Async non-blocking: callback must not fire synchronously before event loop turns.
local called = false
local got_list = nil
client.list({ scope = "global" }, function(err, res)
    assert(err == nil, "unexpected err: " .. tostring(err and err.message))
    called = true
    got_list = res
end)
assert(called == false, "client.list invoked callback synchronously (blocking)")
assert(vim.wait(8000, function() return called end, 20), "async list timed out")
assert(got_list ~= nil and #got_list.workspaces >= 1, "list returned no workspaces")

-- 2. Concurrent Neovim open and CLI subprocess open same workspace -> same session ID, only one session.
local nvim_done, cli_done = false, false
local open_res, cli_res = nil, nil
local sys_cb_fired = false
client.open({ workspace_id = ws_id, background = true }, function(err, res)
    assert(err == nil, "unexpected err: " .. tostring(err and err.message))
    nvim_done = true
    open_res = res
end)
vim.system({ mg_bin, "--json", "--socket", sock, "--state-dir", state_dir, "--cwd", work_dir, "open", ws_id, "--background" }, { text = true }, function(out)
    vim.schedule(function()
        local ok, dec = pcall(vim.json.decode, out.stdout)
        assert(ok and dec.ok, "CLI concurrent open failed: " .. tostring(out.stdout))
        cli_res = dec.result
        cli_done = true
        sys_cb_fired = true
    end)
end)
assert(vim.wait(10000, function() return nvim_done and cli_done end, 20), "concurrent opens did not finish")
assert(open_res.session_id == cli_res.session_id, "Neovim and CLI got different session IDs: " .. tostring(open_res.session_id) .. " vs " .. tostring(cli_res.session_id))

local sess_count_out = vim.system({ "tmux", "-S", sock, "list-sessions", "-F", "#{@muxgrove_workspace}" }, { text = true }):wait().stdout
local count = 0
for line in sess_count_out:gmatch("[^\n]+") do
    if line == ws_id then count = count + 1 end
end
assert(count == 1, "expected exactly 1 tmux session for workspace, got " .. count)

-- 3. Cancel stop via ui_select -> session still alive.
local stop_cancel_res = nil
local stop_done = false
api.stop({
    workspace_id = ws_id,
    ui_select = function(items, opts, on_choice)
        assert(items[1] == "Cancel")
        on_choice("Cancel")
    end,
}, function(err, res)
    assert(err == nil, "unexpected err: " .. tostring(err and err.message))
    stop_cancel_res = res
    stop_done = true
end)
assert(vim.wait(8000, function() return stop_done end, 20), "stop cancel flow did not finish")
assert(stop_cancel_res and stop_cancel_res.cancelled == true, "expected cancelled=true on stop cancel")
local after_cancel_ls = vim.system({ "tmux", "-S", sock, "list-sessions", "-F", "#{session_id}" }, { text = true }):wait().stdout
assert(after_cancel_ls:find(open_res.session_id, 1, true), "session killed despite cancel")

-- 4. Create new worktree branch from Neovim without third-party plugins.
local create_done, create_res, create_err = false, nil, nil
api.create({ branch = "feat/from-nvim", start = "main", background = true }, function(err, res)
    create_err, create_res, create_done = err, res, true
end)
assert(vim.wait(15000, function() return create_done end, 30), "create from nvim timed out")
assert(create_err == nil, "create failed: " .. tostring(create_err and create_err.message))
assert(create_res and create_res.workspace_id ~= nil and create_res.path ~= nil, "create result missing workspace/path")

-- 5. Cancel remove -> worktree directory and record kept.
local rm_cancel_done, rm_cancel_res = false, nil
api.remove({
    workspace_id = create_res.workspace_id,
    ui_select = function(items, opts, on_choice)
        assert(items[1] == "Cancel")
        on_choice("Cancel")
    end,
}, function(err, res)
    assert(err == nil, "unexpected err: " .. tostring(err and err.message))
    rm_cancel_res, rm_cancel_done = res, true
end)
assert(vim.wait(8000, function() return rm_cancel_done end, 20), "remove cancel did not finish")
assert(rm_cancel_res and rm_cancel_res.cancelled == true, "remove not marked cancelled")
local st_dir = vim.uv.fs_stat(create_res.path)
assert(st_dir ~= nil, "worktree dir removed despite cancel")

-- 6. Remove a different clean non-running worktree with confirmation -> removed, branch kept.
local wt_rm = work_dir .. "/plain-clean-wt"
vim.system({ "git", "-C", work_dir, "worktree", "add", "-b", "feat/clean-rm", wt_rm, "main" }):wait()
local lst_sync_err, lst_sync = client.request_sync({ "list", "--global" }, {})
assert(lst_sync_err == nil)
local rm_ws_id = nil
for _, w in ipairs(lst_sync.workspaces) do
    if w.path == wt_rm then rm_ws_id = w.workspace_id end
end
assert(rm_ws_id ~= nil, "new external worktree not visible in global list")
local rm_ok_done, rm_ok_res, rm_ok_err = false, nil, nil
api.remove({
    workspace_id = rm_ws_id,
    ui_select = function(items, opts, on_choice) on_choice("Confirm remove") end,
}, function(err, res)
    rm_ok_err, rm_ok_res, rm_ok_done = err, res, true
end)
assert(vim.wait(10000, function() return rm_ok_done end, 20), "confirmed remove timed out")
assert(rm_ok_err == nil, "confirmed remove failed: " .. tostring(rm_ok_err and rm_ok_err.message))
assert(vim.uv.fs_stat(wt_rm) == nil, "worktree directory still exists after confirmed remove")
print("NVIM_E2E_OK")
`
	out := runNvimScript(t, env, script,
		"MG_TEST_BIN="+mgBin,
		"MG_TEST_SOCK="+env.Socket1,
		"MG_TEST_STATE="+env.StateDir,
		"MG_TEST_CWD="+repo,
		"MG_TEST_WS="+wsID,
	)
	if !strings.Contains(out, "NVIM_E2E_OK") {
		t.Fatalf("expected NVIM_E2E_OK marker in output, got %s", out)
	}
}

func findRealNvim(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("NVIM_BIN"); p != "" {
		return p
	}
	p, err := exec.LookPath("nvim")
	if err != nil {
		t.Skip("nvim not found")
	}
	if strings.Contains(p, "/bob/") {
		home, _ := os.UserHomeDir()
		bobDir := filepath.Join(home, ".local", "share", "bob")
		if b, rerr := os.ReadFile(filepath.Join(bobDir, "used")); rerr == nil {
			cand := filepath.Join(bobDir, strings.TrimSpace(string(b)), "bin", "nvim")
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
		if target, err := os.Readlink(filepath.Join(bobDir, "used")); err == nil {
			cand := filepath.Join(target, "bin", "nvim")
			if !filepath.IsAbs(cand) {
				cand = filepath.Join(bobDir, cand)
			}
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
		if matches, _ := filepath.Glob(filepath.Join(bobDir, "*", "bin", "nvim")); len(matches) > 0 {
			return matches[0]
		}
	}
	return p
}
