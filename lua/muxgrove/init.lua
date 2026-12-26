local client = require("muxgrove.client")

local M = {}

local state = {
    setup_done = false,
    opts = {
        binary = "muxgrove",
        picker = "auto",
    },
}

function M.setup(opts)
    state.opts = vim.tbl_deep_extend("force", state.opts, opts or {})
    state.setup_done = true
    client.setup(state.opts)
    return M
end

function M.get_config()
    return vim.deepcopy(state.opts)
end

local function notify(msg, level)
    vim.notify(msg, level or vim.log.levels.INFO, { title = "muxgrove" })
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
    cb = cb or function() end
    local ws_id = opts.workspace_id
    if not ws_id or ws_id == "" then
        -- Resolve from CLI list current item or ask picker; require workspace_id when non-interactive.
        cb({ code = "invalid_input", message = "stop requires workspace_id" })
        return
    end
    local args = { "stop", ws_id }
    if opts.confirm_token then
        vim.list_extend(args, { "--confirm", opts.confirm_token })
        client.request(args, function(err, res)
            cb(err, res)
        end, {})
        return
    end
    client.request(args, function(err, res, meta)
        if err and err.code == "confirmation_required" and type(res) == "table" and res.confirm_token then
            local preflight = res
            local on_decision = function(approved)
                if not approved then
                    cb(nil, { cancelled = true, preflight = preflight })
                    return
                end
                local confirm_args = { "stop", ws_id, "--confirm", preflight.confirm_token }
                client.request(confirm_args, function(cerr, cres)
                    cb(cerr, cres)
                end, {})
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
                local ui = opts.ui_select or vim.ui.select
                ui(labels, { prompt = "Stop environment on " .. (preflight.path or ws_id) .. "?" }, function(sel)
                    on_decision(sel == "Confirm stop")
                end)
            end
            return
        end
        cb(err, res, meta)
    end, {})
end

---Two-step remove with impact display and UI confirmation. Cancel makes no destructive call.
function M.remove(opts, cb)
    opts = opts or {}
    cb = cb or function() end
    local ws_id = opts.workspace_id
    if not ws_id or ws_id == "" then
        cb({ code = "invalid_input", message = "remove requires workspace_id" })
        return
    end
    local args = { "remove", ws_id }
    if opts.confirm_token then
        vim.list_extend(args, { "--confirm", opts.confirm_token })
        client.request(args, function(err, res) cb(err, res) end, {})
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
                if preflight.blocked then
                    cb({ code = "conflict", message = "remove blocked by preflight: " .. table.concat(preflight.reasons or {}, "; "), preflight = preflight })
                    return
                end
                client.request({ "remove", ws_id, "--confirm", preflight.confirm_token }, function(cerr, cres)
                    cb(cerr, cres)
                end, {})
            end
            if opts.confirm then
                local ok, ret = pcall(opts.confirm, preflight, on_decision)
                if not ok then
                    on_decision(false)
                elseif type(ret) == "boolean" then
                    on_decision(ret)
                end
            else
                local ui = opts.ui_select or vim.ui.select
                local prompt = string.format("Remove worktree %s (branch %s kept)? tracked=%d untracked=%d", preflight.path or ws_id, preflight.branch or "", (preflight.git_status or {}).tracked_count or 0, (preflight.git_status or {}).untracked_count or 0)
                ui({ "Cancel", "Confirm remove" }, { prompt = prompt }, function(sel)
                    on_decision(sel == "Confirm remove")
                end)
            end
            return
        end
        cb(err, res)
    end, {})
end

function M.focus_agent(item, opts, cb)
    opts = opts or {}
    cb = cb or function() end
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
        local ui = opts.ui_select or vim.ui.select
        ui(items, {
            prompt = "Waiting agents (select to focus role pane)",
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
    return require("muxgrove.picker").open(opts)
end

function M.actions(opts)
    opts = opts or {}
    local p = require("muxgrove.picker")._Session.new(opts)
    client.list({ scope = opts.scope or "project" }, function(err, res)
        if err then
            notify("list failed: " .. err.message, vim.log.levels.ERROR)
            return
        end
        local ws = (res and res.workspaces) or {}
        if #ws == 0 then
            notify("no workspaces to act on")
            return
        end
        vim.ui.select(ws, {
            prompt = "Select workspace for actions",
            format_item = require("muxgrove.picker").format_item,
        }, function(choice)
            if choice then p:item_actions(choice) end
        end)
    end, { tag = "muxgrove:actions" })
end

function M.edit_in_worktree(opts, cb)
    return require("muxgrove.files").open_in_worktree(opts, cb)
end

function M.diff_worktree(opts, cb)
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
