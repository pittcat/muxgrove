package tests

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"muxgrove/tests/support"
)

const ptyClientsScript = `
import os, pty, subprocess, json, sys, time, threading, signal
sock, sess, out_json = sys.argv[1], sys.argv[2], sys.argv[3]
procs, masters = [], []
for _ in range(2):
    m, s = pty.openpty()
    import fcntl, termios, struct
    fcntl.ioctl(s, termios.TIOCSWINSZ, struct.pack("HHHH", 40, 140, 0, 0))
    env = dict(os.environ)
    env["TERM"] = "xterm-256color"
    p = subprocess.Popen(["tmux", "-S", sock, "attach-session", "-t", sess], stdin=s, stdout=s, stderr=s, close_fds=True, env=env)
    os.close(s)
    masters.append(m)
    procs.append(p)

def drain(fd):
    try:
        while True:
            d = os.read(fd, 65536)
            if not d:
                break
    except OSError:
        pass

for fd in masters:
    threading.Thread(target=drain, args=(fd,), daemon=True).start()

ttys = []
deadline = time.time() + 5
while time.time() < deadline:
    try:
        out = subprocess.check_output(["tmux", "-S", sock, "list-clients", "-F", "#{client_name} #{client_pid}"], text=True, stderr=subprocess.DEVNULL)
    except Exception:
        time.sleep(0.05)
        continue
    pids = {str(p.pid) for p in procs}
    ttys = [r[0] for r in (l.split() for l in out.splitlines() if l.strip()) if len(r) == 2 and r[1] in pids]
    if len(ttys) == 2:
        break
    time.sleep(0.05)

with open(out_json, "w") as f:
    json.dump(ttys, f)
sys.stdout.write("READY\n")
sys.stdout.flush()
try:
    sys.stdin.read()
except Exception:
    pass
`

// In-popup driver: runs muxgrove pick on a PTY, waits until target branch row renders,
// sends Enter, and exits with the TUI's exit code.
const inPopupSelectScript = `
import os, pty, subprocess, sys, select, time
want = sys.argv[1].encode()
cmd = sys.argv[2:]
m, s = pty.openpty()
import fcntl, termios, struct
fcntl.ioctl(s, termios.TIOCSWINSZ, struct.pack("HHHH", 30, 120, 0, 0))
p = subprocess.Popen(cmd, stdin=s, stdout=s, stderr=s, close_fds=True)
os.close(s)
buf = b""
sent = False
deadline = time.time() + 20
while time.time() < deadline and p.poll() is None:
    r, _, _ = select.select([m], [], [], 0.1)
    if r:
        try:
            d = os.read(m, 65536)
        except OSError:
            break
        if not d:
            break
        if not sent:
            buf = (buf + d)[-65536:]
            if want in buf:
                os.write(m, b"\r")
                sent = True
while p.poll() is None:
    r, _, _ = select.select([m], [], [], 0.1)
    if r:
        try:
            os.read(m, 65536)
        except OSError:
            pass
sys.exit(p.returncode or 0)
`

func startPTYClients(t *testing.T, env *support.Env, socket, session string) []string {
	t.Helper()
	scriptPath := filepath.Join(env.Root, "pty_clients.py")
	os.WriteFile(scriptPath, []byte(ptyClientsScript), 0o644)
	outJSON := filepath.Join(env.Root, "clients.json")
	cmd := exec.Command("python3", scriptPath, socket, session, outJSON)
	cmd.Env = env.BaseEnv()
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start pty clients helper: %v", err)
	}
	// Read READY with timeout.
	readyCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		if sc.Scan() {
			readyCh <- sc.Text()
		}
	}()
	select {
	case line := <-readyCh:
		if line != "READY" {
			t.Fatalf("unexpected helper line %q", line)
		}
	case <-time.After(8 * time.Second):
		stdin.Close()
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		cmd.Wait()
		t.Fatalf("timed out waiting for PTY clients READY")
	}
	b, err := os.ReadFile(outJSON)
	if err != nil {
		t.Fatalf("read clients json: %v", err)
	}
	var ttys []string
	json.Unmarshal(b, &ttys)
	if len(ttys) != 2 {
		t.Fatalf("expected 2 tty clients, got %v", ttys)
	}
	t.Cleanup(func() {
		stdin.Close()
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	})
	return ttys
}

func sessionNameForSessionID(t *testing.T, env *support.Env, socket, sid string) string {
	t.Helper()
	out := env.MustTmux(socket, "display-message", "-p", "-t", sid, "#{session_name}")
	return strings.TrimSpace(out)
}

