package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"muxgrove/internal/cli"
)

type Client struct {
	Socket string
	Env    []string
	Bin    string
}

type RunResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

func NewClient(socket string, env []string) *Client {
	if env == nil {
		env = cli.CleanEnv(os.Environ())
	}
	return &Client{Socket: socket, Env: env, Bin: "tmux"}
}

func (c *Client) Available() bool {
	_, err := exec.LookPath(c.Bin)
	return err == nil
}

func (c *Client) Run(ctx context.Context, args ...string) (RunResult, error) {
	bin := c.Bin
	if bin == "" {
		bin = "tmux"
	}
	if _, err := exec.LookPath(bin); err != nil {
		return RunResult{ExitCode: -1}, cli.NewError(cli.CodeDependencyMissing, "tmux binary not found in PATH", cli.ExitDependency)
	}
	full := make([]string, 0, len(args)+2)
	full = append(full, "-S", c.Socket)
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, bin, full...)
	cmd.Env = c.Env
	cmd.Stdin = nil
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := RunResult{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: 0}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.ExitCode = ee.ExitCode()
			return res, nil
		}
		return res, err
	}
	return res, nil
}

func (c *Client) RunChecked(ctx context.Context, args ...string) (string, error) {
	res, err := c.Run(ctx, args...)
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("tmux %s failed (%d): %s", strings.Join(args, " "), res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	return strings.TrimRight(res.Stdout, "\n"), nil
}

func (c *Client) ServerRunning(ctx context.Context) bool {
	if !c.Available() {
		return false
	}
	res, err := c.Run(ctx, "list-sessions", "-F", "#{session_id}")
	return err == nil && res.ExitCode == 0
}
