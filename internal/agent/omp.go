package agent

import "strings"

type OMPProvider struct{}

func (OMPProvider) Name() string { return "omp" }

func (OMPProvider) Capabilities() Capabilities {
	return Capabilities{
		Name: "omp", Binary: "omp", BinaryAvailable: binaryAvailable("omp"),
		SupportsPromptArg: true, PromptInArgv: true,
		SupportsResumeID: true, SupportsContinue: true,
		PromptVisibilityNote: "Initial task is passed as a single argv element to omp and is visible in process arguments while that process runs; task text is never stored in SQLite or logs.",
	}
}

func (OMPProvider) LaunchCommand(prompt string, binOverride string) []string {
	bin := "omp"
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

func (OMPProvider) ResumeCommand(conversationID string, binOverride string) ([]string, error) {
	if !validConversationID(conversationID) {
		return nil, errInvalidConversationID
	}
	bin := "omp"
	if binOverride != "" {
		bin = binOverride
	}
	return []string{bin, "--resume=" + conversationID}, nil
}

func (OMPProvider) NewCommand(binOverride string) []string {
	if binOverride != "" {
		return []string{binOverride}
	}
	return []string{"omp"}
}
