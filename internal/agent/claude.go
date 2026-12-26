package agent

import "strings"

type Capabilities struct {
	Name                 string `json:"name"`
	Binary               string `json:"binary"`
	BinaryAvailable      bool   `json:"binary_available"`
	SupportsPromptArg    bool   `json:"supports_prompt_arg"`
	PromptInArgv         bool   `json:"prompt_in_argv"`
	SupportsResumeID     bool   `json:"supports_resume_id"`
	SupportsContinue     bool   `json:"supports_continue"`
	PromptVisibilityNote string `json:"prompt_visibility_note"`
}

type ClaudeProvider struct{}

func (ClaudeProvider) Name() string { return "claude" }

func (ClaudeProvider) Capabilities() Capabilities {
	return Capabilities{
		Name: "claude", Binary: "claude", BinaryAvailable: binaryAvailable("claude"),
		SupportsPromptArg: true, PromptInArgv: true,
		SupportsResumeID: true, SupportsContinue: true,
		PromptVisibilityNote: "Initial task is passed as a single argv element to claude and is visible in process arguments while that process runs; task text is never stored in SQLite or logs.",
	}
}

func (ClaudeProvider) LaunchCommand(prompt string, binOverride string) []string {
	bin := "claude"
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

func (ClaudeProvider) ResumeCommand(conversationID string, binOverride string) ([]string, error) {
	if !validConversationID(conversationID) {
		return nil, errInvalidConversationID
	}
	bin := "claude"
	if binOverride != "" {
		bin = binOverride
	}
	return []string{bin, "--resume", conversationID}, nil
}

func (ClaudeProvider) NewCommand(binOverride string) []string {
	if binOverride != "" {
		return []string{binOverride}
	}
	return []string{"claude"}
}
