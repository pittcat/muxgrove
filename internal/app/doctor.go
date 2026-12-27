package app

import (
	"context"
	"database/sql"
	"os/exec"
	"runtime"
	"strings"
	"time"

	_ "modernc.org/sqlite"
	"muxgrove/internal/cli"
	"muxgrove/internal/tmux"
)

var Version = "0.1.0"

type Capability struct {
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

type DoctorReport struct {
	Version      string                `json:"version"`
	Protocol     int                   `json:"protocol"`
	OS           string                `json:"os"`
	Arch         string                `json:"arch"`
	Socket       string                `json:"socket"`
	StateDir     string                `json:"state_dir"`
	Degraded     bool                  `json:"degraded"`
	Capabilities map[string]Capability `json:"capabilities"`
}

func probeVersion(ctx context.Context, name string, args ...string) Capability {
	path, err := exec.LookPath(name)
	if err != nil {
		return Capability{Available: false, Detail: "not found in PATH"}
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, path, args...)
	cmd.Env = cli.CleanEnv(nil)
	out, err := cmd.Output()
	if err != nil {
		return Capability{Available: true, Detail: "version probe failed: " + err.Error()}
	}
	line := strings.TrimSpace(string(out))
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	return Capability{Available: true, Version: line, Detail: path}
}

func RunDoctor(ctx context.Context, cctx *cli.Context) (DoctorReport, []string) {
	rep := DoctorReport{
		Version:      Version,
		Protocol:     cli.ProtocolVersion,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		Socket:       cctx.Socket,
		StateDir:     cctx.StateDir,
		Capabilities: map[string]Capability{},
	}
	rep.Capabilities["git"] = probeVersion(ctx, "git", "--version")
	rep.Capabilities["tmux"] = probeVersion(ctx, "tmux", "-V")
	rep.Capabilities["nvim"] = probeVersion(ctx, "nvim", "--version")
	rep.Capabilities["claude"] = probeVersion(ctx, "claude", "--version")
	rep.Capabilities["codex"] = probeVersion(ctx, "codex", "--version")
	rep.Capabilities["omp"] = probeVersion(ctx, "omp", "--version")

	tc := tmux.NewClient(cctx.Socket, cctx.Env)
	tc.Socket = cctx.Socket
	rep.Capabilities["tmux_server"] = Capability{
		Available: tc.ServerRunning(ctx),
		Detail:    cctx.Socket,
	}

	var warnings []string
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		rep.Capabilities["sqlite"] = Capability{Available: false, Detail: err.Error()}
	} else {
		defer db.Close()
		var one int
		err = db.QueryRow("SELECT 1").Scan(&one)
		rep.Capabilities["sqlite"] = Capability{Available: err == nil && one == 1, Version: "modernc.org/sqlite"}
	}

	if !rep.Capabilities["tmux"].Available {
		rep.Degraded = true
		warnings = append(warnings, "tmux is not installed: session navigation and popup features are unavailable")
	}
	if !rep.Capabilities["git"].Available {
		rep.Degraded = true
		warnings = append(warnings, "git is not installed: worktree operations are unavailable")
	}
	return rep, warnings
}
