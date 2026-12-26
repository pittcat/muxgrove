package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type WorktreeStatus struct {
	TrackedDirty   []string `json:"tracked_dirty"`
	Untracked      []string `json:"untracked"`
	Ignored        []string `json:"ignored"`
	TrackedCount   int      `json:"tracked_count"`
	UntrackedCount int      `json:"untracked_count"`
	IgnoredCount   int      `json:"ignored_count"`
	Clean          bool     `json:"clean"`
	Digest         string   `json:"digest"`
}

// StatusSnapshot captures tracked changes, untracked files and ignored files.
// Digest covers status porcelain and individual untracked/ignored file sizes and mtimes
// so a new file written inside an ignored directory also invalidates confirmations.
func (g *Git) StatusSnapshot(ctx context.Context, worktreePath string) (WorktreeStatus, error) {
	ws := WorktreeStatus{}
	out, _, err := g.Run(ctx, worktreePath, "status", "--porcelain=v1", "-z", "--ignored=traditional", "--untracked-files=all")
	if err != nil {
		return ws, err
	}
	tokens := strings.Split(out, "\x00")
	var rawParts []string
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "" {
			continue
		}
		rawParts = append(rawParts, tok)
		if len(tok) < 4 {
			continue
		}
		code := tok[:2]
		p := tok[3:]
		switch {
		case code == "!!":
			ws.Ignored = append(ws.Ignored, p)
		case code == "??":
			ws.Untracked = append(ws.Untracked, p)
		default:
			ws.TrackedDirty = append(ws.TrackedDirty, p)
			// Renames carry second path token.
			if code[0] == 'R' || code[1] == 'R' {
				if i+1 < len(tokens) && tokens[i+1] != "" {
					i++
					rawParts = append(rawParts, tokens[i])
				}
			}
		}
	}
	ws.TrackedCount = len(ws.TrackedDirty)
	ws.UntrackedCount = len(ws.Untracked)
	ws.IgnoredCount = len(ws.Ignored)
	ws.Clean = ws.TrackedCount == 0 && ws.UntrackedCount == 0 && ws.IgnoredCount == 0

	// Fingerprint individual untracked/ignored files to detect writes inside ignored dirs.
	h := sha256.New()
	h.Write([]byte(strings.Join(rawParts, "\x00")))
	filesOut, _, ferr := g.Run(ctx, worktreePath, "ls-files", "-z", "--others", "--ignored", "--exclude-standard")
	if ferr == nil {
		fcount := 0
		for _, rel := range strings.Split(filesOut, "\x00") {
			if rel == "" {
				continue
			}
			fcount++
			if fcount > 20000 {
				break
			}
			full := filepath.Join(worktreePath, rel)
			if info, serr := os.Stat(full); serr == nil {
				fmt.Fprintf(h, "\n%s:%d:%d", rel, info.Size(), info.ModTime().UnixNano())
			} else {
				fmt.Fprintf(h, "\n%s:missing", rel)
			}
		}
	}
	ws.Digest = hex.EncodeToString(h.Sum(nil))
	return ws, nil
}

// RemoveWorktree uses plain git worktree remove semantics (never --force).
func (g *Git) RemoveWorktree(ctx context.Context, repoDir, worktreePath string) error {
	_, stderr, err := g.Run(ctx, repoDir, "worktree", "remove", "--", worktreePath)
	if err != nil {
		return fmt.Errorf("git worktree remove refused: %s", strings.TrimSpace(stderr))
	}
	return nil
}

func (g *Git) VerifyGitDir(ctx context.Context, worktreePath string) (string, error) {
	out, _, err := g.Run(ctx, worktreePath, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(out)
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p), nil
	}
	if resolved, rerr := filepath.EvalSymlinks(abs); rerr == nil {
		return resolved, nil
	}
	return filepath.Clean(abs), nil
}