func TestPopupTwoClientsCancelKeepsFocus(t *testing.T) {
	env := support.NewEnv(t)
	repoA := env.NewRepo("popA")
	repoB := env.NewRepo("popB")
	env.RunCLI(t, []string{"project", "add", repoA}, support.CLIOptions{})
	env.RunCLI(t, []string{"project", "add", repoB}, support.CLIOptions{})
	wsA := workspaceIDByPath(t, env, repoA)
	wsB := workspaceIDByPath(t, env, repoB)

	rA, _, _ := env.RunCLI(t, []string{"open", wsA, "--background"}, support.CLIOptions{Socket: env.Socket1})
	aRes := openResult(t, rA)
	rB, _, _ := env.RunCLI(t, []string{"open", wsB, "--background"}, support.CLIOptions{Socket: env.Socket1})
	bRes := openResult(t, rB)

	// Put client1 in session A, client2 in session B initially.
	ttys := startPTYClients(t, env, env.Socket1, aRes.SessionID)
	c1, c2 := ttys[0], ttys[1]
	env.MustTmux(env.Socket1, "switch-client", "-c", c2, "-t", bRes.SessionID)
	s1Before, p1Before := support.ClientSessionPane(env, env.Socket1, c1)
	s2Before, p2Before := support.ClientSessionPane(env, env.Socket1, c2)

	mgBin := support.Binary(t)
	driverPath := filepath.Join(env.Root, "select_in_popup.py")
	os.WriteFile(driverPath, []byte(inPopupSelectScript), 0o644)

	// 1. Open real pick TUI popup for client1 and close it via display-popup -C (cancel): focus unchanged for both clients.
	popCmd := exec.Command("tmux", "-S", env.Socket1, "display-popup", "-c", c1, "-E", "-d", repoA, "-w", "90%", "-h", "80%",
		"'"+mgBin+"' --socket '"+env.Socket1+"' --state-dir '"+env.StateDir+"' --cwd '"+repoA+"' pick --client '"+c1+"'")
	popCmd.Env = env.BaseEnv()
	if err := popCmd.Start(); err != nil {
		t.Fatalf("start popup: %v", err)
	}
	// Wait until client popup exists / process running: poll tmux display-popup info via list-clients popup or give bounded condition on client activity.
	waitFor(t, "popup process active on socket", func() bool {
		out, _, code := env.Tmux(env.Socket1, "list-panes", "-a", "-F", "#{pane_id}")
		return code == 0 && out != ""
	})
	// Close popup explicitly.
	env.MustTmux(env.Socket1, "display-popup", "-C", "-c", c1)
	doneCh := make(chan error, 1)
	go func() { doneCh <- popCmd.Wait() }()
	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		popCmd.Process.Kill()
	}

	s1After, p1After := support.ClientSessionPane(env, env.Socket1, c1)
	s2After, p2After := support.ClientSessionPane(env, env.Socket1, c2)
	if s1After != s1Before || p1After != p1Before || s2After != s2Before || p2After != p2Before {
		t.Fatalf("popup cancel changed client focus: c1 %s/%s -> %s/%s; c2 %s/%s -> %s/%s",
			s1Before, p1Before, s1After, p1After, s2Before, p2Before, s2After, p2After)
	}

	// 2. Real pick popup for client1 selects B branch -> TUI open switches ONLY client1 to B, client2 stays put.
	bInfo := strings.TrimSpace(env.MustTmux(env.Socket1, "display-message", "-p", "-t", bRes.SessionID, "#{@muxgrove_path}"))
	bBase := filepath.Base(bInfo)
	// Query is bBase (path base); row marker "main " (branch) only appears once item rows render.
	popLog := filepath.Join(env.Root, "popup2.log")
	shellCmd := "python3 '" + driverPath + "' 'main ' '" + mgBin + "' --socket '" + env.Socket1 + "' --state-dir '" + env.StateDir + "' --cwd '" + repoB + "' pick --client '" + c1 + "' --query '" + bBase + "' > '" + popLog + "' 2>&1"

	cmd2 := exec.Command("tmux", "-S", env.Socket1, "display-popup", "-c", c1, "-E", "-d", repoA, "-w", "90%", "-h", "80%", shellCmd)
	cmd2.Env = env.BaseEnv()
	out2, err2 := cmd2.CombinedOutput()
	if err2 != nil {
		lb, _ := os.ReadFile(popLog)
		t.Fatalf("popup select TUI failed: %v\nouter=%s\nlog=%s", err2, out2, lb)
	}

	s1Final, _ := support.ClientSessionPane(env, env.Socket1, c1)
	s2Final, _ := support.ClientSessionPane(env, env.Socket1, c2)
	if s1Final != bRes.SessionID {
		t.Fatalf("popup select did not switch client1 to B: got %s want %s (name %s)", s1Final, bRes.SessionID, sessionNameForSessionID(t, env, env.Socket1, s1Final))
	}
	if s2Final != s2Before {
		t.Fatalf("client2 session changed during client1 popup action: %s want %s", s2Final, s2Before)
	}
}
