local client = require("muxgrove.client")

local M = {}

local function default_notify(msg, level)
    vim.notify(msg, level or vim.log.levels.INFO, { title = "muxgrove" })
end

---Choose picker adapter: explicit > snacks (if loaded) > fzf-lua (if loaded) > builtin vim.ui.select.
local function resolve_adapter(preferred)
    if preferred and preferred ~= "auto" then
        if preferred == "snacks" then
            local ok = pcall(require, "snacks.picker")
            if ok then return "snacks" end
        elseif preferred == "fzf-lua" or preferred == "fzf_lua" then
            local ok = pcall(require, "fzf-lua")
            if ok then return "fzf-lua" end
        end
        return "builtin"
    end
    local ok_snacks, snacks_p = pcall(require, "snacks.picker")
    if ok_snacks and type(snacks_p) == "table" and type(snacks_p.pick) == "function" then
        return "snacks"
    end
    local ok_fzf, fzf = pcall(require, "fzf-lua")
    if ok_fzf and type(fzf) == "table" and type(fzf.fzf_exec) == "function" then
        return "fzf-lua"
    end
    return "builtin"
end

M.resolve_adapter = resolve_adapter

local function format_item(it)
    if it._action then
        return "  " .. it.label
    end
    local proj = it.project_alias or it.project_name or ""
    local pin = it.pinned and "*" or " "
    local st = it.agent_status or it.state or it.status or ""
    return string.format("%s [%s] %s:%s  (%s)", pin, st, proj, it.branch or "", it.path or "")
end

M.format_item = format_item

---Pure picker session controller used by both builtin and optional adapters.
---Keeps items by table identity / ID map so stale selections never act on another row.
local Session = {}
Session.__index = Session

function Session.new(opts)
    opts = opts or {}
    local self = setmetatable({}, Session)
    self.opts = opts
    self.scope = opts.scope or "project"
    self.closed = false
    self.gen = 0
    self.items = {}
    self.id_map = {}
    self.action_map = {}
    self.actions = opts.actions or { "open", "background", "pin", "stop", "remove" }
    self.adapter = resolve_adapter(opts.adapter)
    self.ui_select = opts.ui_select or vim.ui.select
    self.notify = opts.notify or default_notify
    self.api = opts.api or require("muxgrove")
    self.on_done = opts.on_done
    return self
end

function Session:close()
    self.closed = true
    self.gen = self.gen + 1
end

function Session:build_entries(list_result)
    local entries = {}
    local id_map = {}
    local workspaces = (list_result and list_result.workspaces) or {}
    for _, w in ipairs(workspaces) do
        local entry = vim.deepcopy(w)
        entry._kind = "workspace"
        entry.workspace_id = w.workspace_id
        table.insert(entries, entry)
        id_map[w.workspace_id] = entry
    end
    local scope_label = (self.scope == "global") and "Switch to current project scope" or "Switch to global search"
    local pseudo = {
        { _kind = "action", _action = "toggle_scope", label = scope_label },
        { _kind = "action", _action = "new", label = "+ New worktree..." },
        { _kind = "action", _action = "register", label = "+ Register current project" },
        { _kind = "action", _action = "last", label = "Return to previous location (last)" },
        { _kind = "action", _action = "waiting", label = "Show waiting agents" },
        { _kind = "action", _action = "refresh", label = "Refresh list" },
    }
    for _, p in ipairs(pseudo) do
        table.insert(entries, p)
    end
    return entries, id_map
end

