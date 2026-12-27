local client = require("muxgrove.client")
local ui = require("muxgrove.ui")

local M = {}

local state = {
    setup_done = false,
    auto_register_done = false,
    auto_register_status = nil,
    opts = {
        binary = "muxgrove",
        picker = "auto",
        placement = nil, -- "window" or "session" (nil leaves CLI default session placement)
        auto_register = true,
    },
}

function M.auto_register_status()
    return vim.deepcopy(state.auto_register_status)
end

---Validate cwd as a git repository and register project + worktrees (idempotent upsert, DB-only).
function M.auto_register(cb)
    local cwd = vim.fn.getcwd()
    client.project_add(cwd, function(err, res)
        if err then
            state.auto_register_status = { ok = false, code = err.code or "error", message = err.message or tostring(err) }
        else
            state.auto_register_status = {
                ok = true,
                project_id = (type(res) == "table" and type(res.project) == "table") and res.project.project_id or nil,
                worktree_count = type(res) == "table" and res.worktree_count or nil,
            }
        end
        if cb then cb(err, res) end
    end)
end

function M.setup(opts)
    state.opts = vim.tbl_deep_extend("force", state.opts, opts or {})
    state.setup_done = true
    client.setup(state.opts)
    if state.opts.auto_register ~= false and not state.auto_register_done then
        state.auto_register_done = true
        local kick = function()
            vim.schedule(function() M.auto_register() end)
        end
        if vim.v.vim_did_enter == 1 then
            kick()
        else
            vim.api.nvim_create_autocmd("VimEnter", { once = true, callback = kick })
        end
    end
    return M
end

function M.get_config()
    return vim.deepcopy(state.opts)
end

local function notify(msg, level)
    ui.notify(msg, level)
end

local function default_ui_select(opts)
    return ui.make_select(opts and opts.ui_select or state.opts.ui_select, (opts and opts.adapter) or state.opts.picker)
end

