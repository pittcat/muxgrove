package support

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"muxgrove/internal/cli"
)

type Env struct {
	T        *testing.T
	Root     string
	Home     string
	XDGData  string
	XDGConf  string
	XDGStat  string
	StateDir string
	Socket1  string
	Socket2  string
	mu       sync.Mutex
	sockets  []string
}

func NewEnv(t *testing.T) *Env {
	t.Helper()
	root, err := os.MkdirTemp("", "mg-test-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	if resolved, rerr := filepath.EvalSymlinks(root); rerr == nil {
		root = resolved
	}
	home := filepath.Join(root, "home")
	xdgData := filepath.Join(root, "data")
	xdgConf := filepath.Join(root, "config")
	xdgStat := filepath.Join(root, "state")
	stateDir := filepath.Join(root, "mg-state")
	for _, d := range []string{home, xdgData, xdgConf, xdgStat, stateDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	e := &Env{
		T:        t,
		Root:     root,
		Home:     home,
		XDGData:  xdgData,
		XDGConf:  xdgConf,
		XDGStat:  xdgStat,
		StateDir: stateDir,
		Socket1:  filepath.Join(root, "s1"),
		Socket2:  filepath.Join(root, "s2"),
		sockets:  []string{filepath.Join(root, "s1"), filepath.Join(root, "s2")},
	}
	t.Cleanup(func() {
		for _, sock := range e.sockets {
			_, _, _ = runRaw("tmux", []string{"-S", sock, "kill-server"}, e.BaseEnv())
		}
		_ = os.RemoveAll(root)
	})
	return e
}

func (e *Env) TrackSocket(path string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sockets = append(e.sockets, path)
}

func (e *Env) BaseEnv() []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=en_US.UTF-8",
		"HOME=" + e.Home,
		"USER=muxgrove-test",
		"XDG_DATA_HOME=" + e.XDGData,
		"XDG_CONFIG_HOME=" + e.XDGConf,
		"XDG_STATE_HOME=" + e.XDGStat,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"MUXGROVE_STATE_DIR=" + e.StateDir,
	}
}

func (e *Env) TmuxArgs(socket string, args ...string) []string {
	out := []string{"-S", socket}
	return append(out, args...)
}

func (e *Env) Tmux(socket string, args ...string) (string, string, int) {
	cmd := exec.Command("tmux", e.TmuxArgs(socket, args...)...)
	cmd.Env = e.BaseEnv()
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	return out.String(), errb.String(), code
}

func (e *Env) MustTmux(socket string, args ...string) string {
	out, errb, code := e.Tmux(socket, args...)
	if code != 0 {
		e.T.Fatalf("tmux %v failed (%d): %s%s", args, code, out, errb)
	}
	return out
}

func (e *Env) StartServer(socket, session string) {
	e.T.Helper()
	e.MustTmux(socket, "-f", os.DevNull, "new-session", "-d", "-s", session, "sleep 600")
	e.MustTmux(socket, "set-option", "-g", "base-index", "1")
	e.MustTmux(socket, "set-option", "-g", "pane-base-index", "1")
}

func runRaw(bin string, args []string, env []string) (string, string, int) {
	cmd := exec.Command(bin, args...)
	cmd.Env = cli.CleanEnv(env)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return out.String(), errb.String(), ee.ExitCode()
		}
		return out.String(), err.Error(), -1
	}
	return out.String(), "", 0
}

func Git(dir string, env []string, args ...string) (string, error) {
	full := append([]string{"-C", dir}, args...)
	out, errb, code := runRaw("git", full, env)
	if code != 0 {
		return out, fmt.Errorf("git %v failed (%d): %s%s", args, code, out, errb)
	}
	return strings.TrimSpace(out), nil
}

func (e *Env) NewRepo(name string) string {
	e.T.Helper()
	dir := filepath.Join(e.Root, "repos", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		e.T.Fatalf("mkdir repo: %v", err)
	}
	env := e.BaseEnv()
	if _, err := Git(dir, env, "init", "-b", "main"); err != nil {
		e.T.Fatalf("%v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		e.T.Fatalf("write: %v", err)
	}
	if _, err := Git(dir, env, "add", "README.md"); err != nil {
		e.T.Fatalf("%v", err)
	}
	if _, err := Git(dir, env, "commit", "-m", "init"); err != nil {
		e.T.Fatalf("%v", err)
	}
	return dir
}

var (
	buildOnce sync.Once
	binPath   string
	binErr    error
)

func Binary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		root, err := RepoRoot()
		if err != nil {
			binErr = err
			return
		}
		dir, err := os.MkdirTemp("", "mg-bin-")
		if err != nil {
			binErr = err
			return
		}
		binPath = filepath.Join(dir, "muxgrove")
		cmd := exec.Command("go", "build", "-o", binPath, "./cmd/muxgrove")
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			binErr = fmt.Errorf("go build failed: %v\n%s", err, out)
		}
	})
	if binErr != nil {
		t.Fatalf("%v", binErr)
	}
	return binPath
}

func RepoRoot() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("cannot determine caller")
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		next := filepath.Dir(dir)
		if next == dir {
			return "", fmt.Errorf("go.mod not found")
		}
		dir = next
	}
}

type CLIOptions struct {
	Socket     string
	StateDir   string
	WorkDir    string
	ExtraEnv   []string
	SkipSocket bool
	Stdin      string
}

func (e *Env) RunCLI(t *testing.T, args []string, opts CLIOptions) (cli.Envelope, int, string) {
	t.Helper()
	bin := Binary(t)
	full := append([]string{"--json"}, args...)
	if !opts.SkipSocket {
		sock := opts.Socket
		if sock == "" {
			sock = e.Socket1
		}
		full = append([]string{"--socket", sock}, full...)
	}
	stateDir := opts.StateDir
	if stateDir == "" {
		stateDir = e.StateDir
	}
	full = append([]string{"--state-dir", stateDir}, full...)
	if opts.WorkDir != "" {
		full = append([]string{"--cwd", opts.WorkDir}, full...)
	}
	cmd := exec.Command(bin, full...)
	if opts.Stdin != "" {
		cmd.Stdin = strings.NewReader(opts.Stdin)
	}
	cmd.Dir = opts.WorkDir
	if cmd.Dir == "" {
		cmd.Dir = e.Root
	}
	env := e.BaseEnv()
	if opts.ExtraEnv != nil {
		env = append(env, opts.ExtraEnv...)
	}
	cmd.Env = cli.CleanEnv(env)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	var envOut cli.Envelope
	if jerr := json.Unmarshal(stdout.Bytes(), &envOut); jerr != nil {
		t.Fatalf("CLI output is not valid JSON: %v\nstdout=%s\nstderr=%s\nargs=%v", jerr, stdout.String(), stderr.String(), full)
	}
	return envOut, code, stderr.String()
}