function Session:refresh(cb)
    if self.closed then
        return
    end
    self.gen = self.gen + 1
    local my_gen = self.gen
    client.list({ scope = self.scope, tag = "muxgrove:picker" }, function(err, res)
        if self.closed or my_gen ~= self.gen then
            return -- stale or closed: never replace items or open picker
        end
        if err then
            self.notify("list failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
            if cb then cb(err) end
            return
        end
        local entries, id_map = self:build_entries(res)
        self.items = entries
        self.id_map = id_map
        self:show_entries(cb)
    end)
end

function Session:show_entries(cb)
    local entries = self.items
    local title = string.format("MuxGrove (%s) — select or choose an action", self.scope)
    if self.adapter == "snacks" then
        local ok, snacks_p = pcall(require, "snacks.picker")
        if ok and type(snacks_p.pick) == "function" then
            local sitems = {}
            for idx, e in ipairs(entries) do
                table.insert(sitems, { idx = idx, text = format_item(e), item = e, entry = e })
            end
            snacks_p.pick({
                items = sitems,
                title = title,
                format = function(item) return { { item.text } } end,
                confirm = function(picker, item)
                    if picker and picker.close then pcall(picker.close, picker) end
                    if item and item.entry then
                        self:on_choice(item.entry)
                    end
                end,
            })
            return
        end
    end
    if self.adapter == "fzf-lua" then
        local ok, fzf = pcall(require, "fzf-lua")
        if ok and type(fzf.fzf_exec) == "function" then
            local lines = {}
            local by_line = {}
            for _, e in ipairs(entries) do
                local line = format_item(e)
                table.insert(lines, line)
                by_line[line] = e
            end
            fzf.fzf_exec(lines, {
                prompt = string.format("MuxGrove (%s)> ", self.scope),
                actions = {
                    ["default"] = function(selected)
                        if self.closed or type(selected) ~= "table" then
                            return
                        end
                        local entry = by_line[selected[1]]
                        if entry then
                            self:on_choice(entry)
                        end
                    end,
                },
            })
            if cb then cb(nil, self) end
            return
        end
    end
    -- Default builtin vim.ui.select (no third-party dependency).
    self.ui_select(entries, {
        prompt = title,
        kind = "muxgrove",
        format_item = format_item,
    }, function(choice, idx)
        if self.closed then return end
        if not choice and idx then
            choice = self.items[idx]
        end
        if choice then
            self:on_choice(choice)
        end
    end)
    if cb then cb(nil, self) end
end

function Session:on_choice(choice)
    if choice._kind == "action" or choice._action then
        self:run_action(choice._action)
        return
    end
    if not choice.workspace_id then
        return
    end
    -- Lookup by ID map to confirm still current, but act on canonical ID.
    local id = choice.workspace_id
    local item = self.id_map[id] or choice
    self:open_item(item, false)
end

function Session:open_item(item, background)
    self.api.open({ workspace_id = item.workspace_id, background = background }, function(err, res)
        if err then
            if err.code == "trust_required" and item and err.result then
                self:offer_trust(item, err)
            else
                self.notify("open failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
            end
            return
        end
        self.notify(string.format("Opened %s (%s)", item.path or item.workspace_id, res.focus and res.focus.status or "ready"))
        self:close()
        if self.on_done then self.on_done(res) end
    end)
end

function Session:offer_trust(item, err)
    local preview = err.result or {}
    self.ui_select({ "Trust and open template", "Open with minimal template", "Cancel" }, {
        prompt = "Template requires trust for " .. (item.path or item.workspace_id) .. "\nconfig digest: " .. tostring(preview.project_digest or preview.config_digest or ""),
    }, function(sel)
        if sel == "Trust and open template" then
            self.api.trust_project(item.project_id, function(terr)
                if terr then
                    self.notify("trust failed: " .. terr.message, vim.log.levels.ERROR)
                    return
                end
                self:open_item(item, false)
            end)
        elseif sel == "Open with minimal template" then
            self.api.open({ workspace_id = item.workspace_id, template = "minimal" }, function(oerr)
                if oerr then
                    self.notify("minimal open failed: " .. oerr.message, vim.log.levels.ERROR)
                else
                    self:close()
                end
            end)
        end
    end)
end

function Session:run_action(action)
    if action == "toggle_scope" then
        self.scope = (self.scope == "global") and "project" or "global"
        self:refresh()
    elseif action == "refresh" then
        self:refresh()
    elseif action == "new" then
        self.prompt_new()
    elseif action == "register" then
        client.project_add(vim.fn.getcwd(), function(err)
            if err then
                self.notify("register failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
                return
            end
            self.notify("Registered current project")
            self:refresh()
        end)
    elseif action == "last" then
        self.api.last({}, function(err)
            if err then self.notify("last failed: " .. err.message, vim.log.levels.ERROR) end
        end)
    elseif action == "waiting" then
        self.api.pick_waiting({ ui_select = self.ui_select })
    end
end

function Session:prompt_new()
    vim.ui.input({ prompt = "New branch name: " }, function(branch)
        if not branch or branch == "" then
            return
        end
        vim.ui.input({ prompt = "Start point (optional): " }, function(start)
            self.api.create({ branch = branch, start = start, background = true }, function(err, res)
                if err then
                    self.notify("create failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
                    return
                end
                local ws_id = res.workspace_id
                self:refresh(function()
                    if ws_id then
                        self:open_item({ workspace_id = ws_id, path = res.path }, false)
                    end
                end)
            end)
        end)
    end)
end

function Session:item_actions(item)
    local actions = { "open", "open background", "pin", "stop", "remove", "cancel" }
    self.ui_select(actions, { prompt = "Action for " .. (item.branch or item.workspace_id) }, function(sel)
        if not sel or sel == "cancel" then
            return
        end
        if sel == "open" then
            self:open_item(item, false)
        elseif sel == "open background" then
            self:open_item(item, true)
        elseif sel == "pin" then
            client.request({ "pin", item.workspace_id }, function(err)
                if err then self.notify(err.message, vim.log.levels.ERROR) end
            end, {})
        elseif sel == "stop" then
            self.api.stop({ workspace_id = item.workspace_id }, function(err)
                if err then self.notify("stop failed: " .. err.message, vim.log.levels.ERROR) end
            end)
        elseif sel == "remove" then
            self.api.remove({ workspace_id = item.workspace_id, ui_select = self.ui_select }, function(err, res)
                if err then
                    self.notify("remove failed: " .. err.message, vim.log.levels.ERROR)
                elseif res and res.cancelled then
                    self.notify("remove cancelled")
                else
                    self:refresh()
                end
            end)
        end
    end)
end

function M.open(opts)
    local session = Session.new(opts)
    session:refresh()
    return session
end

M._Session = Session

return M
