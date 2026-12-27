---@class muxgrove.ClientOpts
---@field binary string|nil
---@field socket string|nil
---@field state_dir string|nil
---@field cwd string|nil
---@field timeout integer|nil

local M = {}

M.PROTOCOL_VERSION = 1

local state = {
    opts = {
        binary = "muxgrove",
        timeout = 20000,
    },
    tag_gen = {},
}

local function trim(s)
    return (s or ""):gsub("^%s+", ""):gsub("%s+$", "")
end

local function socket_from_tmux(tmux_env)
    if not tmux_env or tmux_env == "" then
        return nil
    end
    return vim.split(tmux_env, ",", { plain = true })[1]
end

function M.setup(opts)
    state.opts = vim.tbl_deep_extend("force", state.opts, opts or {})
    return state.opts
end

local source_file = debug.getinfo(1, "S").source:sub(2)
local BUNDLED_BINARY = vim.fn.fnamemodify(source_file, ":p:h:h:h") .. "/muxgrove"

function M.resolve_binary(bin)
    if bin and bin ~= "" and bin ~= "muxgrove" then
        return bin
    end
    if vim.fn.executable(BUNDLED_BINARY) == 1 then
        return BUNDLED_BINARY
    end
    return "muxgrove"
end

function M.get_opts()
    local opts = vim.deepcopy(state.opts)
    opts.binary = M.resolve_binary(opts.binary)
    return opts
end

local function socket_value(opts)
    if opts.socket and opts.socket ~= "" then
        return opts.socket
    end
    local from_env = vim.env.MUXGROVE_SOCKET
    if from_env and from_env ~= "" then
        return from_env
    end
    return socket_from_tmux(vim.env.TMUX)
end

---@return string[] full argv array for vim.system (never a shell string)
function M.build_argv(args, opts)
    opts = vim.tbl_extend("force", state.opts, opts or {})
    local argv = { M.resolve_binary(opts.binary), "--json" }
    local sock = socket_value(opts)
    if sock and sock ~= "" then
        table.insert(argv, "--socket")
        table.insert(argv, sock)
    end
    local cl = opts.client or state.opts.client
    if cl and cl ~= "" then
        table.insert(argv, "--client")
        table.insert(argv, cl)
    end
    if opts.state_dir and opts.state_dir ~= "" then
        table.insert(argv, "--state-dir")
        table.insert(argv, opts.state_dir)
    end
    if opts.placement and opts.placement ~= "" then
        table.insert(argv, "--placement")
        table.insert(argv, opts.placement)
    end
    if opts.cwd and opts.cwd ~= "" then
        table.insert(argv, "--cwd")
        table.insert(argv, opts.cwd)
    end
    for _, a in ipairs(args or {}) do
        table.insert(argv, a)
    end
    return argv
end

---Generation gate: stale responses for the same tag are dropped without invoking cb.
function M.new_gate()
    local gens = {}
    return {
        next = function(_self, tag)
            tag = tag or "default"
            gens[tag] = (gens[tag] or 0) + 1
            return gens[tag]
        end,
        current = function(_self, tag)
            return gens[tag or "default"] or 0
        end,
        is_current = function(_self, tag, gen)
            return gens[tag or "default"] == gen
        end,
    }
end

local default_gate = M.new_gate()

local function make_error(code, message, extra)
    local err = { code = code, message = message }
    if extra then
        for k, v in pairs(extra) do
            err[k] = v
        end
    end
    return err
end

local function decode_envelope(stdout, exit_code)
    local ok_decode, decoded = pcall(vim.json.decode, stdout or "")
    if not ok_decode or type(decoded) ~= "table" then
        return nil, make_error("protocol_error", "CLI stdout is not a single valid JSON document", { stdout = stdout, exit_code = exit_code })
    end
    if decoded.version ~= M.PROTOCOL_VERSION then
        return nil, make_error(
            "protocol_mismatch",
            ("CLI protocol version %s does not match expected %d; rebuild/install matching muxgrove version"):format(tostring(decoded.version), M.PROTOCOL_VERSION),
            { envelope = decoded, exit_code = exit_code }
        )
    end
    if type(decoded.ok) ~= "boolean" then
        return nil, make_error("protocol_error", "envelope missing boolean ok field", { envelope = decoded, exit_code = exit_code })
    end
    return decoded, nil
