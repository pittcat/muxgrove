package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Context struct {
	JSON           bool
	NonInteractive bool
	Socket         string // explicit -S socket path (resolved)
	SocketExplicit bool
	Client         string // tmux client id or tty name when known
	Pane           string // tmux pane id when known
	StateDir       string // database, locks, runtime metadata
	ConfigPath     string // explicit project/user TOML config override
	WorkDir        string // working directory for git discovery
	HomeDir        string
	Env            []string
	Template       string
	Provider       string
	Placement      string // "" or "session" (default) | "window"
}

func DefaultStateDir(home string) string {
	if d := os.Getenv("MUXGROVE_STATE_DIR"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "muxgrove")
	}
	return filepath.Join(home, ".local", "share", "muxgrove")
}

func CleanEnv(env []string) []string {
	if env == nil {
		env = os.Environ()
	}
	lcAll := ""
	lang := ""
	var kept []string
	for _, kv := range env {
		if strings.HasPrefix(kv, "TMUX=") || strings.HasPrefix(kv, "TMUX_TMPDIR=") {
			continue
		}
		if strings.HasPrefix(kv, "LC_ALL=") {
			lcAll = strings.TrimPrefix(kv, "LC_ALL=")
		}
		if strings.HasPrefix(kv, "LANG=") {
			lang = strings.TrimPrefix(kv, "LANG=")
		}
		kept = append(kept, kv)
	}
	effective := lcAll
	if effective == "" {
		effective = lang
	}
	out := dedupEnv(kept)
	if isUTF8Locale(effective) {
		return out
	}
	filtered := out[:0]
	for _, kv := range out {
		if strings.HasPrefix(kv, "LC_ALL=") {
			continue
		}
		filtered = append(filtered, kv)
	}
	return append(filtered, "LC_ALL=en_US.UTF-8")
}

func isUTF8Locale(v string) bool {
	u := strings.ToLower(v)
	return strings.Contains(u, "utf-8") || strings.Contains(u, "utf8")
}

func SocketFromTmuxEnv(env []string) string {
	for _, kv := range env {
		if strings.HasPrefix(kv, "TMUX=") {
			val := strings.TrimPrefix(kv, "TMUX=")
			parts := strings.Split(val, ",")
			if len(parts) >= 1 && parts[0] != "" {
				return parts[0]
			}
		}
	}
	return ""
}

func (c *Context) EnsureDefaults() error {
	env := c.Env
	if env == nil {
		env = os.Environ()
	}
	home := c.HomeDir
	if home == "" {
		home = os.Getenv("HOME")
		if home == "" {
			home = envValue(env, "HOME")
		}
	}
	if home == "" {
		return NewError(CodeInternal, "cannot determine HOME", ExitInternal)
	}
	c.HomeDir = home
	if c.StateDir == "" {
		c.StateDir = DefaultStateDir(home)
	}
	if err := os.MkdirAll(c.StateDir, 0o700); err != nil {
		return err
	}
	if c.WorkDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		c.WorkDir = wd
	}
	if c.Socket == "" {
		if s := SocketFromTmuxEnv(env); s != "" {
			c.Socket = s
		} else if s := envValue(env, "MUXGROVE_SOCKET"); s != "" {
			c.Socket = s
			c.SocketExplicit = true
		} else {
			c.Socket = filepath.Join(c.StateDir, "muxgrove.sock")
		}
	}
	if c.Pane == "" {
		c.Pane = envValue(env, "TMUX_PANE")
	}
	c.Env = CleanEnv(env)
	return nil
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return strings.TrimPrefix(kv, prefix)
		}
	}
	return ""
}

func (c *Context) DatabasePath() string {
	return filepath.Join(c.StateDir, "muxgrove.db")
}

func (c *Context) LockDir() string {
	return filepath.Join(c.StateDir, "locks")
}

func (c *Context) String() string {
	return fmt.Sprintf("socket=%s state=%s cwd=%s", c.Socket, c.StateDir, c.WorkDir)
}

func dedupEnv(env []string) []string {
	idx := map[string]int{}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if pos, exists := idx[key]; exists {
			out[pos] = kv
		} else {
			idx[key] = len(out)
			out = append(out, kv)
		}
	}
	return out
}

func (c *Context) EnvValue(key string) string {
	return envValue(c.Env, key)
}
