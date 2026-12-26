package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const ProtocolVersion = 1

const (
	ExitOK         = 0
	ExitInternal   = 1
	ExitInvalid    = 2
	ExitConflict   = 3
	ExitDependency = 4
	ExitPartial    = 5
)

const (
	CodeInvalidInput        = "invalid_input"
	CodeNotFound            = "not_found"
	CodeConflict            = "conflict"
	CodeConfirmationRequire = "confirmation_required"
	CodeDependencyMissing   = "dependency_missing"
	CodePartial             = "partial_success"
	CodeTrustRequired       = "trust_required"
	CodeInternal            = "internal_error"
)

type Action struct {
	Label  string   `json:"label"`
	Action string   `json:"action"`
	Args   []string `json:"args,omitempty"`
}

type ErrorInfo struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Phase   string         `json:"phase,omitempty"`
	Details map[string]any `json:"details,omitempty"`
}

type Envelope struct {
	Version  int            `json:"version"`
	Command  string         `json:"command,omitempty"`
	OK       bool           `json:"ok"`
	Result   any            `json:"result,omitempty"`
	Warnings []string       `json:"warnings"`
	Error    *ErrorInfo     `json:"error,omitempty"`
	Phase    string         `json:"phase,omitempty"`
	Actions  []Action       `json:"actions,omitempty"`
}

type AppError struct {
	Code     string
	Message  string
	Phase    string
	Exit     int
	Partial  bool
	Details  map[string]any
	Result   any
	Actions  []Action
	Warnings []string
	Cause    error
}

func (e *AppError) Error() string {
	if e.Cause != nil {
		return e.Message + ": " + e.Cause.Error()
	}
	return e.Message
}

func (e *AppError) Unwrap() error { return e.Cause }

func NewError(code, msg string, exit int) *AppError {
	return &AppError{Code: code, Message: msg, Exit: exit}
}

func WrapError(err error) *AppError {
	var ae *AppError
	if errors.As(err, &ae) {
		return ae
	}
	return &AppError{Code: CodeInternal, Message: err.Error(), Exit: ExitInternal, Cause: err}
}

func NewEnvelope(command string, result any) Envelope {
	return Envelope{
		Version:  ProtocolVersion,
		Command:  command,
		OK:       true,
		Result:   result,
		Warnings: []string{},
	}
}

func ErrorEnvelope(command string, err error) (Envelope, int) {
	ae := WrapError(err)
	exit := ae.Exit
	if exit == 0 {
		exit = exitForCode(ae.Code)
	}
	env := Envelope{
		Version:  ProtocolVersion,
		Command:  command,
		OK:       false,
		Result:   ae.Result,
		Warnings: nonNilStrings(ae.Warnings),
		Error: &ErrorInfo{
			Code:    ae.Code,
			Message: ae.Message,
			Phase:   ae.Phase,
			Details: ae.Details,
		},
		Phase:   ae.Phase,
		Actions: ae.Actions,
	}
	if ae.Partial && exit == ExitInternal {
		exit = ExitPartial
	}
	return env, exit
}

func exitForCode(code string) int {
	switch code {
	case CodeInvalidInput, CodeNotFound:
		return ExitInvalid
	case CodeConflict, CodeConfirmationRequire, CodeTrustRequired:
		return ExitConflict
	case CodeDependencyMissing:
		return ExitDependency
	case CodePartial:
		return ExitPartial
	default:
		return ExitInternal
	}
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func WriteJSON(w io.Writer, env Envelope) error {
	if env.Version == 0 {
		env.Version = ProtocolVersion
	}
	if env.Warnings == nil {
		env.Warnings = []string{}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(env)
}

func WriteHuman(w io.Writer, env Envelope) {
	if env.OK {
		if env.Result != nil {
			b, err := json.MarshalIndent(env.Result, "", "  ")
			if err == nil {
				fmt.Fprintln(w, string(b))
			}
		}
		for _, warn := range env.Warnings {
			fmt.Fprintln(w, "warning:", warn)
		}
		return
	}
	if env.Error != nil {
		fmt.Fprintf(w, "error [%s]: %s\n", env.Error.Code, env.Error.Message)
	}
}
