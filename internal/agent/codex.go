package agent

import (
	"errors"
	"os/exec"
	"strings"
	"unicode"
)

type CodexProvider struct{}

func (CodexProvider) Name() string { return "codex" }

func (CodexProvider) Capabilities() Capabilities {
	return Capabilities{
		Name: "codex", Binary: "codex", BinaryAvailable: binaryAvailable("codex"),
		SupportsPromptArg: true, PromptInArgv: true,
		SupportsResumeID: true, SupportsContinue: true,
		PromptVisibilityNote: "Initial task is passed as a single argv element to codex and is visible in process arguments while that process runs; task text is never stored in SQLite or logs.",
	}
}

func (CodexProvider) LaunchCommand(prompt string, binOverride string) []string {
	bin := "codex"
	if binOverride != "" {
		bin = binOverride
	}
	args := []string{bin}
	if prompt != "" {
		if strings.HasPrefix(prompt, "-") {
			args = append(args, "--")
		}
		args = append(args, prompt)
	}
	return args
}

func (CodexProvider) ResumeCommand(conversationID string, binOverride string) ([]string, error) {
	if !validConversationID(conversationID) {
		return nil, errInvalidConversationID
	}
	bin := "codex"
	if binOverride != "" {
		bin = binOverride
	}
	return []string{bin, "resume", conversationID}, nil
}

func (CodexProvider) NewCommand(binOverride string) []string {
	if binOverride != "" {
		return []string{binOverride}
	}
	return []string{"codex"}
}

var errInvalidConversationID = errors.New("invalid or empty conversation ID")

func validConversationID(id string) bool {
	if id == "" || len(id) > 200 || strings.HasPrefix(id, "-") {
		return false
	}
	for _, r := range id {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func binaryAvailable(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}
