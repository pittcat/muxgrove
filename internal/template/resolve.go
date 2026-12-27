package template

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"muxgrove/templates"
)

type InitSpec struct {
	Copy      []string          `toml:"copy"`
	Symlink   []string          `toml:"symlink"`
	Env       map[string]string `toml:"env"`
	Hooks     []string          `toml:"hooks"`
	PreStop   []string          `toml:"pre_stop"`
	PreRemove []string          `toml:"pre_remove"`
}

type SplitSpec struct {
	Target    string `toml:"target"`
	Direction string `toml:"direction"`
	Size      int    `toml:"size"`
}

type PaneSpec struct {
	Role     string     `toml:"role"`
	CWD      string     `toml:"cwd"`
	Command  []string   `toml:"command"`
	Provider string     `toml:"provider"`
	Split    *SplitSpec `toml:"split"`
	Focus    bool       `toml:"focus"`
}

type WindowSpec struct {
	Name  string     `toml:"name"`
	Panes []PaneSpec `toml:"panes"`
}

type Template struct {
	Name            string       `toml:"name"`
	DefaultTemplate string       `toml:"default_template"`
	Init            InitSpec     `toml:"init"`
	Windows         []WindowSpec `toml:"windows"`
}

// FileConfig is a TOML document with [templates.<name>] overrides.
type FileConfig struct {
	DefaultTemplate string              `toml:"default_template"`
	Templates       map[string]Template `toml:"templates"`
}

type ResolvedPane struct {
	Role        string   `json:"role"`
	Window      string   `json:"window"`
	WindowIndex int      `json:"window_index"`
	CWD         string   `json:"cwd"` // absolute path after resolution
	Command     []string `json:"command,omitempty"`
	Provider    string   `json:"provider,omitempty"`
	SplitTarget string   `json:"split_target,omitempty"`
	Direction   string   `json:"direction,omitempty"`
	Size        int      `json:"size,omitempty"`
	Focus       bool     `json:"focus"`
}

type ResolvedCopy struct {
	Src string `json:"src"`
	Dst string `json:"dst"`
}

type Resolved struct {
	Name           string            `json:"name"`
	Source         string            `json:"source"` // builtin, user, project, explicit
	ConfigPath     string            `json:"config_path,omitempty"`
	ConfigDigest   string            `json:"config_digest,omitempty"`
	ProjectDigest  string            `json:"project_digest,omitempty"`
	Trusted        bool              `json:"trusted"`
	FocusRole      string            `json:"focus_role,omitempty"`
	Windows        []string          `json:"windows"`
	Panes          []ResolvedPane    `json:"panes"`
	Copies         []ResolvedCopy    `json:"copies"`
	Links          []ResolvedCopy    `json:"links"`
	Env            map[string]string `json:"env,omitempty"`
	Hooks          []string          `json:"hooks,omitempty"`
	PreStopHooks   []string          `json:"pre_stop_hooks,omitempty"`
	PreRemoveHooks []string          `json:"pre_remove_hooks,omitempty"`
}

type ResolveOptions struct {
	WorktreePath   string // target worktree root
	ProjectRoot    string // main project root (for config lookup fallback)
	ConfigDir      string // user config dir override
	ExplicitPath   string // explicit --config path
	TemplateName   string // requested template name
	ProjectDefault string
	TrustedDigest  string // stored trusted digest for project config
}

func BuiltinNames() []string {
	return []string{"minimal", "claude", "codex", "multi-agent", "omp"}
}

func builtinTemplates() (map[string]Template, error) {
	out := map[string]Template{}
	for _, name := range BuiltinNames() {
		b, err := templates.FS.ReadFile(name + ".toml")
		if err != nil {
			return nil, err
		}
		var t Template
		if _, err := toml.Decode(string(b), &t); err != nil {
			return nil, err
		}
		t.Name = name
		out[name] = t
	}
	return out, nil
}

func userConfigPath(configDir string) string {
	if configDir == "" {
		if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
			configDir = filepath.Join(d, "muxgrove")
		} else if h := os.Getenv("HOME"); h != "" {
			configDir = filepath.Join(h, ".config", "muxgrove")
		}
	}
	if configDir == "" {
		return ""
	}
	return filepath.Join(configDir, "config.toml")
}

func digestBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func loadFileTemplates(path string) (map[string]Template, string, string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, "", "", err
	}
	var fc FileConfig
	if _, err := toml.Decode(string(b), &fc); err != nil {
		return nil, "", "", fmt.Errorf("parse TOML %s: %w", path, err)
	}
	// Allow top-level inline template fields (e.g. explicit single-template file with name + windows).
	var single Template
	_, _ = toml.Decode(string(b), &single)
	if fc.Templates == nil {
		fc.Templates = map[string]Template{}
	}
	if len(single.Windows) > 0 {
		name := single.Name
		if name == "" {
			name = strings.TrimSuffix(filepath.Base(path), ".toml")
		}
		single.Name = name
		fc.Templates[name] = single
	}
	return fc.Templates, fc.DefaultTemplate, digestBytes(b), nil
}

