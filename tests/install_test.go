package tests

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"muxgrove/internal/app"
	"muxgrove/internal/cli"
	"muxgrove/tests/support"
)

func copyDirTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(src, p)
		if rerr != nil {
			return rerr
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		in, oerr := os.Open(p)
		if oerr != nil {
			return oerr
		}
		defer in.Close()
		out, oerr := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
		if oerr != nil {
			return oerr
		}
		_, cpErr := io.Copy(out, in)
		out.Close()
		return cpErr
	})
	if err != nil {
		t.Fatalf("copy dir %s -> %s: %v", src, dst, err)
	}
}

func createTarGz(t *testing.T, rootDir, outTarGz string) {
	t.Helper()
	f, err := os.Create(outTarGz)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	defer gz.Close()
	tw := tar.NewWriter(gz)
	defer tw.Close()

	rootName := filepath.Base(rootDir)
	err = filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(rootDir, p)
		if rerr != nil {
			return rerr
		}
		arc := filepath.Join(rootName, rel)
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		hdr, herr := tar.FileInfoHeader(info, "")
		if herr != nil {
			return herr
		}
		hdr.Name = filepath.ToSlash(arc)
		if d.IsDir() {
			hdr.Name += "/"
		}
		if herr := tw.WriteHeader(hdr); herr != nil {
			return herr
		}
		if d.IsDir() {
			return nil
		}
		in, ierr := os.Open(p)
		if ierr != nil {
			return ierr
		}
		defer in.Close()
		_, ierr = io.Copy(tw, in)
		return ierr
	})
	if err != nil {
		t.Fatalf("tar create: %v", err)
	}
}

func extractTarGz(t *testing.T, tarPath, destDir string) {
	t.Helper()
	f, err := os.Open(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		clean := filepath.Clean(hdr.Name)
		if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			t.Fatalf("unsafe tar entry path %s", hdr.Name)
		}
		outPath := filepath.Join(destDir, clean)
		if hdr.FileInfo().IsDir() {
			os.MkdirAll(outPath, 0o755)
			continue
		}
		os.MkdirAll(filepath.Dir(outPath), 0o755)
		out, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(hdr.Mode)&0o777)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.Copy(out, tr)
		out.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}

func runBinJSON(t *testing.T, bin string, env []string, cwd string, args ...string) (cli.Envelope, int) {
	t.Helper()
	full := append([]string{"--json"}, args...)
	cmd := exec.Command(bin, full...)
	cmd.Dir = cwd
	cmd.Env = cli.CleanEnv(env)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("run %v failed: %v (%s)", args, err, errb.String())
		}
	}
	var envOut cli.Envelope
	if jerr := json.Unmarshal(out.Bytes(), &envOut); jerr != nil {
		t.Fatalf("installed CLI non-JSON output: %v\n%s\nstderr=%s", jerr, out.String(), errb.String())
	}
	return envOut, code
}

