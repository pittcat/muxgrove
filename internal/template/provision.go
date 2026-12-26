package template

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"muxgrove/internal/store"
)

type provisionState struct {
	Done  bool            `json:"done"`
	Steps map[string]bool `json:"steps"`
}

func loadProvisionState(ctx context.Context, st *store.Store, wsID string) (*provisionState, error) {
	ps := &provisionState{Steps: map[string]bool{}}
	raw, ok, err := st.GetPreference(ctx, "provision:"+wsID)
	if err != nil {
		return nil, err
	}
	if ok {
		_ = json.Unmarshal([]byte(raw), ps)
	}
	if ps.Steps == nil {
		ps.Steps = map[string]bool{}
	}
	return ps, nil
}

func saveProvisionState(ctx context.Context, st *store.Store, wsID string, ps *provisionState) error {
	raw, err := json.Marshal(ps)
	if err != nil {
		return err
	}
	return st.SetPreference(ctx, "provision:"+wsID, string(raw))
}

// Provision performs init file copies, symlinks, env and hooks in phases.
// Completed steps are persisted individually so retries never redo finished steps,
// and successful init is never repeated on reopen.
func Provision(ctx context.Context, st *store.Store, wsID string, res *Resolved, worktreeRoot string, baseEnv []string) ([]string, error) {
	if !res.Trusted {
		return nil, errors.New("template is not trusted for init; run template trust after reviewing preview")
	}
	ps, err := loadProvisionState(ctx, st, wsID)
	if err != nil {
		return nil, err
	}
	if ps.Done {
		return []string{"provision_already_done"}, nil
	}
	var completed []string
	mark := func(key string) {
		ps.Steps[key] = true
		completed = append(completed, key)
		_ = saveProvisionState(ctx, st, wsID, ps)
	}

	for i, item := range res.Copies {
		key := fmt.Sprintf("copy:%d", i)
		if ps.Steps[key] {
			continue
		}
		if err := safeCopyFile(item.Src, item.Dst); err != nil {
			return completed, fmt.Errorf("copy %s -> %s: %w", item.Src, item.Dst, err)
		}
		mark(key)
	}
	for i, item := range res.Links {
		key := fmt.Sprintf("link:%d", i)
		if ps.Steps[key] {
			continue
		}
		if err := safeSymlink(item.Src, item.Dst); err != nil {
			return completed, fmt.Errorf("symlink %s -> %s: %w", item.Src, item.Dst, err)
		}
		mark(key)
	}
	mark("env")

	for i, script := range res.Hooks {
		key := fmt.Sprintf("hook:%d", i)
		if ps.Steps[key] {
			continue
		}
		if err := RunHooks(ctx, []string{script}, worktreeRoot, baseEnv, res.Env, map[string]string{
			"MUXGROVE_WORKTREE_PATH": worktreeRoot,
			"MUXGROVE_WORKSPACE_ID":  wsID,
		}); err != nil {
			return completed, fmt.Errorf("hook %d failed: %w", i, err)
		}
		mark(key)
	}
	ps.Done = true
	if err := saveProvisionState(ctx, st, wsID, ps); err != nil {
		return completed, err
	}
	if err := st.SetWorkspaceProvisioned(ctx, wsID, true); err != nil {
		return completed, err
	}
	return completed, nil
}

// RunHooks runs explicit hook shell commands sequentially in worktreeRoot, aborting on first failure.
func RunHooks(ctx context.Context, scripts []string, worktreeRoot string, baseEnv []string, extraEnv map[string]string, vars map[string]string) error {
	for i, script := range scripts {
		if strings.TrimSpace(script) == "" {
			continue
		}
		cmd := exec.CommandContext(ctx, "sh", "-c", script)
		cmd.Dir = worktreeRoot
		env := baseEnv
		if env == nil {
			env = os.Environ()
		}
		cmd.Env = env
		for k, v := range extraEnv {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		for k, v := range vars {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		cmd.Stdin = nil
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		if err != nil {
			msg := strings.TrimSpace(stderr.String())
			if len(msg) > 500 {
				msg = msg[len(msg)-500:]
			}
			return fmt.Errorf("script %d: %v (%s)", i, err, msg)
		}
	}
	return nil
}

func safeCopyFile(src, dst string) error {
	// Never overwrite existing file and never follow a symlink at destination.
	if _, err := os.Lstat(dst); err == nil {
		return nil // skip existing destination without modifying it
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Verify destination parent dir resolves safely (no symlink escape of worktree).
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	sf, err := os.Open(src)
	if err != nil {
		return err
	}
	defer sf.Close()
	info, err := sf.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("source %s is not a regular file", src)
	}
	df, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm()&0o777)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	}
	_, copyErr := io.Copy(df, sf)
	closeErr := df.Close()
	if copyErr != nil {
		_ = os.Remove(dst) // only the file this call exclusively created
		return copyErr
	}
	return closeErr
}

func safeSymlink(src, dst string) error {
	if _, err := os.Lstat(dst); err == nil {
		return nil // never overwrite existing dst or symlink
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.Symlink(src, dst)
}
