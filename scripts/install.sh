#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

PREFIX="${PREFIX:-$HOME/.local}"
BIN_DIR=""
LOCAL_ONLY=0
FROM_DIR=""
NO_COMPLETIONS=0
VERSION="${VERSION:-}"

usage() {
    cat <<'EOF'
Usage: ./scripts/install.sh [options]

Builds (or copies) the muxgrove CLI and installs shell completions.

Options:
  --prefix DIR        Install under DIR (default: $PREFIX or ~/.local); binary -> DIR/bin,
                      completions -> DIR/share/{bash-completion/completions,zsh/site-functions,fish/vendor_completions.d}
  --bin-dir DIR       Override binary install directory (default: PREFIX/bin)
  --local             Build ./muxgrove at the repository root for the Neovim plugin to auto-discover
                      (implies --bin-dir REPO_ROOT --no-completions)
  --from-dir DIR      Install from an unpacked release bundle (DIR/muxgrove, DIR/completions/*)
                      instead of compiling Go source; Go toolchain not required
  --no-completions    Skip shell completion installation
  --version VERSION   Version string embedded via ldflags (default: git describe or VERSION env)
  -h, --help          Show this help
EOF
}

while [ $# -gt 0 ]; do
    case "$1" in
        --prefix)
            [ $# -ge 2 ] || { echo "missing value for --prefix" >&2; exit 2; }
            PREFIX="$2"; shift 2 ;;
        --prefix=*)
            PREFIX="${1#*=}"; shift ;;
        --bin-dir)
            [ $# -ge 2 ] || { echo "missing value for --bin-dir" >&2; exit 2; }
            BIN_DIR="$2"; shift 2 ;;
        --bin-dir=*)
            BIN_DIR="${1#*=}"; shift ;;
        --local)
            LOCAL_ONLY=1; shift ;;
        --from-dir)
            [ $# -ge 2 ] || { echo "missing value for --from-dir" >&2; exit 2; }
            FROM_DIR="$2"; shift 2 ;;
        --from-dir=*)
            FROM_DIR="${1#*=}"; shift ;;
        --no-completions)
            NO_COMPLETIONS=1; shift ;;
        --version)
            [ $# -ge 2 ] || { echo "missing value for --version" >&2; exit 2; }
            VERSION="$2"; shift 2 ;;
        --version=*)
            VERSION="${1#*=}"; shift ;;
        -h|--help)
            usage; exit 0 ;;
        *)
            echo "unknown option: $1" >&2
            usage >&2
            exit 2 ;;
    esac
done

if [ "$LOCAL_ONLY" -eq 1 ]; then
    BIN_DIR="$REPO_ROOT"
    NO_COMPLETIONS=1
fi
[ -n "$BIN_DIR" ] || BIN_DIR="$PREFIX/bin"

if [ -z "$VERSION" ]; then
    VERSION="$(git -C "$REPO_ROOT" describe --tags --always --dirty 2>/dev/null || echo dev)"
fi

if [ -n "$FROM_DIR" ] && [ ! -f "$FROM_DIR/muxgrove" ]; then
    echo "prebuilt binary not found: $FROM_DIR/muxgrove" >&2
    exit 1
fi
if [ -z "$FROM_DIR" ] && [ ! -f "$REPO_ROOT/go.mod" ]; then
    echo "go.mod not found in $REPO_ROOT (use --from-dir with a release bundle)" >&2
    exit 1
fi

mkdir -p "$BIN_DIR"
tmp_bin="$(mktemp "$BIN_DIR/.muxgrove.XXXXXX")"
trap 'rm -f "$tmp_bin"' EXIT

if [ -n "$FROM_DIR" ]; then
    cp "$FROM_DIR/muxgrove" "$tmp_bin"
else
    if ! command -v go >/dev/null 2>&1; then
        echo "Go toolchain not found; install Go 1.27+ or use --from-dir with a release bundle" >&2
        exit 1
    fi
    (cd "$REPO_ROOT" && CGO_ENABLED=0 go build -trimpath \
        -ldflags "-X muxgrove/internal/app.Version=${VERSION}" \
        -o "$tmp_bin" ./cmd/muxgrove)
fi

chmod 0755 "$tmp_bin"
mv -f "$tmp_bin" "$BIN_DIR/muxgrove"
trap - EXIT

echo "Installed binary: $BIN_DIR/muxgrove"
"$BIN_DIR/muxgrove" --version

if [ "$NO_COMPLETIONS" -eq 0 ]; then
    bash_dest="$PREFIX/share/bash-completion/completions/muxgrove"
    zsh_dest="$PREFIX/share/zsh/site-functions/_muxgrove"
    fish_dest="$PREFIX/share/fish/vendor_completions.d/muxgrove.fish"
    mkdir -p "$(dirname "$bash_dest")" "$(dirname "$zsh_dest")" "$(dirname "$fish_dest")"

    if [ -n "$FROM_DIR" ] && [ -f "$FROM_DIR/completions/muxgrove.bash" ]; then
        cp "$FROM_DIR/completions/muxgrove.bash" "$bash_dest"
        cp "$FROM_DIR/completions/_muxgrove" "$zsh_dest"
        cp "$FROM_DIR/completions/muxgrove.fish" "$fish_dest"
    else
        "$BIN_DIR/muxgrove" completion bash > "$bash_dest"
        "$BIN_DIR/muxgrove" completion zsh  > "$zsh_dest"
        "$BIN_DIR/muxgrove" completion fish > "$fish_dest"
    fi
    echo "Installed completions:"
    echo "  $bash_dest"
    echo "  $zsh_dest"
    echo "  $fish_dest"
fi

case ":$PATH:" in
    *":$BIN_DIR:"*) ;;
    *) echo "Note: $BIN_DIR is not in PATH; add it to PATH or set binary = \"$BIN_DIR/muxgrove\" in Neovim setup." ;;
esac
