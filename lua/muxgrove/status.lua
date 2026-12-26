local client = require("muxgrove.client")

local M = {}

local state = {
    cache = {
        text = "",
        items = {},
        updated_at = 0,
        by_workspace = {},
    },
    notified_keys = {},
    notify_count = 0,
}

function M.line()
    return state.cache.text or ""
end

function M.statusline()
    return M.line()
end

function M.cache()
    return vim.deepcopy(state.cache)
end

function M._reset_for_test()
    state.cache = { text = "", items = {}, updated_at = 0, by_workspace = {} }
    state.notified_keys = {}
    state.notify_count = 0
end

function M.notify_count()
    return state.notify_count
end

local function item_key(it)
    return table.concat({
        tostring(it.socket or ""),
        tostring(it.workspace_id or ""),
        tostring(it.role or ""),
        tostring(it.provider or ""),
        tostring(it.event_at or 0),
        tostring(it.status or ""),
    }, "|")
end

---Recompute cached text and notify once per distinct waiting event.
---Pure in-memory updates given items; notify_fn injectable for tests.
function M.apply_items(items, opts)
    opts = opts or {}
    local notify_fn = opts.notify or function(msg)
        vim.notify(msg, vim.log.levels.INFO, { title = "muxgrove waiting" })
    end
    local by_ws = {}
    local waiting_count = 0
    local working_count = 0
    local active_waiting_keys = {}

    for _, it in ipairs(items or {}) do
        local st = it.status or "unknown"
        if st == "waiting" then
            waiting_count = waiting_count + 1
            local k = item_key(it)
            active_waiting_keys[k] = true
            if not state.notified_keys[k] then
                state.notified_keys[k] = true
                state.notify_count = state.notify_count + 1
                notify_fn(string.format("Agent waiting: %s role=%s (%s)", it.branch or it.path or it.workspace_id, it.role or "", it.provider or ""))
            end
        elseif st == "working" then
            working_count = working_count + 1
        end
        if it.workspace_id then
            by_ws[it.workspace_id] = by_ws[it.workspace_id] or {}
            table.insert(by_ws[it.workspace_id], { role = it.role, status = st, socket = it.socket })
        end
    end

    -- Bound dedup map memory without dropping keys for still-active waiting items.
    local total_keys = 0
    for _ in pairs(state.notified_keys) do total_keys = total_keys + 1 end
    if total_keys > 1024 then
        for k in pairs(state.notified_keys) do
            if not active_waiting_keys[k] then
                state.notified_keys[k] = nil
            end
        end
    end

    local text = ""
    if waiting_count > 0 then
        text = string.format("MG wait:%d", waiting_count)
        if working_count > 0 then
            text = text .. string.format(" work:%d", working_count)
        end
    elseif working_count > 0 then
        text = string.format("MG work:%d", working_count)
    end

    state.cache = {
        text = text,
        items = vim.deepcopy(items or {}),
        updated_at = vim.uv.now(),
        by_workspace = by_ws,
    }
    return state.cache
end

---Fetch agent statuses asynchronously and update cache; statusline() itself never spawns processes.
function M.refresh(opts, cb)
    opts = opts or {}
    cb = cb or function() end
    local args = { "agent", "status" }
    if opts.all_sockets ~= false then
        table.insert(args, "--all-sockets")
    end
    client.request(args, function(err, res)
        if err then
            cb(err, nil)
            return
        end
        local items = (res and res.items) or {}
        local cache = M.apply_items(items, opts)
        cb(nil, cache)
    end, { tag = "muxgrove:status_refresh" })
end

return M