end

M.decode_envelope = decode_envelope

---Run CLI asynchronously via vim.system argv array.
---@param args string[]
---@param cb fun(err: table|nil, result: any, meta: table)
---@param opts table|nil { tag=string, timeout=integer, cwd=string, socket=string, env=table }
function M.request(args, cb, opts)
    opts = opts or {}
    local tag = opts.tag
    local gen
    if tag then
        gen = default_gate:next(tag)
    end
    local argv = M.build_argv(args, opts)
    local run_opts = {
        text = true,
        cwd = opts.cwd or state.opts.cwd or vim.fn.getcwd(),
        timeout = opts.timeout or state.opts.timeout,
    }
    if opts.env then
        run_opts.env = opts.env
    end

    local ok_call, handle_or_err = pcall(vim.system, argv, run_opts, function(out)
        local function finish()
            if tag and not default_gate:is_current(tag, gen) then
                -- Stale response: explicitly dropped; never delivered to callback.
                return
            end
            local exit_code = out and out.code or -1
            if not out then
                cb(make_error("spawn_failed", "muxgrove process returned no result", { exit_code = exit_code }), nil, { exit_code = exit_code })
                return
            end
            if exit_code ~= 0 and (not out.stdout or trim(out.stdout) == "") then
                local stderr_trim = trim(out.stderr)
                local msg = stderr_trim ~= "" and stderr_trim or ("muxgrove exited with code " .. tostring(exit_code))
                cb(make_error("cli_exit", msg, { exit_code = exit_code }), nil, { exit_code = exit_code })
                return
            end
            local env, derr = decode_envelope(out.stdout, exit_code)
            if derr then
                cb(derr, nil, { exit_code = exit_code })
                return
            end
            local meta = { exit_code = exit_code, warnings = env.warnings or {}, envelope = env, stderr = out.stderr or "" }
            if env.ok then
                cb(nil, env.result, meta)
            else
                local e = env.error or { code = "unknown_error", message = "unknown CLI error" }
                e.exit_code = exit_code
                e.envelope = env
                e.result = env.result
                cb(e, env.result, meta)
            end
        end
        -- vim.system callback already runs on fast event loop via vim.schedule_wrap in client callers?
        -- vim.system callbacks run on luv loop; schedule UI-safe callback.
        vim.schedule(finish)
    end)

    if not ok_call then
        vim.schedule(function()
            cb(make_error("cli_missing", tostring(handle_or_err)), nil, { exit_code = -1 })
        end)
        return nil
    end
    return handle_or_err
end

---Synchronous request for health checks / tests only (never called from UI autocmds).
function M.request_sync(args, opts)
    opts = opts or {}
    local argv = M.build_argv(args, opts)
    local ok_call, sysobj = pcall(vim.system, argv, { text = true, cwd = opts.cwd or state.opts.cwd or vim.fn.getcwd() })
    if not ok_call then
        return make_error("cli_missing", tostring(sysobj)), nil, -1
    end
    local out = sysobj:wait(opts.timeout or 8000)
    local exit_code = out and out.code or -1
    if exit_code ~= 0 and (not out.stdout or trim(out.stdout) == "") then
        local stderr_trim = trim(out.stderr)
        local msg = stderr_trim ~= "" and stderr_trim or ("muxgrove exited with code " .. tostring(exit_code))
        return make_error("cli_exit", msg, { exit_code = exit_code }), nil, exit_code
    end
    local env, derr = decode_envelope(out.stdout, exit_code)
    if derr then
        return derr, nil, exit_code
    end
    if env.ok then
        return nil, env.result, exit_code
    end
    local e = env.error or { code = "unknown_error", message = "unknown CLI error" }
    e.exit_code = exit_code
    e.result = env.result
    return e, env.result, exit_code
end

