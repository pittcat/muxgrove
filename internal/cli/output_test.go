package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestSuccessEnvelopeSingleJSONDocument(t *testing.T) {
	var buf bytes.Buffer
	env := NewEnvelope("list", map[string]any{"items": []string{"a"}})
	if err := WriteJSON(&buf, env); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&buf)
	var got map[string]any
	if err := dec.Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got["version"] != float64(1) || got["ok"] != true {
		t.Fatalf("unexpected envelope: %v", got)
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		t.Fatalf("expected exactly one JSON document, got extra: %v", extra)
	}
}

func TestErrorEnvelopeCodesAndPhases(t *testing.T) {
	err := &AppError{
		Code:    CodeConflict,
		Message: "branch checked out elsewhere",
		Phase:   "git_create",
		Partial: true,
		Details: map[string]any{"path": "/tmp/wt"},
	}
	env, code := ErrorEnvelope("new", err)
	if code != ExitConflict {
		t.Fatalf("expected conflict exit %d, got %d", ExitConflict, code)
	}
	if env.OK || env.Error == nil || env.Error.Phase != "git_create" || env.Phase != "git_create" {
		t.Fatalf("unexpected error envelope: %+v", env)
	}
	b, _ := json.Marshal(env)
	if !strings.Contains(string(b), `"branch checked out elsewhere"`) {
		t.Fatalf("missing message: %s", b)
	}

	plain := errors.New("boom")
	_, pCode := ErrorEnvelope("open", plain)
	if pCode != ExitInternal {
		t.Fatalf("expected internal exit, got %d", pCode)
	}
}

func TestExitCodeMapping(t *testing.T) {
	cases := map[string]int{
		CodeInvalidInput:        ExitInvalid,
		CodeConflict:            ExitConflict,
		CodeConfirmationRequire: ExitConflict,
		CodeDependencyMissing:   ExitDependency,
		CodePartial:             ExitPartial,
	}
	for c, want := range cases {
		if got := exitForCode(c); got != want {
			t.Errorf("exitForCode(%s)=%d want %d", c, got, want)
		}
	}
}

func TestCleanEnvStripsTmux(t *testing.T) {
	in := []string{"PATH=/bin", "TMUX=/tmp/sock,1,0", "TMUX_TMPDIR=/tmp", "HOME=/h"}
	out := CleanEnv(in)
	joined := strings.Join(out, "\n")
	if strings.Contains(joined, "TMUX") {
		t.Fatalf("TMUX vars not stripped: %v", out)
	}
	if SocketFromTmuxEnv(in) != "/tmp/sock" {
		t.Fatalf("SocketFromTmuxEnv failed: %q", SocketFromTmuxEnv(in))
	}
}
