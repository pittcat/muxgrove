local client = require("muxgrove.client")

local M = {}

---Pure diagnostic check returning issues and repair hints (usable in tests without health buffers).
---@param opts table|nil { binary=string, socket=string, state_dir=string }
function M.diagnose(opts)
    opts = opts or {}
    local bin = client.resolve_binary(opts.binary or client.get_opts().binary)
    local issues = {}
    local hints = {}
    local ok = true

    local function issue(msg, hint)
        ok = false
        table.insert(issues, msg)
        if hint then
            table.insert(hints, hint)
        end
    end

    if vim.fn.executable(bin) ~= 1 and not (bin:find("/") and vim.fn.filereadable(bin) == 1) then
        issue("muxgrove CLI not found: " .. bin, "Install muxgrove with `./scripts/install.sh` (`make install`) or `go build -o ~/.local/bin/muxgrove ./cmd/muxgrove`, or set opts.binary to its path.")
        return { ok = false, issues = issues, hints = hints }
    end

    local req_opts = { binary = bin, socket = opts.socket, state_dir = opts.state_dir }
    local derr, report = client.request_sync({ "doctor" }, req_opts)
    if derr then
        if derr.code == "protocol_mismatch" or derr.code == "protocol_error" then
            issue("CLI protocol mismatch: " .. (derr.message or ""), "Rebuild the Go CLI from this repository (`go build -o <path> ./cmd/muxgrove`) so CLI and plugin versions match.")
            return { ok = false, issues = issues, hints = hints, doctor_error = derr }
        end
        issue("doctor command failed: " .. (derr.message or tostring(derr)), "Run `muxgrove --json doctor` in a terminal to inspect tmux/git dependencies.")
        return { ok = false, issues = issues, hints = hints, doctor_error = derr }
    end

    local caps = report.capabilities or {}
    if not (caps.git and caps.git.available) then
        issue("git binary is not available", "Install git >= 2.31.")
    end
    if not (caps.tmux and caps.tmux.available) then
        issue("tmux binary is not available", "Install tmux >= 3.3; session navigation is unavailable without tmux.")
    end

    return {
        ok = ok and #issues == 0,
        degraded = report.degraded == true,
        issues = issues,
        hints = hints,
        report = report,
    }
end

function M.check()
    vim.health.start("muxgrove")
    local d = M.diagnose({ binary = client.get_opts().binary, socket = client.get_opts().socket, state_dir = client.get_opts().state_dir })
    if #d.issues == 0 then
        vim.health.ok("muxgrove CLI found and protocol v" .. client.PROTOCOL_VERSION .. " verified")
    else
        for _, issue in ipairs(d.issues) do
            vim.health.error(issue)
        end
        for _, hint in ipairs(d.hints) do
            vim.health.info("fix: " .. hint)
        end
    end
    if d.report and d.report.capabilities then
        local caps = d.report.capabilities
        if caps.git and caps.git.available then
            vim.health.ok("git: " .. (caps.git.version or "available"))
        else
            vim.health.warn("git not found")
        end
        if caps.tmux and caps.tmux.available then
            vim.health.ok("tmux: " .. (caps.tmux.version or "available"))
        else
            vim.health.error("tmux not found (required for sessions)")
        end
        if caps.tmux_server and caps.tmux_server.available then
            vim.health.ok("tmux server reachable on " .. (d.report.socket or "configured socket"))
        else
            vim.health.info("no tmux server running yet on target socket (will start on first open)")
        end
        if caps.claude and caps.claude.available then
            vim.health.ok("claude binary found")
        else
            vim.health.info("claude binary not found (only needed for Claude tasks)")
        end
        if caps.codex and caps.codex.available then
            vim.health.ok("codex binary found")
        else
            vim.health.info("codex binary not found (only needed for Codex tasks)")
        end
        if caps.omp and caps.omp.available then
            vim.health.ok("omp binary found")
        else
            vim.health.info("omp binary not found (only needed for OMP tasks)")
        end
    end
end

return M