function M.list(opts, cb)
    opts = opts or {}
    local args = { "list" }
    if opts.scope == "global" then
        table.insert(args, "--global")
    elseif opts.project then
        vim.list_extend(args, { "--project", opts.project })
    end
    if opts.waiting then
        table.insert(args, "--waiting")
    end
    if opts.include_archived then
        table.insert(args, "--include-archived")
    end
    local tag = opts.tag
    if tag == false then
        tag = nil
    elseif tag == nil then
        local scope_key = tostring(opts.scope or "project")
        if opts.project then scope_key = scope_key .. ":" .. tostring(opts.project) end
        tag = "muxgrove:list:" .. scope_key
    end
    M.request(args, cb, {
        tag = tag,
        timeout = opts.timeout,
        socket = opts.socket,
        cwd = opts.cwd,
    })
end

function M.open(opts, cb)
    opts = opts or {}
    assert(opts.workspace_id and opts.workspace_id ~= "", "workspace_id is required")
    local args = { "open", opts.workspace_id }
    if opts.background then
        table.insert(args, "--background")
    end
    if opts.template and opts.template ~= "" then
        vim.list_extend(args, { "--template", opts.template })
    end
    if opts.task and opts.task ~= "" then
        vim.list_extend(args, { "--task", opts.task })
    end
    if opts.task_role and opts.task_role ~= "" then
        vim.list_extend(args, { "--task-role", opts.task_role })
    end
    if opts.resume then
        table.insert(args, opts.resume)
    end
    M.request(args, cb, { tag = opts.tag, placement = opts.placement, socket = opts.socket, timeout = opts.timeout, client = opts.client })
end

function M.last(opts, cb)
    opts = opts or {}
    local args = { "last" }
    if opts.client then
        vim.list_extend(args, { "--client", opts.client })
    end
    M.request(args, cb, { socket = opts.socket, placement = opts.placement, timeout = opts.timeout })
end

function M.focus(opts, cb)
    opts = opts or {}
    local args = { "focus" }
    if opts.window_id and opts.window_id ~= "" then
        vim.list_extend(args, { "--window", opts.window_id })
    end
    if opts.pane_id and opts.pane_id ~= "" then
        vim.list_extend(args, { "--pane", opts.pane_id })
    end
    if opts.workspace_id and opts.workspace_id ~= "" and not (opts.window_id and opts.window_id ~= "") and not (opts.pane_id and opts.pane_id ~= "") then
        table.insert(args, opts.workspace_id)
    end
    if opts.role and opts.role ~= "" then
        vim.list_extend(args, { "--role", opts.role })
    end
    M.request(args, cb, { tag = opts.tag, placement = opts.placement, socket = opts.socket, timeout = opts.timeout, client = opts.client })
end

function M.windows(opts, cb)
    opts = opts or {}
    local scope = opts.scope or "global"
    if scope == "project" then scope = "local" end
    M.request({ "windows", "--scope", scope }, cb, { tag = opts.tag, socket = opts.socket, placement = opts.placement, timeout = opts.timeout, cwd = opts.cwd })
end

function M.create(opts, cb)
    opts = opts or {}
    local args = { "new" }
    if opts.branch and opts.branch ~= "" then
        table.insert(args, opts.branch)
    end
    if opts.mode == "checkout" then
        vim.list_extend(args, { "--checkout" })
    elseif opts.mode == "new" then
        table.insert(args, "--new")
    end
    if opts.start and opts.start ~= "" then
        vim.list_extend(args, { "--start", opts.start })
    end
    if opts.template and opts.template ~= "" then
        vim.list_extend(args, { "--template", opts.template })
    end
    if opts.no_open then
        table.insert(args, "--no-open")
    elseif opts.background then
        table.insert(args, "--background")
    end
    if opts.task and opts.task ~= "" then
        vim.list_extend(args, { "--task", opts.task })
    end
    if opts.task_role and opts.task_role ~= "" then
        vim.list_extend(args, { "--task-role", opts.task_role })
    end
    M.request(args, cb, { tag = nil, placement = opts.placement, socket = opts.socket, timeout = opts.timeout })
end

function M.project_add(path, cb)
    M.request({ "project", "add", path or vim.fn.getcwd() }, cb, {})
end

function M.trust_project(project_id, cb)
    local args = { "template", "trust" }
    if project_id and project_id ~= "" then
        vim.list_extend(args, { "--project", project_id })
    end
    M.request(args, cb, {})
end

function M.doctor(cb, opts)
    M.request({ "doctor" }, cb, { timeout = opts and opts.timeout or 5000 })
end

return M
