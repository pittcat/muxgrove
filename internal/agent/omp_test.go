package agent

import (
	"reflect"
	"strings"
	"testing"
)

func TestOMPProviderCommands(t *testing.T) {
	p := OMPProvider{}
	if p.Name() != "omp" {
		t.Fatalf("provider name = %q", p.Name())
	}
	caps := p.Capabilities()
	if caps.Binary != "omp" || !caps.SupportsPromptArg || !caps.PromptInArgv || !caps.SupportsResumeID || !caps.SupportsContinue {
		t.Fatalf("unexpected omp capabilities: %+v", caps)
	}
	if got := p.LaunchCommand("", ""); !reflect.DeepEqual(got, []string{"omp"}) {
		t.Fatalf("empty prompt argv = %#v", got)
	}
	task := "中文任务 处理 --x 'q'"
	if got := p.LaunchCommand(task, ""); !reflect.DeepEqual(got, []string{"omp", task}) {
		t.Fatalf("prompt argv = %#v", got)
	}
	if got := p.LaunchCommand("-leading-flag", "/custom/omp"); !reflect.DeepEqual(got, []string{"/custom/omp", "--", "-leading-flag"}) {
		t.Fatalf("leading dash argv = %#v", got)
	}
	gotResume, err := p.ResumeCommand("sess_123-ABC", "/custom/omp")
	if err != nil || !reflect.DeepEqual(gotResume, []string{"/custom/omp", "--resume=sess_123-ABC"}) {
		t.Fatalf("resume argv = %#v err=%v", gotResume, err)
	}
	for _, bad := range []string{"", "a b", "-lead", strings.Repeat("x", 201)} {
		if _, err := p.ResumeCommand(bad, ""); err == nil {
			t.Fatalf("expected invalid conversation id error for %q", bad)
		}
	}
	if got := p.NewCommand(""); !reflect.DeepEqual(got, []string{"omp"}) {
		t.Fatalf("new command = %#v", got)
	}
	if got := p.NewCommand("/x/omp"); !reflect.DeepEqual(got, []string{"/x/omp"}) {
		t.Fatalf("new override command = %#v", got)
	}
}
