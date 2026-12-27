package app

import (
	"context"
	"fmt"
	"strings"

	"muxgrove/internal/cli"
)

var completionTopCommands = []string{
	"project", "list", "status", "new", "open", "last", "focus", "stop", "remove",
	"pin", "unpin", "archive", "restore", "unbind", "template", "agent", "editor",
	"doctor", "version", "completion", "pick", "popup", "hook", "windows",
}

var completionGlobalFlags = []string{
	"--json", "--non-interactive", "--socket", "--state-dir", "--cwd", "--client",
	"--config", "--template", "--provider", "--placement", "--help", "--version",
}

func bashCompletion() string {
	cmds := strings.Join(completionTopCommands, " ")
	flags := strings.Join(completionGlobalFlags, " ")
	return fmt.Sprintf(`# bash completion for muxgrove
_muxgrove() {
    local cur prev cmd
    COMPREPLY=()
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"
    cmd="${COMP_WORDS[1]}"

    case "$prev" in
        --socket|--state-dir|--cwd|--config)
            COMPREPLY=( $(compgen -f -- "$cur") )
            return 0
            ;;
        --template)
            COMPREPLY=( $(compgen -W "minimal claude codex multi-agent omp" -- "$cur") )
            return 0
            ;;
        --provider)
            COMPREPLY=( $(compgen -W "claude codex omp" -- "$cur") )
            return 0
            ;;
        --placement)
            COMPREPLY=( $(compgen -W "session window" -- "$cur") )
            return 0
            ;;
        completion)
            COMPREPLY=( $(compgen -W "bash zsh fish" -- "$cur") )
            return 0
            ;;
    esac

    if [[ $COMP_CWORD -eq 1 ]]; then
        COMPREPLY=( $(compgen -W "%s %s" -- "$cur") )
        return 0
    fi

    case "$cmd" in
        project)
            COMPREPLY=( $(compgen -W "add scan list alias group set-template %s" -- "$cur") )
            ;;
        template)
            COMPREPLY=( $(compgen -W "list preview trust revoke %s" -- "$cur") )
            ;;
        agent)
            COMPREPLY=( $(compgen -W "launch send capabilities status waiting resume resume-options hook hook-config %s" -- "$cur") )
            ;;
        editor)
            COMPREPLY=( $(compgen -W "locate register-rpc %s" -- "$cur") )
            ;;
        remove)
            COMPREPLY=( $(compgen -W "--confirm --close-windows %s" -- "$cur") )
            ;;
        stop)
            COMPREPLY=( $(compgen -W "--confirm %s" -- "$cur") )
            ;;
        completion)
            COMPREPLY=( $(compgen -W "bash zsh fish" -- "$cur") )
            ;;
        *)
            COMPREPLY=( $(compgen -W "%s" -- "$cur") )
            ;;
    esac
    return 0
}
complete -F _muxgrove muxgrove
`, cmds, flags, flags, flags, flags, flags, flags, flags, flags)
}

func zshCompletion() string {
	cmds := strings.Join(completionTopCommands, " ")
	flags := strings.Join(completionGlobalFlags, " ")
	return fmt.Sprintf(`#compdef muxgrove
_muxgrove() {
    local -a _commands _flags
    _commands=(%s)
    _flags=(%s)
    if (( CURRENT == 2 )); then
        compadd -- $_commands $_flags
        return 0
    fi
    case "${words[2]}" in
        completion)
            compadd -- bash zsh fish
            ;;
        template)
            compadd -- list preview trust revoke
            ;;
        agent)
            compadd -- launch send capabilities status waiting resume resume-options hook hook-config
            ;;
        remove)
            compadd -- --confirm --close-windows
            ;;
        stop)
            compadd -- --confirm
            ;;
        *)
            compadd -- $_flags
            ;;
    esac
}
_muxgrove "$@"
`, cmds, flags)
}

func fishCompletion() string {
	var b strings.Builder
	b.WriteString("# fish completion for muxgrove\n")
	for _, c := range completionTopCommands {
		fmt.Fprintf(&b, "complete -c muxgrove -f -n '__fish_use_subcommand' -a '%s'\n", c)
	}
	fmt.Fprintf(&b, "complete -c muxgrove -f -n '__fish_seen_subcommand_from completion' -a 'bash zsh fish'\n")
	fmt.Fprintf(&b, "complete -c muxgrove -f -n '__fish_seen_subcommand_from template' -a 'list preview trust revoke'\n")
	fmt.Fprintf(&b, "complete -c muxgrove -n '__fish_seen_subcommand_from remove' -l 'close-windows'\n")
	for _, sub := range []string{"remove", "stop"} {
		fmt.Fprintf(&b, "complete -c muxgrove -n '__fish_seen_subcommand_from %s' -l 'confirm' -r\n", sub)
	}
	for _, f := range completionGlobalFlags {
		name := strings.TrimLeft(f, "-")
		fmt.Fprintf(&b, "complete -c muxgrove -l '%s'\n", name)
	}
	return b.String()
}

func handleCompletionCmd(ctx context.Context, inv *Invocation) (any, []string, error) {
	if len(inv.Args) != 1 {
		return nil, nil, cli.NewError(cli.CodeInvalidInput, "usage: completion bash|zsh|fish", cli.ExitInvalid)
	}
	switch inv.Args[0] {
	case "bash":
		return bashCompletion(), nil, nil
	case "zsh":
		return zshCompletion(), nil, nil
	case "fish":
		return fishCompletion(), nil, nil
	}
	return nil, nil, cli.NewError(cli.CodeInvalidInput, "unsupported shell "+inv.Args[0]+" (expected bash, zsh, fish)", cli.ExitInvalid)
}