// Resolve merges builtin -> user -> project -> explicit by whole-template replacement.
// Pure parsing and path math only: no side effects, no commands run.
func Resolve(name string, opts ResolveOptions) (*Resolved, error) {
	builtins, err := builtinTemplates()
	if err != nil {
		return nil, err
	}
	merged := map[string]Template{}
	for k, v := range builtins {
		merged[k] = v
	}
	defaultName := "minimal"

	userPath := userConfigPath(opts.ConfigDir)
	if userPath != "" {
		if tm, def, _, err := loadFileTemplates(userPath); err == nil {
			for k, v := range tm {
				v.Name = k
				merged[k] = v // whole replacement
			}
			if def != "" {
				defaultName = def
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}

	// Project config search: worktree root then project root .muxgrove.toml.
	projPath := ""
	for _, root := range []string{opts.WorktreePath, opts.ProjectRoot} {
		if root == "" {
			continue
		}
		cand := filepath.Join(root, ".muxgrove.toml")
		if _, err := os.Stat(cand); err == nil {
			projPath = cand
			break
		}
	}
	projDigest := ""
	if projPath != "" {
		tm, def, dig, err := loadFileTemplates(projPath)
		if err != nil {
			return nil, err
		}
		for k, v := range tm {
			v.Name = k
			merged[k] = v
		}
		if def != "" {
			defaultName = def
		}
		projDigest = dig
	}
	if opts.ProjectDefault != "" {
		defaultName = opts.ProjectDefault
	}

	source := "builtin"
	resolvedSourcePath := ""
	cfgDigest := ""
	if opts.ExplicitPath != "" {
		tm, _, dig, err := loadFileTemplates(opts.ExplicitPath)
		if err != nil {
			return nil, err
		}
		for k, v := range tm {
			v.Name = k
			merged[k] = v
		}
		if name == "" {
			for k := range tm {
				name = k
				break
			}
		}
		source = "explicit"
		resolvedSourcePath = opts.ExplicitPath
		cfgDigest = dig
	}
	if name == "" {
		name = defaultName
	}
	if _, ok := merged[name]; ok {
		// Determine source of chosen template if not explicit.
		if source != "explicit" {
			if projPath != "" {
				if tm, _, _, err := loadFileTemplates(projPath); err == nil {
					if _, exists := tm[name]; exists {
						source = "project"
						resolvedSourcePath = projPath
						cfgDigest = projDigest
					}
				}
			}
			if source == "builtin" {
				if userPath != "" {
					if tm, _, _, err := loadFileTemplates(userPath); err == nil {
						if _, exists := tm[name]; exists {
							source = "user"
							resolvedSourcePath = userPath
						}
					}
				}
			}
		}
	}
	t, ok := merged[name]
	if !ok {
		return nil, fmt.Errorf("template %q not found", name)
	}
	t.Name = name

	trusted := source != "project"
	if source == "project" && opts.TrustedDigest != "" && opts.TrustedDigest == projDigest {
		trusted = true
	}

	res, err := validateAndBuild(t, source, resolvedSourcePath, cfgDigest, projDigest, trusted, opts.WorktreePath)
	if err != nil {
		return nil, err
	}
	return res, nil
}

func validateAndBuild(t Template, source, cfgPath, cfgDigest, projDigest string, trusted bool, worktreeRoot string) (*Resolved, error) {
	if len(t.Windows) == 0 {
		return nil, fmt.Errorf("template %s has no windows", t.Name)
	}
	res := &Resolved{
		Name: t.Name, Source: source, ConfigPath: cfgPath,
		ConfigDigest: cfgDigest, ProjectDigest: projDigest,
		Trusted: trusted, Env: t.Init.Env,
		Copies: []ResolvedCopy{}, Links: []ResolvedCopy{},
	}
	rootAbs := worktreeRoot
	if rootAbs == "" {
		rootAbs = "/"
	}
	rootAbs, _ = filepath.Abs(rootAbs)

	checkInside := func(p string) (string, error) {
		if p == "" || p == "." {
			return rootAbs, nil
		}
		abs := p
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(rootAbs, p)
		}
		abs = filepath.Clean(abs)
		rel, err := filepath.Rel(rootAbs, abs)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("path %q escapes worktree root", p)
		}
		// If path exists, verify symlink resolution does not escape worktree.
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			resolvedRoot, _ := filepath.EvalSymlinks(rootAbs)
			if resolvedRoot == "" {
				resolvedRoot = rootAbs
			}
			rRel, rerr := filepath.Rel(resolvedRoot, resolved)
			if rerr != nil || rRel == ".." || strings.HasPrefix(rRel, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("path %q escapes worktree via symlink", p)
			}
		}
		return abs, nil
	}

	seenRoles := map[string]bool{}
	focusCount := 0
	for wi, w := range t.Windows {
		wname := w.Name
		if wname == "" {
			wname = fmt.Sprintf("win-%d", wi+1)
		}
		if len(w.Panes) == 0 {
			return nil, fmt.Errorf("window %q has no panes", wname)
		}
		res.Windows = append(res.Windows, wname)
		rolesThisWindow := map[string]bool{}
		for pi, p := range w.Panes {
			if p.Role == "" {
				return nil, fmt.Errorf("window %q pane %d has empty role", wname, pi)
			}
			if seenRoles[p.Role] {
				return nil, fmt.Errorf("duplicate role %q across template", p.Role)
			}
			seenRoles[p.Role] = true
			if p.Split != nil && pi == 0 {
				return nil, fmt.Errorf("first pane %q of window %q cannot specify a split", p.Role, wname)
			}
			rp := ResolvedPane{Role: p.Role, Window: wname, WindowIndex: wi, Provider: p.Provider, Command: p.Command, Focus: p.Focus}
			if p.CWD == "" {
				rp.CWD = rootAbs
			} else {
				absCWD, err := checkInside(p.CWD)
				if err != nil {
					return nil, err
				}
				rp.CWD = absCWD
			}
			if p.Split != nil {
				target := p.Split.Target
				if target == "" || !rolesThisWindow[target] {
					return nil, fmt.Errorf("split target %q for role %q must already exist earlier in window %q", target, p.Role, wname)
				}
				dir := strings.ToLower(p.Split.Direction)
				switch dir {
				case "", "right", "horizontal", "h":
					rp.Direction = "right"
				case "down", "vertical", "v":
					rp.Direction = "down"
				case "left":
					rp.Direction = "left"
				case "up":
					rp.Direction = "up"
				default:
					return nil, fmt.Errorf("invalid split direction %q", p.Split.Direction)
				}
				if p.Split.Size < 0 || p.Split.Size > 99 || p.Split.Size == 100 {
					return nil, fmt.Errorf("split size %d for role %q out of range (1-99 or 0 for equal)", p.Split.Size, p.Role)
				}
				rp.SplitTarget = target
				rp.Size = p.Split.Size
			}
			if len(p.Command) > 0 {
				for _, a := range p.Command {
					if strings.TrimSpace(a) == "" {
						return nil, fmt.Errorf("role %q has empty command argument", p.Role)
					}
				}
			}
			if p.Provider != "" && p.Provider != "claude" && p.Provider != "codex" && p.Provider != "omp" {
				return nil, fmt.Errorf("unsupported provider %q for role %q (supported: claude, codex, omp)", p.Provider, p.Role)
			}
			if p.Focus {
				focusCount++
				res.FocusRole = p.Role
			}
			rolesThisWindow[p.Role] = true
			res.Panes = append(res.Panes, rp)
		}
	}
	if focusCount > 1 {
		return nil, fmt.Errorf("template %s has %d focused panes; at most one allowed", t.Name, focusCount)
	}

	for _, raw := range t.Init.Copy {
		item, err := parseCopyLink(raw, rootAbs, checkInside)
		if err != nil {
			return nil, err
		}
		res.Copies = append(res.Copies, item)
	}
	for _, raw := range t.Init.Symlink {
		item, err := parseCopyLink(raw, rootAbs, checkInside)
		if err != nil {
			return nil, err
		}
		res.Links = append(res.Links, item)
	}
	res.Hooks = append([]string{}, t.Init.Hooks...)
	res.PreStopHooks = append([]string{}, t.Init.PreStop...)
	res.PreRemoveHooks = append([]string{}, t.Init.PreRemove...)
	_ = bytes.TrimSpace
	return res, nil
}

func parseCopyLink(raw, root string, checkInside func(string) (string, error)) (ResolvedCopy, error) {
	src, dst, hasDst := strings.Cut(raw, ":")
	if !hasDst {
		dst = src
	}
	if src == "" || dst == "" {
		return ResolvedCopy{}, fmt.Errorf("invalid copy/symlink spec %q", raw)
	}
	absSrc := src
	if !filepath.IsAbs(absSrc) {
		absSrc = filepath.Join(root, src)
	}
	absSrc = filepath.Clean(absSrc)
	absDst, err := checkInside(dst)
	if err != nil {
		return ResolvedCopy{}, err
	}
	return ResolvedCopy{Src: absSrc, Dst: absDst}, nil
}

func SplitFlags(direction string) (string, int) {
	switch direction {
	case "right", "":
		return "-h", 0
	case "left":
		return "-h", 1
	case "down":
		return "-v", 0
	case "up":
		return "-v", 1
	}
	return "-h", 0
}
