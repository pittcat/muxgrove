package template

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuiltinTemplatesValid(t *testing.T) {
	for _, name := range []string{"minimal", "claude", "codex", "multi-agent", "omp"} {
		r, err := Resolve(name, ResolveOptions{WorktreePath: t.TempDir()})
		if err != nil {
			t.Fatalf("builtin %s invalid: %v", name, err)
		}
		if !r.Trusted || r.Source != "builtin" {
			t.Fatalf("builtin should be trusted: %+v", r)
		}
		if len(r.Panes) == 0 {
			t.Fatalf("builtin %s has no panes", name)
		}
	}
}

func TestValidationRejectsBadGraphsAndEscapes(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	// Symlink inside root pointing outside.
	if err := os.Symlink(outside, filepath.Join(root, "escape-link")); err != nil {
		t.Fatal(err)
	}

	cases := map[string]string{
		"duplicate role": `
[[windows]]
name = "w"
[[windows.panes]]
role = "a"
[[windows.panes]]
role = "a"
[windows.panes.split]
target = "a"
direction = "right"
`,
		"multiple focus": `
[[windows]]
name = "w"
[[windows.panes]]
role = "a"
focus = true
[[windows.panes]]
role = "b"
focus = true
[windows.panes.split]
target = "a"
`,
		"forward/cyclic split": `
[[windows]]
name = "w"
[[windows.panes]]
role = "first"
[[windows.panes]]
role = "a"
[windows.panes.split]
target = "later"
[[windows.panes]]
role = "later"
[windows.panes.split]
target = "a"
`,
		"first pane split": `
[[windows]]
name = "w"
[[windows.panes]]
role = "a"
[windows.panes.split]
target = "editor"
`,
		"cwd traversal": `
[[windows]]
name = "w"
[[windows.panes]]
role = "a"
cwd = "../outside"
`,
		"cwd symlink escape": `
[[windows]]
name = "w"
[[windows.panes]]
role = "a"
cwd = "escape-link"
`,
		"bad direction": `
[[windows]]
name = "w"
[[windows.panes]]
role = "a"
[[windows.panes]]
role = "b"
[windows.panes.split]
target = "a"
direction = "diagonal"
`,
	}
	for name, tomlText := range cases {
		dir := t.TempDir()
		p := filepath.Join(dir, "t.toml")
		os.WriteFile(p, []byte(tomlText), 0o644)
		_, err := Resolve("t", ResolveOptions{WorktreePath: root, ExplicitPath: p})
		if err == nil {
			t.Errorf("expected error for %s, got nil", name)
		}
	}
	_ = outside
}

func TestWholeTemplateOverrideAndProjectTrustDigest(t *testing.T) {
	root := t.TempDir()
	cfgDir := t.TempDir()
	// User config overrides claude with a single-pane layout; no editor pane inherited.
	userTOML := `
[templates.claude]
[[templates.claude.windows]]
name = "only"
[[templates.claude.windows.panes]]
role = "claude"
command = ["claude"]
`
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(userTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := Resolve("claude", ResolveOptions{WorktreePath: root, ConfigDir: cfgDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Panes) != 1 || r.Panes[0].Role != "claude" || r.Source != "user" {
		t.Fatalf("user override should replace whole template, got %+v", r)
	}

	// Project config requires trust digest match.
	projTOML := `
default_template = "projflow"
[templates.projflow]
[[templates.projflow.windows]]
name = "w"
[[templates.projflow.windows.panes]]
role = "custom"
command = ["sleep", "600"]
`
	pPath := filepath.Join(root, ".muxgrove.toml")
	os.WriteFile(pPath, []byte(projTOML), 0o644)
	r1, err := Resolve("", ResolveOptions{WorktreePath: root, ConfigDir: cfgDir})
	if err != nil {
		t.Fatal(err)
	}
	if r1.Trusted || r1.Name != "projflow" || r1.ProjectDigest == "" {
		t.Fatalf("expected untrusted project template with digest, got %+v", r1)
	}
	// Same digest -> trusted.
	r2, err := Resolve("projflow", ResolveOptions{WorktreePath: root, ConfigDir: cfgDir, TrustedDigest: r1.ProjectDigest})
	if err != nil || !r2.Trusted {
		t.Fatalf("expected trusted with matching digest: %v %+v", err, r2)
	}
	// Modify config -> digest changes -> untrusted again.
	os.WriteFile(pPath, []byte(strings.ReplaceAll(projTOML, "sleep", "sh")), 0o644)
	r3, err := Resolve("projflow", ResolveOptions{WorktreePath: root, ConfigDir: cfgDir, TrustedDigest: r1.ProjectDigest})
	if err != nil || r3.Trusted {
		t.Fatalf("changed project config must require re-trust: %v %+v", err, r3)
	}
}

func TestMultiAgentAndOMPBuiltinLayouts(t *testing.T) {
	r, err := Resolve("multi-agent", ResolveOptions{WorktreePath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Windows) != 1 || len(r.Panes) != 3 {
		t.Fatalf("multi-agent should be single-window 3-pane, got windows=%v panes=%d", r.Windows, len(r.Panes))
	}
	byRole := map[string]ResolvedPane{}
	for _, p := range r.Panes {
		if p.WindowIndex != 0 {
			t.Fatalf("pane %s leaked into window index %d", p.Role, p.WindowIndex)
		}
		byRole[p.Role] = p
	}
	ed, okE := byRole["editor"]
	cl, okC := byRole["claude"]
	cx, okX := byRole["codex"]
	if !okE || !okC || !okX || ed.Provider != "" || cl.Provider != "claude" || cx.Provider != "codex" {
		t.Fatalf("unexpected multi-agent panes: %+v", byRole)
	}
	if r.FocusRole != "editor" || !ed.Focus {
		t.Fatalf("editor should be focused role: %+v", r.FocusRole)
	}
	if cl.SplitTarget != "editor" || cl.Direction != "right" || cl.Size != 45 {
		t.Fatalf("claude split spec wrong: %+v", cl)
	}
	if cx.SplitTarget != "claude" || cx.Direction != "down" || cx.Size != 50 {
		t.Fatalf("codex split spec wrong: %+v", cx)
	}

	om, err := Resolve("omp", ResolveOptions{WorktreePath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if len(om.Windows) != 1 || len(om.Panes) != 2 || om.Panes[1].Provider != "omp" || om.Panes[1].Role != "omp" || om.Panes[1].SplitTarget != "editor" {
		t.Fatalf("omp builtin layout wrong: %+v", om)
	}
	found := false
	for _, n := range BuiltinNames() {
		if n == "omp" {
			found = true
		}
	}
	if !found {
		t.Fatalf("BuiltinNames missing omp: %v", BuiltinNames())
	}
}