local function default_stop_cb(opts)
    return function(err, res)
        if err then
            notify("stop failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
        elseif res and res.cancelled then
            notify("stop cancelled", vim.log.levels.INFO)
        else
            notify("Stopped workspace " .. tostring(opts.workspace_id or (res and res.workspace_id) or ""), vim.log.levels.INFO)
        end
    end
end

local function default_remove_cb(opts)
    return function(err, res)
        if err then
            local level = (res and res.removed) and vim.log.levels.WARN or vim.log.levels.ERROR
            notify("remove failed: " .. (err.message or tostring(err)), level)
        elseif res and res.cancelled then
            notify("remove cancelled", vim.log.levels.INFO)
        elseif res and res.removed then
            local label = res.path or opts.workspace_id or ""
            notify(string.format("Removed worktree %s (branch %s kept)", label, res.branch or ""), vim.log.levels.INFO)
        else
            notify("Remove completed for " .. tostring(opts.workspace_id or ""), vim.log.levels.INFO)
        end
    end
end

---Interactively pick a workspace from current/project scope.
function M.pick_workspace(opts, cb)
    opts = opts or {}
    cb = cb or function() end
    local scope = opts.scope or "project"
    client.list({ scope = scope, socket = opts.socket, tag = false }, function(err, res)
        if err then
            local werr = { code = err.code or "list_failed", message = "list failed: " .. (err.message or tostring(err)) }
            notify(werr.message, vim.log.levels.ERROR)
            cb(werr)
            return
        end
        local ws = (res and res.workspaces) or {}
        if #ws == 0 then
            notify("no workspaces available in scope " .. scope, vim.log.levels.WARN)
            cb(nil, { cancelled = true })
            return
        end
        local select_fn = default_ui_select(opts)
        select_fn(ws, {
            prompt = opts.prompt or "Select workspace",
            kind = "muxgrove",
            format_item = require("muxgrove.picker").format_item,
        }, function(choice)
            cb(choice)
        end)
    end)
end

function M.list(opts, cb)
    client.list(opts or {}, cb or function() end)
end

function M.open(opts, cb)
    cb = cb or function(err)
        if err then
            notify("open failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
        end
    end
    client.open(opts or {}, cb)
end

function M.create(opts, cb)
    cb = cb or function(err)
        if err then
            notify("create failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
        end
    end
    client.create(opts or {}, cb)
end

function M.last(opts, cb)
    cb = cb or function(err)
        if err then
            notify("last failed: " .. (err.message or tostring(err)), vim.log.levels.WARN)
        end
    end
    client.last(opts or {}, cb)
end

---Focus an already-running worktree environment on the current socket (never creates or opens).
function M.focus(opts, cb)
    opts = opts or {}
    cb = cb or function(err)
        if err then
            notify("focus failed: " .. (err.message or tostring(err)), vim.log.levels.WARN)
        end
    end
    client.focus(opts, cb)
end

function M.trust_project(project_id, cb)
    client.trust_project(project_id, cb or function(err)
        if err then
            notify("trust failed: " .. (err.message or ""), vim.log.levels.ERROR)
        end
    end)
end

---Two-step stop with UI confirmation and token replay protection.
---opts.confirm: optional fun(preflight) -> boolean|nil (async signature fun(preflight, done(bool)))
function M.stop(opts, cb)
    opts = opts or {}
    cb = cb or default_stop_cb(opts)
    local ws_id = opts.workspace_id
    if not ws_id or ws_id == "" then
        if opts.interactive == false then
            cb({ code = "invalid_input", message = "stop requires workspace_id" })
            return
        end
        M.pick_workspace({
            prompt = "Select workspace to stop",
            scope = opts.scope,
            socket = opts.socket,
            ui_select = opts.ui_select,
            adapter = opts.adapter,
        }, function(w)
            if not w then
                cb(nil, { cancelled = true })
                return
            end
            local o = vim.tbl_extend("force", opts, { workspace_id = w.workspace_id })
            M.stop(o, cb)
        end)
        return
    end
    local req_opts = { socket = opts.socket, timeout = opts.timeout, placement = opts.placement }
    local args = { "stop", ws_id }
    if opts.confirm_token then
        vim.list_extend(args, { "--confirm", opts.confirm_token })
        client.request(args, function(err, res)
            cb(err, res)
        end, req_opts)
        return
    end
    client.request(args, function(err, res, meta)
        if err and err.code == "confirmation_required" and type(res) == "table" and res.confirm_token then
            local preflight = res
            if preflight.blocked then
                cb({ code = "conflict", message = "stop blocked by preflight: " .. table.concat(preflight.reasons or {}, "; "), preflight = preflight }, preflight)
                return
            end
            local on_decision = function(approved)
                if not approved then
                    cb(nil, { cancelled = true, preflight = preflight })
                    return
                end
                local confirm_args = { "stop", ws_id, "--confirm", preflight.confirm_token }
                client.request(confirm_args, function(cerr, cres)
                    cb(cerr, cres)
                end, req_opts)
            end
            if opts.confirm then
                local ok, ret = pcall(opts.confirm, preflight, on_decision)
                if not ok then
                    on_decision(false)
                elseif type(ret) == "boolean" then
                    on_decision(ret)
                end
            else
                local labels = { "Cancel", "Confirm stop" }
                local prompt = "Stop environment on " .. (preflight.path or ws_id) .. "?"
                if preflight.reasons and #preflight.reasons > 0 then
                    prompt = prompt .. "\n" .. table.concat(preflight.reasons, "\n")
                end
                ui.select(labels, {
                    prompt = prompt,
                    kind = "muxgrove_confirm",
                    ui_select = opts.ui_select or state.opts.ui_select,
                    adapter = opts.adapter or state.opts.picker,
                }, function(sel)
                    on_decision(sel == "Confirm stop")
                end)
            end
            return
        end
        cb(err, res, meta)
    end, req_opts)
end

---Two-step remove with impact display and UI confirmation. Cancel makes no destructive call.
function M.remove(opts, cb)
    opts = opts or {}
    cb = cb or default_remove_cb(opts)
    local ws_id = opts.workspace_id
    if not ws_id or ws_id == "" then
        if opts.interactive == false then
            cb({ code = "invalid_input", message = "remove requires workspace_id" })
            return
        end
        M.pick_workspace({
            prompt = "Select workspace to remove",
            scope = opts.scope,
            socket = opts.socket,
            ui_select = opts.ui_select,
            adapter = opts.adapter,
        }, function(w)
            if not w then
                cb(nil, { cancelled = true })
                return
            end
            local o = vim.tbl_extend("force", opts, { workspace_id = w.workspace_id })
            M.remove(o, cb)
        end)
        return
    end
    local req_opts = { socket = opts.socket, timeout = opts.timeout, placement = opts.placement }
    local args = { "remove", ws_id }
    if opts.confirm_token then
        vim.list_extend(args, { "--confirm", opts.confirm_token })
        if opts.close_windows then
            table.insert(args, "--close-windows")
        end
        client.request(args, function(err, res) cb(err, res) end, req_opts)
        return
    end
    client.request(args, function(err, res)
        if err and err.code == "confirmation_required" and type(res) == "table" and res.confirm_token then
            local preflight = res
            local on_decision = function(approved)
                if not approved then
                    cb(nil, { cancelled = true, preflight = preflight })
                    return
                end
                local close_windows = (opts.close_windows == true) or (preflight.can_close_windows == true)
                if preflight.blocked and not (close_windows and preflight.can_close_windows == true) then
                    cb({ code = "conflict", message = "remove blocked by preflight: " .. table.concat(preflight.reasons or {}, "; "), preflight = preflight })
                    return
                end
                local confirm_args = { "remove", ws_id, "--confirm", preflight.confirm_token }
                if close_windows then
                    table.insert(confirm_args, "--close-windows")
                end
                client.request(confirm_args, function(cerr, cres)
                    cb(cerr, cres)
                end, req_opts)
            end
            if opts.confirm then
                local ok, ret = pcall(opts.confirm, preflight, on_decision)
                if not ok then
                    on_decision(false)
                elseif type(ret) == "boolean" then
                    on_decision(ret)
                end
            else
                local reason_text = (preflight.reasons and #preflight.reasons > 0)
                    and ("\nreasons: " .. table.concat(preflight.reasons, "; ")) or ""
                local close_text = (preflight.can_close_windows == true)
                    and string.format("\nwill close %d running tmux window(s) on this socket before removing", preflight.closable_window_count or 1) or ""
                local prompt = string.format("Remove worktree %s (branch %s kept)? tracked=%d untracked=%d%s%s", preflight.path or ws_id, preflight.branch or "", (preflight.git_status or {}).tracked_count or 0, (preflight.git_status or {}).untracked_count or 0, reason_text, close_text)
                ui.select({ "Cancel", "Confirm remove" }, {
                    prompt = prompt,
                    kind = "muxgrove_confirm",
                    ui_select = opts.ui_select or state.opts.ui_select,
                    adapter = opts.adapter or state.opts.picker,
                }, function(sel)
                    on_decision(sel == "Confirm remove")
                end)
            end
            return
        end
        cb(err, res)
    end, req_opts)
end

function M.focus_agent(item, opts, cb)
    opts = opts or {}
    cb = cb or function(err)
        if err then notify("focus agent failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR) end
    end
    local args = { "focus", item.workspace_id }
    if item.role then
        vim.list_extend(args, { "--role", item.role })
    end
    if item.socket then
        vim.list_extend(args, { "--socket", item.socket })
    end
    if opts.client or item.client then
        vim.list_extend(args, { "--client", opts.client or item.client })
    end
    client.request(args, cb, { socket = item.socket or opts.socket })
end

function M.pick_waiting(opts, cb)
    opts = opts or {}
    local args = { "agent", "waiting" }
    if opts.all_sockets ~= false then
        table.insert(args, "--all-sockets")
    end
    client.request(args, function(err, res)
        if err then
            notify("waiting list failed: " .. (err.message or ""), vim.log.levels.ERROR)
            if cb then cb(err) end
            return
        end
        local items = (res and res.items) or {}
        if #items == 0 then
            notify("no waiting agents")
            if cb then cb(nil, {}) end
            return
        end
        ui.select(items, {
            prompt = "Waiting agents (select to focus role pane)",
            kind = "muxgrove_waiting",
            ui_select = opts.ui_select or state.opts.ui_select,
            adapter = opts.adapter or state.opts.picker,
            format_item = function(it)
                return string.format("[%s] %s role=%s (%s)", it.status or "", it.branch or it.path or "", it.role or "", it.provider or "")
            end,
        }, function(choice)
            if not choice then
                if cb then cb(nil, nil) end
                return
            end
            M.focus_agent(choice, opts, function(ferr, fres)
                if ferr then
                    notify("focus agent failed: " .. ferr.message, vim.log.levels.ERROR)
                    if cb then cb(ferr) end
                    return
                end
                if cb then cb(nil, fres) end
            end)
        end)
        if cb and opts.return_after_menu then cb(nil, items) end
    end, { tag = "muxgrove:waiting" })
end

function M.pick(opts)
    opts = opts or {}
    opts.adapter = opts.adapter or state.opts.picker
    opts.ui_select = opts.ui_select or state.opts.ui_select
    opts.ui_input = opts.ui_input or state.opts.ui_input
    return require("muxgrove.picker").open(opts)
end

---Jump between already-open worktree environments (bound, tagged, or path-matched windows) via focus; never creates environments.
---opts.scope: "local" (current project, default) or "global" (all projects).
function M.jump(opts, cb)
    opts = vim.tbl_extend("force", {}, opts or {})
    local scope = opts.scope or "local"
    if scope == "local" then scope = "project" end
    return require("muxgrove.picker").open({
        mode = "jump",
        scope = scope,
        adapter = opts.adapter or state.opts.picker,
        ui_select = opts.ui_select or state.opts.ui_select,
        ui_input = opts.ui_input or state.opts.ui_input,
        socket = opts.socket,
        placement = opts.placement,
        client = opts.client,
        cwd = opts.cwd,
        on_done = opts.on_done or cb,
    })
end

function M.new(opts, cb)
    opts = vim.tbl_extend("force", {}, opts or {})
    opts.adapter = opts.adapter or state.opts.picker
    opts.ui_select = opts.ui_select or state.opts.ui_select
    opts.ui_input = opts.ui_input or state.opts.ui_input
    return require("muxgrove.picker").prompt_create(opts, cb)
end

function M.actions(opts)
    opts = opts or {}
    local scope = opts.scope or "project"
    local p = require("muxgrove.picker")._Session.new({
        scope = scope,
        adapter = opts.adapter or state.opts.picker,
        ui_select = opts.ui_select or state.opts.ui_select,
        ui_input = opts.ui_input or state.opts.ui_input,
        notify = opts.notify,
        api = opts.api,
        actions = opts.actions,
    })
    client.list({ scope = scope, tag = false }, function(err, res)
        if err then
            notify("list failed: " .. err.message, vim.log.levels.ERROR)
            return
        end
        local ws = (res and res.workspaces) or {}
        if #ws == 0 then
            notify("no workspaces to act on")
            return
        end
        p:select(ws, {
            prompt = "Select workspace for actions",
            kind = "muxgrove_actions",
            format_item = require("muxgrove.picker").format_item,
        }, function(choice)
            if choice then p:item_actions(choice, { from_picker = false }) end
        end)
    end)
    return p
end

function M.edit_in_worktree(opts, cb)
    return require("muxgrove.files").open_in_worktree(opts, cb)
end

function M.diff_worktree(opts, cb)
    opts = opts or {}
    if not opts.workspace_id or opts.workspace_id == "" then
        if opts.interactive == false then
            local err = { code = "invalid_input", message = "diff requires workspace_id" }
            notify("diff failed: " .. err.message, vim.log.levels.ERROR)
            if cb then cb(err) end
            return
        end
        M.pick_workspace({
            prompt = "Select workspace to diff against",
            scope = opts.scope,
            socket = opts.socket,
            ui_select = opts.ui_select,
            adapter = opts.adapter,
        }, function(w)
            if not w then
                notify("diff cancelled", vim.log.levels.INFO)
                if cb then cb(nil, { cancelled = true }) end
                return
            end
            local o = vim.tbl_extend("force", opts, { workspace_id = w.workspace_id })
            require("muxgrove.files").diff_with_worktree(o, cb)
        end)
        return
    end
    return require("muxgrove.files").diff_with_worktree(opts, cb)
end

function M.statusline()
    return require("muxgrove.status").line()
end

function M.refresh_status(opts, cb)
    return require("muxgrove.status").refresh(opts, cb)
end

function M.check_health()
    return require("muxgrove.health").check()
end

return M
