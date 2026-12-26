package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"muxgrove/internal/cli"
)

// Service holds shared dependencies for CLI, TUI and hooks.
type Service struct {
	// populated incrementally by units; kept as a struct so tests and TUI share one entry point.
}

type Invocation struct {
	Args     []string // subcommand arguments after global flags
	Command  string   // first element of Args
	Service  *Service
	Ctx      *cli.Context
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer
	Handlers map[string]HandlerFunc
}

type HandlerFunc func(ctx context.Context, inv *Invocation) (result any, warnings []string, err error)

// ParseGlobals extracts global flags that may appear before or after subcommand names.
func ParseGlobals(argv []string, stderr io.Writer) (*cli.Context, []string, error) {
	cctx := &cli.Context{Env: os.Environ()}
	var socket string
	var stateDir string
	var workDir string
	var client string
	var configPath string
	var templateName string
	var provider string
	var placement string

	// Use a manual pass so subcommand-specific flags are left untouched.
	var rest []string
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		next := func() (string, error) {
			if i+1 >= len(argv) {
				return "", cli.NewError(cli.CodeInvalidInput, "missing value for "+a, cli.ExitInvalid)
			}
			i++
			return argv[i], nil
		}
		switch {
		case a == "--json":
			cctx.JSON = true
		case a == "--non-interactive":
			cctx.NonInteractive = true
		case a == "--socket":
			v, err := next()
			if err != nil {
				return nil, nil, err
			}
			socket = v
		case strings.HasPrefix(a, "--socket="):
			socket = strings.TrimPrefix(a, "--socket=")
		case a == "--state-dir":
			v, err := next()
			if err != nil {
				return nil, nil, err
			}
			stateDir = v
		case strings.HasPrefix(a, "--state-dir="):
			stateDir = strings.TrimPrefix(a, "--state-dir=")
		case a == "--cwd":
			v, err := next()
			if err != nil {
				return nil, nil, err
			}
			workDir = v
		case strings.HasPrefix(a, "--cwd="):
			workDir = strings.TrimPrefix(a, "--cwd=")
		case a == "--client":
			v, err := next()
			if err != nil {
				return nil, nil, err
			}
			client = v
		case strings.HasPrefix(a, "--client="):
			client = strings.TrimPrefix(a, "--client=")
		case a == "--config":
			v, err := next()
			if err != nil {
				return nil, nil, err
			}
			configPath = v
		case strings.HasPrefix(a, "--config="):
			configPath = strings.TrimPrefix(a, "--config=")
		case a == "--template":
			v, err := next()
			if err != nil {
				return nil, nil, err
			}
			templateName = v
		case strings.HasPrefix(a, "--template="):
			templateName = strings.TrimPrefix(a, "--template=")
		case a == "--provider":
			v, err := next()
			if err != nil {
				return nil, nil, err
			}
			provider = v
		case strings.HasPrefix(a, "--provider="):
			provider = strings.TrimPrefix(a, "--provider=")
		case a == "--placement":
			v, err := next()
			if err != nil {
				return nil, nil, err
			}
			placement = v
		case strings.HasPrefix(a, "--placement="):
			placement = strings.TrimPrefix(a, "--placement=")
		default:
			rest = append(rest, a)
		}
	}
	cctx.Socket = socket
	cctx.SocketExplicit = socket != ""
	cctx.StateDir = stateDir
	cctx.WorkDir = workDir
	cctx.Client = client
	cctx.ConfigPath = configPath
	cctx.Template = templateName
	cctx.Provider = provider
	if placement != "" && placement != "session" && placement != "window" {
		return nil, nil, cli.NewError(cli.CodeInvalidInput, "invalid --placement value "+placement+" (expected session or window)", cli.ExitInvalid)
	}
	cctx.Placement = placement
	if err := cctx.EnsureDefaults(); err != nil {
		return nil, nil, err
	}
	return cctx, rest, nil
}

func Execute(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	handlers := DefaultHandlers()
	return ExecuteWithHandlers(ctx, argv, stdin, stdout, stderr, handlers)
}

