package support

import (
	"io"
	"os/exec"
	"strings"
	"time"
)

// ControlClient is a detached tmux control-mode client attached to a specific session.
type ControlClient struct {
	Name  string
	Proc  *exec.Cmd
	stdin io.WriteCloser
}

// NewControlClient attaches a control-mode client to session and returns its client_name.
func (e *Env) NewControlClient(socket, session string) *ControlClient {
	e.T.Helper()
	cmd := exec.Command("tmux", "-S", socket, "-C", "attach-session", "-t", session)
	cmd.Env = e.BaseEnv()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		e.T.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		e.T.Fatalf("stdout pipe: %v", err)
	}
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		e.T.Fatalf("start control client: %v", err)
	}
	go io.Copy(io.Discard, stdout)
	if stderr != nil {
		go io.Copy(io.Discard, stderr)
	}
	var name string
	deadline := time.Now().Add(3 * time.Second)
	// Identify via client_pid matching our process PID.
	for time.Now().Before(deadline) {
		out := e.MustTmux(socket, "list-clients", "-F", "#{client_name} #{client_pid}")
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[1] == itoa(cmd.Process.Pid) {
				name = fields[0]
				break
			}
		}
		if name != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if name == "" {
		cmd.Process.Kill()
		e.T.Fatalf("could not determine client_name for pid %d", cmd.Process.Pid)
	}
	cc := &ControlClient{Name: name, Proc: cmd, stdin: stdin}
	e.T.Cleanup(func() { cc.Close() })
	return cc
}

func itoa(n int) string {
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

func (cc *ControlClient) Close() {
	if cc.stdin != nil {
		cc.stdin.Close()
	}
	if cc.Proc != nil && cc.Proc.Process != nil {
		_ = cc.Proc.Process.Kill()
		_, _ = cc.Proc.Process.Wait()
	}
}

func (cc *ControlClient) Send(line string) {
	io.WriteString(cc.stdin, line+"\n")
}

// ClientSessionPane returns session_id and pane_id for a client on socket.
func ClientSessionPane(e *Env, socket, client string) (sessID, paneID string) {
	out := e.MustTmux(socket, "list-clients", "-F", "#{client_name}\t#{session_id}\t#{window_id}\t#{pane_id}")
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) >= 4 && parts[0] == client {
			return parts[1], parts[3]
		}
	}
	return "", ""
}

// ClientWindow returns window_id for a client on socket.
func ClientWindow(e *Env, socket, client string) string {
	out := e.MustTmux(socket, "list-clients", "-F", "#{client_name}\t#{window_id}")
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) >= 2 && parts[0] == client {
			return parts[1]
		}
	}
	return ""
}