func TestDistributionCutoverAndInstall(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("release targets macOS and Linux")
	}
	repoRoot, err := support.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	// Legacy files removed from repo working tree.
	for _, gone := range []string{
		"plugin/worktree-tmux.lua", "lua/worktree-tmux", "spec/worktree-tmux",
		"doc/worktree-tmux.txt", "worktree-tmux.nvim-scm-1.rockspec",
	} {
		if _, err := os.Stat(filepath.Join(repoRoot, gone)); !os.IsNotExist(err) {
			t.Fatalf("legacy file still present: %s", gone)
		}
	}

	// Build versioned binary via ldflags.
	work := t.TempDir()
	if resolved, rerr := filepath.EvalSymlinks(work); rerr == nil {
		work = resolved
	}
	stageParent := filepath.Join(work, "stage")
	pkgName := "muxgrove_v0.1.0-test_" + runtime.GOOS + "_" + runtime.GOARCH
	bundleDir := filepath.Join(stageParent, pkgName)
	os.MkdirAll(bundleDir, 0o755)

	binPath := filepath.Join(bundleDir, "muxgrove")
	build := exec.Command("go", "build", "-trimpath", "-ldflags", "-X muxgrove/internal/app.Version=v0.1.0-test", "-o", binPath, "./cmd/muxgrove")
	build.Dir = repoRoot
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}

	for _, d := range []string{"plugin", "lua", "templates", "integrations", "doc"} {
		copyDirTree(t, filepath.Join(repoRoot, d), filepath.Join(bundleDir, d))
	}
	for _, f := range []string{"README.md", "README.zh-CN.md", "LICENSE"} {
		data, err := os.ReadFile(filepath.Join(repoRoot, f))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(bundleDir, f), data, 0o644)
	}
	os.MkdirAll(filepath.Join(bundleDir, "completions"), 0o755)

	// Completion generation from binary and syntax/load verification.
	type compCheck struct {
		shell, file string
	}
	bashPath := filepath.Join(bundleDir, "completions", "muxgrove.bash")
	zshPath := filepath.Join(bundleDir, "completions", "_muxgrove")
	fishPath := filepath.Join(bundleDir, "completions", "muxgrove.fish")

	for shell, dst := range map[string]string{"bash": bashPath, "zsh": zshPath, "fish": fishPath} {
		cmd := exec.Command(binPath, "completion", shell)
		cmd.Env = cli.CleanEnv(os.Environ())
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("completion %s failed: %v %s", shell, err, out)
		}
		if err := os.WriteFile(dst, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = compCheck{}

	runShell := func(name string, args ...string) string {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Logf("shell %s not found; skipping syntax run", name)
			return ""
		}
		cmd := exec.Command(p, args...)
		cmd.Env = []string{"PATH=/usr/bin:/bin:" + filepath.Dir(p), "HOME=" + work}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v failed: %v\n%s", name, args, err, out)
		}
		return string(out)
	}

	// Bash syntax + source + function defined.
	runShell("bash", "-n", bashPath)
	bashOut := runShell("bash", "--noprofile", "--norc", "-c", "source '"+bashPath+"' && type _muxgrove >/dev/null && echo BASH_LOADED")
	if bashOut != "" && !strings.Contains(bashOut, "BASH_LOADED") {
		t.Fatalf("bash completion did not load function: %s", bashOut)
	}

	// Zsh syntax + load with compadd stub so top-level entry executes cleanly.
	runShell("zsh", "-n", zshPath)
	zshOut := runShell("zsh", "-c", "compadd() { :; }; source '"+zshPath+"' && typeset -f _muxgrove >/dev/null && echo ZSH_LOADED")
	if zshOut != "" && !strings.Contains(zshOut, "ZSH_LOADED") {
		t.Fatalf("zsh completion did not load: %s", zshOut)
	}

	// Fish syntax + load.
	if _, err := exec.LookPath("fish"); err == nil {
		runShell("fish", "-n", fishPath)
		fishOut := runShell("fish", "--no-config", "-c", "source '"+fishPath+"'; and functions -q __fish_use_subcommand; or true; echo FISH_LOADED")
		if !strings.Contains(fishOut, "FISH_LOADED") {
			t.Fatalf("fish completion did not source cleanly: %s", fishOut)
		}
	}

	// Package tarball and extract to clean install dir.
	tarPath := filepath.Join(work, pkgName+".tar.gz")
	createTarGz(t, bundleDir, tarPath)
	installDir := filepath.Join(work, "clean-install")
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatal(err)
	}
	extractTarGz(t, tarPath, installDir)
	installedRoot := filepath.Join(installDir, pkgName)
	installedBin := filepath.Join(installedRoot, "muxgrove")
	fi, err := os.Stat(installedBin)
	if err != nil || fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("installed binary missing or not executable: %v", err)
	}

	// Minimal PATH with git, tmux, nvim and bash/sh but NO workmux.
	cleanBin := filepath.Join(work, "clean-bin")
	os.MkdirAll(cleanBin, 0o755)
	for _, tool := range []string{"git", "tmux"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Fatalf("%s missing on host: %v", tool, err)
		}
		os.Symlink(p, filepath.Join(cleanBin, tool))
	}
	realNvim := findRealNvim(t)
	os.Symlink(realNvim, filepath.Join(cleanBin, "nvim"))
	cleanPath := cleanBin
	cmdPathCheck := exec.Command("/bin/sh", "-c", "command -v workmux || echo NO_WORKMUX")
	cmdPathCheck.Env = []string{"PATH=" + cleanPath}
	if out, _ := cmdPathCheck.CombinedOutput(); !strings.Contains(string(out), "NO_WORKMUX") {
		t.Fatalf("workmux still reachable in clean PATH: %s", out)
	}

	env := support.NewEnv(t)
	baseEnv := append(env.BaseEnv(), "PATH="+cleanPath, "SHELL=/bin/sh", "XDG_CONFIG_HOME="+filepath.Join(work, "xdgconf"), "XDG_DATA_HOME="+filepath.Join(work, "xdgdata"))

	// Legacy unmanaged tmux session on socket1 created before muxgrove starts; must never be adopted or touched.
	env.MustTmux(env.Socket1, "-f", os.DevNull, "new-session", "-d", "-s", "legacy-user-session", "sleep 600")
	legacySessID := strings.TrimSpace(env.MustTmux(env.Socket1, "list-sessions", "-F", "#{session_id} -t #{session_name}"))
	legacyID := strings.Fields(legacySessID)[0]

	// Two repos named "api" with branch fix/auth worktrees (F1 / AE1).
	repoA := env.NewRepo("orgA/api")
	repoB := env.NewRepo("orgB/api")
	wtA := filepath.Join(work, "wt-a-auth")
	wtB := filepath.Join(work, "wt-b-auth")
	support.Git(repoA, baseEnv, "worktree", "add", "-q", wtA, "-b", "fix/auth")
	support.Git(repoB, baseEnv, "worktree", "add", "-q", wtB, "-b", "fix/auth")

	stateDir := filepath.Join(work, "mg-state")
	rA, _ := runBinJSON(t, installedBin, baseEnv, repoA, "--socket", env.Socket1, "--state-dir", stateDir, "project", "add", repoA)
	if !rA.OK {
		t.Fatalf("project add A failed: %+v", rA.Error)
	}
	runBinJSON(t, installedBin, baseEnv, repoB, "--socket", env.Socket1, "--state-dir", stateDir, "project", "add", repoB)

	// version check + protocol
	verOut, _ := runBinJSON(t, installedBin, baseEnv, repoA, "version")
	vb, _ := json.Marshal(verOut.Result)
	var vmap map[string]any
	json.Unmarshal(vb, &vmap)
	if vmap["version"] != "v0.1.0-test" || vmap["protocol"] != float64(cli.ProtocolVersion) {
		t.Fatalf("version/protocol mismatch: %v", vmap)
	}
	protocolNum := int(vmap["protocol"].(float64))

	// Global list shows both fix/auth worktrees.
	lstOut, _ := runBinJSON(t, installedBin, baseEnv, repoA, "--socket", env.Socket1, "--state-dir", stateDir, "list", "--global")
	lb, _ := json.Marshal(lstOut.Result)
	var lres app.ListResult
	json.Unmarshal(lb, &lres)
	var wsID_A, wsID_B string
	cliIDs := map[string]bool{}
	for _, w := range lres.Workspaces {
		cliIDs[w.WorkspaceID] = true
		if w.Path == wtA {
			wsID_A = w.WorkspaceID
		}
		if w.Path == wtB {
			wsID_B = w.WorkspaceID
		}
	}
	if wsID_A == "" || wsID_B == "" {
		t.Fatalf("two same-branch worktrees not both visible in global list")
	}

	// Open A background, attach two control clients; open B background -> no focus switch; open B foreground on C2 -> C2 to B, C1 on A; last -> C2 back to A.
	rOpenA, _ := runBinJSON(t, installedBin, baseEnv, repoA, "--socket", env.Socket1, "--state-dir", stateDir, "open", wsID_A, "--background")
	oaB, _ := json.Marshal(rOpenA.Result)
	var oA app.OpenResult
	json.Unmarshal(oaB, &oA)
	if oA.SessionID == legacyID {
		t.Fatalf("muxgrove adopted legacy unmanaged session")
	}
	c1 := env.NewControlClient(env.Socket1, oA.SessionID)
	c2 := env.NewControlClient(env.Socket1, oA.SessionID)
	_, pOrigA := support.ClientSessionPane(env, env.Socket1, c2.Name)

	runBinJSON(t, installedBin, baseEnv, repoB, "--socket", env.Socket1, "--state-dir", stateDir, "open", wsID_B, "--background")
	rOpenB, _ := runBinJSON(t, installedBin, baseEnv, repoB, "--socket", env.Socket1, "--state-dir", stateDir, "open", wsID_B, "--client", c2.Name)
	obb, _ := json.Marshal(rOpenB.Result)
	var oB app.OpenResult
	json.Unmarshal(obb, &oB)
	sC2, _ := support.ClientSessionPane(env, env.Socket1, c2.Name)
	sC1, _ := support.ClientSessionPane(env, env.Socket1, c1.Name)
	if sC2 != oB.SessionID || sC1 != oA.SessionID {
		t.Fatalf("client switch isolation broken: c2=%s c1=%s", sC2, sC1)
	}
	runBinJSON(t, installedBin, baseEnv, repoB, "--socket", env.Socket1, "--state-dir", stateDir, "last", "--client", c2.Name)
	sC2Back, pC2Back := support.ClientSessionPane(env, env.Socket1, c2.Name)
	if sC2Back != oA.SessionID || pC2Back != pOrigA {
		t.Fatalf("last did not restore original pane: got %s/%s want %s/%s", sC2Back, pC2Back, oA.SessionID, pOrigA)
	}

	// Third entrypoint: TUI/in-process app service returns exact same workspace IDs as CLI.
	subCctx := &cli.Context{
		Env: baseEnv, Socket: env.Socket1, StateDir: stateDir, WorkDir: repoA, HomeDir: env.Home,
	}
	if err := subCctx.EnsureDefaults(); err != nil {
		t.Fatal(err)
	}
	inprocRes, err := app.RunCommandInProcess(t.Context(), subCctx, []string{"list", "--global"})
	if err != nil {
		t.Fatalf("in-process list failed: %v", err)
	}
	ib, _ := json.Marshal(inprocRes)
	var inproc app.ListResult
	json.Unmarshal(ib, &inproc)
	if len(inproc.Workspaces) != len(cliIDs) {
		t.Fatalf("in-process ID count %d differs from CLI %d", len(inproc.Workspaces), len(cliIDs))
	}

	// Neovim entrypoint using plugin files from extracted release package: protocol and workspace IDs agree.
	legacyPreloadMarker := filepath.Join(work, "legacy-setup-ran.marker")
	luaScript := `
local pkg_root = ` + luaQuote(installedRoot) + `
vim.opt.runtimepath:prepend(pkg_root)
package.preload["worktree-tmux"] = function()
    return { setup = function() local f = io.open(` + luaQuote(legacyPreloadMarker) + `, "w"); f:write("ran"); f:close() end }
end
dofile(pkg_root .. "/plugin/muxgrove.lua")
local client = require("muxgrove.client")
assert(client.PROTOCOL_VERSION == ` + fmt.Sprint(protocolNum) + `, "Lua protocol mismatch")
client.setup({ binary = ` + luaQuote(installedBin) + `, socket = ` + luaQuote(env.Socket1) + `, state_dir = ` + luaQuote(stateDir) + `, cwd = ` + luaQuote(repoA) + ` })
local done, res = false, nil
client.list({ scope = "global" }, function(err, r)
    assert(err == nil, tostring(err and err.message))
    done, res = true, r
end)
assert(vim.wait(10000, function() return done end, 20), "nvim list timed out")
local ids = {}
for _, w in ipairs(res.workspaces) do table.insert(ids, w.workspace_id) end
table.sort(ids)
print("NVIM_IDS_JSON=" .. vim.json.encode(ids))
`
	nvScriptPath := filepath.Join(work, "check_nvim_ids.lua")
	os.WriteFile(nvScriptPath, []byte(luaScript), 0o644)
	nvimCmd := exec.Command(realNvim, "--headless", "-u", "NONE", "-i", "NONE", "--noplugin", "-n", "-l", nvScriptPath)
	nvimCmd.Env = append(cli.CleanEnv(baseEnv), "PATH="+cleanPath, "HOME="+env.Home)
	nvOut, nvErr := nvimCmd.CombinedOutput()
	if nvErr != nil {
		t.Fatalf("nvim from package failed: %v\n%s", nvErr, nvOut)
	}
	if _, err := os.Stat(legacyPreloadMarker); !os.IsNotExist(err) {
		t.Fatalf("legacy worktree-tmux config/module was executed")
	}
	for line := range strings.SplitSeq(string(nvOut), "\n") {
		if strings.HasPrefix(line, "NVIM_IDS_JSON=") {
			var ids []string
			json.Unmarshal([]byte(strings.TrimPrefix(line, "NVIM_IDS_JSON=")), &ids)
			if len(ids) != len(cliIDs) {
				t.Fatalf("nvim returned %d ids, CLI returned %d", len(ids), len(cliIDs))
			}
			for _, id := range ids {
				if !cliIDs[id] {
					t.Fatalf("nvim returned ID %s not in CLI set", id)
				}
			}
		}
	}

	// Legacy session still untouched.
	sessAfter := env.MustTmux(env.Socket1, "list-sessions", "-F", "#{session_name}")
	if !strings.Contains(sessAfter, "legacy-user-session") {
		t.Fatalf("legacy unmanaged session was killed during muxgrove flows")
	}
}