func ExecuteWithHandlers(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer, handlers map[string]HandlerFunc) int {
	cctx, rest, err := ParseGlobals(argv, stderr)
	command := ""
	if len(rest) > 0 {
		command = rest[0]
	}
	if err != nil {
		env, code := cli.ErrorEnvelope(command, err)
		if cctx != nil && cctx.JSON {
			_ = cli.WriteJSON(stdout, env)
		} else {
			cli.WriteHuman(stdout, env)
			fmt.Fprintln(stderr, env.Error.Message)
		}
		return code
	}
	if command == "" || command == "help" || command == "--help" || command == "-h" {
		if cctx.JSON {
			_ = cli.WriteJSON(stdout, cli.NewEnvelope("help", map[string]any{
				"commands": commandNames(handlers),
				"protocol": cli.ProtocolVersion,
			}))
		} else {
			fmt.Fprintln(stdout, "muxgrove commands:", strings.Join(commandNames(handlers), ", "))
		}
		return cli.ExitOK
	}
	if command == "version" || command == "--version" || command == "-v" {
		res := map[string]any{"version": Version, "protocol": cli.ProtocolVersion}
		if cctx.JSON {
			_ = cli.WriteJSON(stdout, cli.NewEnvelope("version", res))
		} else {
			fmt.Fprintf(stdout, "muxgrove %s (protocol %d)\n", Version, cli.ProtocolVersion)
		}
		return cli.ExitOK
	}
	h, ok := handlers[command]
	if !ok {
		env, code := cli.ErrorEnvelope(command, cli.NewError(cli.CodeInvalidInput, fmt.Sprintf("unknown command %q", command), cli.ExitInvalid))
		if cctx.JSON {
			_ = cli.WriteJSON(stdout, env)
		} else {
			cli.WriteHuman(stdout, env)
		}
		return code
	}
	inv := &Invocation{
		Args:     rest[1:],
		Command:  command,
		Ctx:      cctx,
		Stdin:    stdin,
		Stdout:   stdout,
		Stderr:   stderr,
		Handlers: handlers,
		Service:  &Service{},
	}
	res, warnings, runErr := h(ctx, inv)
	var env cli.Envelope
	var code int
	if runErr != nil {
		env, code = cli.ErrorEnvelope(command, runErr)
		if env.Warnings != nil {
			env.Warnings = append(env.Warnings, warnings...)
		}
	} else {
		env = cli.NewEnvelope(command, res)
		if warnings != nil {
			env.Warnings = warnings
		}
		code = cli.ExitOK
	}
	if cctx.JSON {
		if err := cli.WriteJSON(stdout, env); err != nil {
			fmt.Fprintln(stderr, "failed to write JSON:", err)
			return cli.ExitInternal
		}
	} else if command == "hook" || (command == "agent" && len(inv.Args) > 0 && inv.Args[0] == "hook") {
		fmt.Fprintln(stdout, "{}")
	} else if command == "completion" {
		if s, ok := res.(string); ok {
			fmt.Fprint(stdout, s)
		} else {
			cli.WriteHuman(stdout, env)
		}
	} else {
		cli.WriteHuman(stdout, env)
	}
	if runErr != nil && env.Error != nil {
		fmt.Fprintf(stderr, "muxgrove: %s\n", env.Error.Message)
	}
	return code
}

func DefaultHandlers() map[string]HandlerFunc {
	m := map[string]HandlerFunc{
		"doctor": func(ctx context.Context, inv *Invocation) (any, []string, error) {
			rep, warnings := RunDoctor(ctx, inv.Ctx)
			return rep, warnings, nil
		},
	}
	registerProjectHandlers(m)
	registerOpenHandlers(m)
	registerCreateHandlers(m)
	registerTemplateHandlers(m)
	registerLifecycleHandlers(m)
	registerAgentHandlers(m)
	registerEventHandlers(m)
	registerEditorHandlers(m)
	m["pick"] = handlePickCmd
	m["popup"] = handlePickCmd
	m["completion"] = handleCompletionCmd
	return m
}

func commandNames(h map[string]HandlerFunc) []string {
	names := make([]string, 0, len(h))
	for k := range h {
		names = append(names, k)
	}
	return names
}

// RunCommandInProcess invokes a CLI command handler directly in the current process
// (used by Bubble Tea TUI so no subprocess or JSON reparse is needed).
func RunCommandInProcess(ctx context.Context, cctx *cli.Context, args []string) (any, error) {
	if len(args) == 0 {
		return nil, cli.NewError(cli.CodeInvalidInput, "empty command", cli.ExitInvalid)
	}
	handlers := DefaultHandlers()
	cmdName := args[0]
	h, ok := handlers[cmdName]
	if !ok {
		return nil, cli.NewError(cli.CodeInvalidInput, "unknown command "+cmdName, cli.ExitInvalid)
	}
	inv := &Invocation{
		Args: args[1:], Command: cmdName, Ctx: cctx, Service: &Service{},
		Stdin: nil, Stdout: nil, Stderr: nil, Handlers: handlers,
	}
	res, _, err := h(ctx, inv)
	return res, err
}

type PickRunner func(ctx context.Context, cctx *cli.Context, args []string) error

var pickRunner PickRunner

func SetPickRunner(fn PickRunner) { pickRunner = fn }

func handlePickCmd(ctx context.Context, inv *Invocation) (any, []string, error) {
	if pickRunner == nil {
		return nil, nil, cli.NewError(cli.CodeInternal, "TUI runner is not linked", cli.ExitInternal)
	}
	err := pickRunner(ctx, inv.Ctx, inv.Args)
	if err != nil {
		return nil, nil, err
	}
	return map[string]any{"closed": true}, nil, nil
}
