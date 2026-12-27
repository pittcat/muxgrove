local client = require("muxgrove.client")
local ui = require("muxgrove.ui")

local M = {}

M.resolve_adapter = ui.resolve_adapter

local function default_notify(adapter, msg, level)
    if adapter == "fzf-lua" then
        local s = tostring(msg or ""):gsub("\r?\n", " ")
        local maxw = math.max(24, (vim.o.columns or 80) - 8)
        if vim.fn.strdisplaywidth(s) > maxw then
            local n = vim.fn.strchars(s)
            local out, width = {}, 0
            for i = 0, n - 1 do
                local ch = vim.fn.strcharpart(s, i, 1)
                local cw = vim.fn.strdisplaywidth(ch)
                if width + cw > maxw - 1 then break end
                out[#out + 1] = ch
                width = width + cw
            end
            s = table.concat(out) .. "…"
        end
        local is_err = level ~= nil and level >= vim.log.levels.ERROR
        local function echo_now()
            vim.api.nvim_echo({ { s, is_err and "ErrorMsg" or "Normal" } }, false, { verbose = false, err = is_err or nil })
        end
        if vim.in_fast_event() then vim.schedule(echo_now) else echo_now() end
        return
    end
    ui.notify(msg, level)
end

local function strip_ansi(s)
    return tostring(s or ""):gsub("\27%[[0-9;]*m", "")
end

local function fit_col(s, w)
    s = tostring(s or "")
    local width = vim.fn.strdisplaywidth(s)
    if width <= w then
        return s .. string.rep(" ", w - width)
    end
    local lo, hi = 0, vim.fn.strchars(s)
    while lo < hi do
        local mid = math.floor((lo + hi + 1) / 2)
        if vim.fn.strdisplaywidth(vim.fn.strcharpart(s, 0, mid)) <= w - 1 then
            lo = mid
        else
            hi = mid - 1
        end
    end
    return vim.fn.strcharpart(s, 0, lo) .. "…"
end

function M.short_path(path, max_len)
    path = tostring(path or "")
    if path == "" then return "" end
    local ok, p = pcall(vim.fn.fnamemodify, path, ":~")
    path = (ok and p and p ~= "") and p or path
    max_len = max_len or 56
    if vim.fn.strdisplaywidth(path) <= max_len then
        return path
    end
    local n = vim.fn.strchars(path)
    local tail_len = math.min(n, math.max(8, max_len - 8))
    local start = math.max(0, n - tail_len)
    return "…" .. vim.fn.strcharpart(path, start, n - start)
end

local function proj_branch(e)
    if e.is_git == false then
        return tostring(e.project_name or e.window_name or e.cwd or "")
    end
    local proj = e.project_alias or e.project_name or ""
    return proj .. ":" .. (e.branch or "")
end

local function status_of(e)
    local st = e.agent_status or e.state or e.status or ""
    if st == "" then st = "-" end
    return st
end

local function format_item(it)
    if it._action or it._kind == "action" then
        return string.format("  [action] %s", it.label or "")
    end
    local pin = it.pinned and "*" or " "
    local st = status_of(it)
    local head = string.format("%s[%-7s]", pin, st)
    local target = fit_col(proj_branch(it), 26)
    local path = M.short_path(it.path or "", 56)
    return string.format("%s %s  %s", head, target, path)
end

M.format_item = format_item

local function colored_display(e)
    if e._action or e._kind == "action" then
        return "\27[36m  [action]" .. "\27[0m" .. " " .. tostring(e.label or "")
    end
    local st = status_of(e)
    local code = "37"
    if st == "running" or st == "working" or st == "online" then
        code = "32"
    elseif st == "waiting" or st == "attention" then
        code = "33"
    elseif st == "offline" or st == "-" then
        code = "90"
    end
    local tag = string.format("%s[%-7s]", e.pinned and "*" or " ", st)
    local target = fit_col(proj_branch(e), 26)
    local path = M.short_path(e.path or "", 56)
    local colored_tag = string.format("\27[%sm%s\27[0m", code, tag)
    return string.format("%s %s  %s", colored_tag, target, path)
end

local BUILTIN_TEMPLATES = { "minimal", "claude", "codex", "multi-agent", "omp" }

local function scan_toml_template_names(path, out, seen)
    local ok, f = pcall(io.open, path, "r")
    if not ok or not f then return end
    for line in f:lines() do
        local name = line:match("^%s*%[templates%.([%w%._%-]+)%]")
        if not name then
            local quoted = line:match("^%s*%[templates%.%[\"']([^\"']+)[\"']%]")
            name = quoted
        end
        if name and name ~= "" and not seen[name] then
            seen[name] = true
            table.insert(out, name)
        end
    end
    f:close()
end

local function collect_templates()
    local out, seen = {}, {}
    for _, name in ipairs(BUILTIN_TEMPLATES) do
        seen[name] = true
        table.insert(out, name)
    end
    local xdg = vim.env.XDG_CONFIG_HOME
    if not xdg or xdg == "" then
        local home = vim.env.HOME or vim.fn.expand("~")
        xdg = home and (home .. "/.config") or nil
    end
    if xdg then
        scan_toml_template_names(xdg .. "/muxgrove/config.toml", out, seen)
    end
    scan_toml_template_names((vim.fn.getcwd()) .. "/.muxgrove.toml", out, seen)
    return out
end

---Pure picker session controller used by builtin and optional adapters.
---Keeps items by table identity / ID map so stale selections never act on another row.
local Session = {}
Session.__index = Session

local session_seq = 0

function Session.new(opts)
    opts = opts or {}
    session_seq = session_seq + 1
    local self = setmetatable({}, Session)
    self._seq = session_seq
    self.opts = opts
    self.scope = opts.scope or "project"
    if self.scope == "local" then self.scope = "project" end
    self.mode = (opts.mode == "jump") and "jump" or "list"
    self.closed = false
    self.gen = 0
    self.items = {}
    self.id_map = {}
    self.action_map = {}
    self.actions = opts.actions or { "open", "background", "pin", "stop", "remove" }
    self.adapter = ui.resolve_adapter(opts.adapter)
    self.ui_select = ui.make_select(opts.ui_select, self.adapter)
    self.ui_input = opts.ui_input
    self.query = opts.query or ""
    self.picker = nil
    self.close_fn = nil
    self._fzf_win = nil
    self._fzf_buf = nil
    self._win_closing = false
    self.notify = opts.notify or function(msg, level) default_notify(self.adapter, msg, level) end
    self.api = opts.api or require("muxgrove")
    self.on_done = opts.on_done
    return self
end

function Session:select(items, sopts, cb)
    return self.ui_select(items, sopts or {}, cb)
end

function Session:input(iopts, cb)
    iopts = vim.tbl_extend("force", {}, iopts or {})
    iopts.ui_input = iopts.ui_input or self.ui_input
    return ui.input(iopts, cb)
end

function Session:_forget_window()
    self.close_fn = nil
    self.picker = nil
    self._fzf_win = nil
    self._fzf_buf = nil
end

function Session:_close_picker_window()
    if self._win_closing then return end
    self._win_closing = true
    local close_fn = self.close_fn
    local picker = self.picker
    if close_fn then
        pcall(close_fn)
    end
    if type(picker) == "table" and type(picker.close) == "function" then
        pcall(picker.close, picker)
    end
    self:_forget_window()
    self._win_closing = false
end

function Session:close()
    self.closed = true
    self.gen = self.gen + 1
    self:_close_picker_window()
end

function Session:build_entries(list_result)
    local entries = {}
    local id_map = {}
    self.action_map = {}
    local workspaces = (list_result and list_result.workspaces) or {}
    for _, w in ipairs(workspaces) do
        local entry = vim.deepcopy(w)
        entry._kind = "workspace"
        entry.workspace_id = w.workspace_id
        table.insert(entries, entry)
        id_map[w.workspace_id] = entry
    end
    if self.mode == "jump" then
        local jump_entries = {}
        local run_id_map = {}
        for _, e in ipairs(entries) do
            if e.jumpable == true or e.running == true or e.state == "running" then
                local item_entry = vim.tbl_extend("force", e, { state = "running" })
                table.insert(jump_entries, item_entry)
                run_id_map[e.workspace_id] = item_entry
            end
        end
        return jump_entries, run_id_map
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
        self.action_map[p._action] = p
    end
    return entries, id_map
end

function Session:refresh(opts, cb)
    if type(opts) == "function" then
        cb = opts
        opts = nil
    end
    opts = opts or {}
    if self.closed then
        return
    end
    if opts.query ~= nil then
        self.query = opts.query
    end
    self.gen = self.gen + 1
    local my_gen = self.gen
    local fetch = (self.mode == "jump") and client.windows or client.list
    fetch({ scope = self.scope, tag = "muxgrove:picker:" .. self._seq, socket = self.opts.socket, cwd = self.opts.cwd }, function(err, res)
        if self.closed or my_gen ~= self.gen then
            return -- stale or closed: never replace items or open picker
        end
        self.effective_scope = (type(res) == "table" and type(res.scope) == "string" and res.scope ~= "") and res.scope or self.scope
        if err then
            self.notify("list failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
            if cb then cb(err) end
            return
        end
        if self.mode == "jump" then
            local entries = {}
            for _, w in ipairs((type(res) == "table" and res.windows) or {}) do
                table.insert(entries, vim.tbl_extend("force", w, { _kind = "workspace", state = "running" }))
            end
            self.items = entries
            self.id_map = {}
        else
            local entries, id_map = self:build_entries(res)
            self.items = entries
            self.id_map = id_map
        end
        self:show_entries(cb, opts)
    end)
end

local FZF_HEADER = table.concat({
    "enter/ctrl-o:open",
    "ctrl-b:bg",
    "ctrl-s:stop",
    "ctrl-d:remove",
    "ctrl-p:pin",
    "ctrl-f:diff",
    "ctrl-a:actions",
    "ctrl-x:scope",
    "ctrl-r:refresh",
}, "  ")

local JUMP_FZF_HEADER = table.concat({
    "enter:jump",
    "ctrl-x:local/global",
    "ctrl-r:refresh",
    "esc:cancel",
}, "  ")

local function scope_label_local(self)
    return self.scope == "global" and "Global" or "Local"
end

function Session:_show_fzf(cb, opts)
    local ok, fzf = pcall(require, "fzf-lua")
    if not (ok and type(fzf.fzf_exec) == "function") then
        return false
    end
    local entries = self.items
    local lines, by_line = {}, {}
    for i, e in ipairs(entries) do
        local disp = format_item(e)
        local raw = colored_display(e)
        local line = string.format("%d\t%s", i, raw)
        local plain_line = string.format("%d\t%s", i, disp)
        lines[i] = line
        by_line[line] = e
        by_line[plain_line] = e
        by_line[strip_ansi(line)] = e
    end
    local function entry_for(selected)
        if type(selected) ~= "table" then return nil end
        local first = selected[1]
        if type(first) ~= "string" then return nil end
        local hit = by_line[first] or by_line[strip_ansi(first)]
        if hit then return hit end
        local num = first:match("^(%d+)\t")
        if num then return entries[tonumber(num)] end
        return nil
    end
    local function query_of(fzf_opts)
        local q = fzf_opts and (fzf_opts.last_query or fzf_opts.query)
        if type(q) ~= "string" then q = self.query or "" end
        self.query = q
        return q
    end

    self:_close_picker_window()
    if type(fzf.close) == "function" then
        pcall(fzf.close)
    end
    self.close_fn = function()
        local fwin, fbuf = self._fzf_win, self._fzf_buf
        local closed_by_winobj = false
        pcall(function()
            local utils = require("fzf-lua.utils")
            local winobj = utils.fzf_winobj and utils.fzf_winobj()
            if winobj and fbuf and winobj.fzf_bufnr == fbuf and not winobj.closing then
                closed_by_winobj = true
                winobj:close()
            end
        end)
        if not closed_by_winobj and fwin and vim.api.nvim_win_is_valid(fwin)
            and (not fbuf or vim.api.nvim_win_get_buf(fwin) == fbuf) then
            pcall(vim.api.nvim_win_close, fwin, true)
        end
    end

    local user_on_create = self.opts.winopts and self.opts.winopts.on_create
    local eff_scope = self.effective_scope or self.scope
    local win_title = self.mode == "jump"
        and string.format(" MuxGrove Jump (%s) ", scope_label_local(self))
        or string.format(" MuxGrove (%s) ", eff_scope)
    local winopts = vim.tbl_deep_extend("force", {
        title = win_title,
        title_pos = "center",
        width = 0.85,
        height = 0.8,
        row = 0.5,
        col = 0.5,
        border = "rounded",
        preview = { hidden = true },
    }, self.opts.winopts or {})
    winopts.on_create = function(ev)
        self._fzf_win = ev and ev.winid or nil
        self._fzf_buf = ev and ev.bufnr or nil
        if user_on_create then pcall(user_on_create, ev) end
    end

    local function open_fg(selected)
        local entry = entry_for(selected)
        if entry then self:on_choice(entry) end
    end

    local function reopen_list(q)
        return function()
            if not self.closed then
                self:refresh({ query = q })
            end
        end
    end

    local function reopen_notice(q, note)
        if self.closed then return end
        self:refresh({ query = q, header_extra = note.msg })
    end

    local actions = {
        default = open_fg,
        ["ctrl-o"] = open_fg,
        ["ctrl-b"] = {
            header = "open background",
            fn = function(selected, fzf_opts)
                local q = query_of(fzf_opts)
                local entry = entry_for(selected)
                if not entry then return end
                if entry._kind == "action" then
                    self:on_choice(entry)
                else
                    local note = {}
                    self:open_item(entry, true, {
                        notice_to_cb = function(m, l) note.msg, note.level = m, l end,
                        on_done = function() reopen_notice(q, note) end,
                    })
                end
            end,
        },
        ["ctrl-p"] = {
            header = "pin/unpin",
            fn = function(selected, fzf_opts)
                local q = query_of(fzf_opts)
                local entry = entry_for(selected)
                if not entry or entry._kind ~= "workspace" then return end
                local note = {}
                self:run_item_op("pin", entry, {
                    notice_to_cb = function(m, l) note.msg, note.level = m, l end,
                    on_done = function(err)
                        if not err then reopen_notice(q, note) end
                    end,
                })
            end,
        },
        ["ctrl-s"] = function(selected, fzf_opts)
            local q = query_of(fzf_opts)
            local entry = entry_for(selected)
            if not entry or entry._kind ~= "workspace" then return end
            self:_forget_window()
            self:run_item_op("stop", entry, {
                from_picker = true,
                on_done = function() reopen_list(q)() end,
            })
        end,
        ["ctrl-d"] = function(selected, fzf_opts)
            local q = query_of(fzf_opts)
            local entry = entry_for(selected)
            if not entry or entry._kind ~= "workspace" then return end
            self:_forget_window()
            self:run_item_op("remove", entry, {
                from_picker = true,
                on_done = function() reopen_list(q)() end,
            })
        end,
        ["ctrl-f"] = function(selected, fzf_opts)
            query_of(fzf_opts)
            local entry = entry_for(selected)
            if not entry or entry._kind ~= "workspace" then return end
            self:run_item_op("diff", entry, {})
        end,
        ["ctrl-a"] = function(selected, fzf_opts)
            local q = query_of(fzf_opts)
            local entry = entry_for(selected)
            if not entry or entry._kind ~= "workspace" then return end
            self:_forget_window()
            self:item_actions(entry, {
                from_picker = true,
                reopen = true,
                query = q,
            })
        end,
        ["ctrl-x"] = {
            header = "toggle scope",
            fn = function(_, fzf_opts)
                query_of(fzf_opts)
                self.scope = (self.scope == "global") and "project" or "global"
                self:_close_picker_window()
                self:refresh({ query = self.query })
            end,
        },
        ["ctrl-r"] = {
            header = "refresh",
            fn = function(_, fzf_opts)
                query_of(fzf_opts)
                self:_close_picker_window()
                self:refresh({ query = self.query })
            end,
        },
    }

    local keymap = vim.tbl_deep_extend("force", {
        builtin = {
            ["<C-d>"] = false,
            ["<C-b>"] = false,
            ["<C-s>"] = false,
            ["<C-p>"] = false,
            ["<C-x>"] = false,
            ["<C-r>"] = false,
            ["<C-a>"] = false,
            ["<C-o>"] = false,
            ["<C-f>"] = false,
        },
        fzf = {
            ["ctrl-b"] = false,
            ["ctrl-a"] = false,
            ["ctrl-p"] = false,
        },
    }, self.opts.keymap or {})

    local fzf_opts = vim.tbl_extend("force", {
        ["--delimiter"] = "\t",
        ["--with-nth"] = "2..",
        ["--ansi"] = true,
        ["--layout"] = "reverse",
        ["--tiebreak"] = "index",
    }, self.opts.fzf_opts or {})

    local header_text = FZF_HEADER
    local prompt_text = string.format("MuxGrove (%s)> ", self.scope)
    local fzf_actions = actions
    if self.mode == "jump" then
        header_text = JUMP_FZF_HEADER
        if #entries == 0 then
            header_text = header_text .. string.format("\nno open environments in %s scope — Ctrl-X to switch scope, or open from List first", scope_label_local(self))
        end
        prompt_text = string.format("MuxGrove Jump [%s]> ", scope_label_local(self))
        fzf_actions = {
            default = open_fg,
            ["ctrl-x"] = actions["ctrl-x"],
            ["ctrl-r"] = actions["ctrl-r"],
        }
    end
    if opts and opts.header_extra and opts.header_extra ~= "" then
        local extra = tostring(opts.header_extra):gsub("[\r\n]+", " ")
        local maxw = math.max(24, (vim.o.columns or 80) - 12)
        if vim.fn.strdisplaywidth(extra) > maxw then extra = fit_col(extra, maxw) end
        header_text = header_text .. "\n" .. extra
    end
    local fopts = {
        prompt = prompt_text,
        no_hide = true,
        no_resume = true,
        query = self.query or "",
        header = header_text,
        winopts = winopts,
        keymap = keymap,
        fzf_opts = fzf_opts,
        actions = fzf_actions,
    }
    local ret = fzf.fzf_exec(lines, fopts)
    self.fzf_handle = ret
    if cb then cb(nil, self) end
    return true
end

function Session:show_entries(cb, opts)
    opts = opts or {}
    if self.closed then return end
    local entries = self.items
    local title = string.format("MuxGrove (%s) — select or choose an action", self.effective_scope or self.scope)
    if self.mode == "jump" then
        title = string.format("MuxGrove Jump (%s) — jump to open worktree", scope_label_local(self))
        if #entries == 0 then
            title = title .. string.format(" [none running in %s; switch scope or open from List]", scope_label_local(self))
        end
    end

    if self.adapter == "snacks" then
        local ok, snacks_p = pcall(require, "snacks.picker")
        if ok and type(snacks_p.pick) == "function" then
            self:_close_picker_window()
            local sitems = {}
            for idx, e in ipairs(entries) do
                table.insert(sitems, {
                    idx = idx,
                    text = format_item(e),
                    label = e.label,
                    item = e,
                    entry = e,
                })
            end
            self.close_fn = nil
            self.picker = snacks_p.pick({
                items = sitems,
                title = title,
                preview = function() end,
                layout = { preset = "select" },
                format = function(item)
                    local e = item.entry or item.item or {}
                    if e._kind == "action" then
                        return { { "[action] ", "Function" }, { tostring(e.label or item.text or ""), "Normal" } }
                    end
                    local st = status_of(e)
                    local st_hl = "Comment"
                    if st == "running" or st == "working" or st == "online" then
                        st_hl = "String"
                    elseif st == "waiting" then
                        st_hl = "WarningMsg"
                    end
                    return {
                        { e.pinned and "*" or " ", "Special" },
                        { "[" .. st .. "]", st_hl },
                        { " " .. proj_branch(e), "Identifier" },
                        { "  " .. M.short_path(e.path or "", 56), "Comment" },
                    }
                end,
                confirm = function(picker, item)
                    if picker and picker.close then pcall(picker.close, picker) end
                    self:_forget_window()
                    if item and item.entry then
                        self:on_choice(item.entry)
                    end
                end,
            })
            if cb then cb(nil, self) end
            return
        end
    end

    if self.adapter == "fzf-lua" and self:_show_fzf(cb, opts) then
        return
    end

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
    if self.closed or not choice then return end
    if choice._kind == "action" or choice._action then
        self:run_action(choice._action)
        return
    end
    if self.mode == "jump" then
        self:jump_item(choice)
        return
    end
    if not choice.workspace_id then
        return
    end
    local id = choice.workspace_id
    local item = self.id_map[id] or choice
    if self.mode == "jump" then
        self:jump_item(item)
        return
    end
    self:open_item(item, false)
end

---Jump to an already-open tmux window (or legacy workspace item) via focus only; never opens or creates one.
function Session:jump_item(item, o)
    o = o or {}
    if not item or (not item.window_id and not item.workspace_id) then return end
    self:close()
    local focus_opts = { socket = self.opts.socket, client = self.opts.client }
    if item.window_id then
        focus_opts.window_id = item.window_id
        focus_opts.pane_id = item.pane_id
    else
        focus_opts.workspace_id = item.workspace_id
    end
    local focus_fn = (self.api and self.api.focus) or client.focus
    focus_fn(focus_opts, function(err, res)
        if err then
            self.notify("jump failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
            if o.on_done then o.on_done(err) end
            return
        end
        if o.on_done then o.on_done(nil, res) end
        if self.on_done then self.on_done(res) end
    end)
end

function Session:open_item(item, background, o)
    o = o or {}
    if not item or not item.workspace_id then return end
    local params = { workspace_id = item.workspace_id, background = background }
    if o.template and o.template ~= "" then params.template = o.template end
    if o.task and o.task ~= "" then params.task = o.task end
    self.api.open(params, function(err, res, meta)
        if not err and type(meta) == "table" and type(meta.warnings) == "table" and #meta.warnings > 0 then
            self.notify(table.concat(meta.warnings, "; "), vim.log.levels.WARN)
        end
        if err then
            if err.code == "trust_required" and err.result then
                self:offer_trust(item, err, background, o)
            else
                local msg = "open failed: " .. (err.message or tostring(err))
                if o.notice_to_cb then o.notice_to_cb(msg, vim.log.levels.ERROR) else self.notify(msg, vim.log.levels.ERROR) end
                if o.on_done then o.on_done(err) end
            end
            return
        end
        local verb = background and "Opened in background" or "Opened"
        if o.created then verb = background and "Created and opened in background" or "Created and opened" end
        local msg = string.format("%s %s (%s)", verb, item.path or item.workspace_id, res and res.focus and res.focus.status or "ready")
        if o.notice_to_cb then o.notice_to_cb(msg, vim.log.levels.INFO) else self.notify(msg, vim.log.levels.INFO) end
        if not background or o.close_on_background then
            self:close()
        end
        if o.on_done then o.on_done(nil, res) end
        if not o.silent_session_done and self.on_done then self.on_done(res) end
    end)
end

function Session:offer_trust(item, err, background, o)
    o = o or {}
    background = background or false
    local preview = err.result or {}
    local labels = { "Trust and open template", "Open with minimal template", "Cancel" }
    self.ui_select(labels, {
        prompt = "Template requires trust for " .. (item.path or item.workspace_id) .. "\nconfig digest: " .. tostring(preview.project_digest or preview.config_digest or ""),
        kind = "muxgrove_trust",
    }, function(sel)
        if sel == "Trust and open template" then
            local trust_fn = self.api.trust_project or client.trust_project
            trust_fn(item.project_id, function(terr)
                if terr then
                    self.notify("trust failed: " .. terr.message, vim.log.levels.ERROR)
                    if o.on_done then o.on_done(terr) end
                    return
                end
                self:open_item(item, background, o)
            end)
        elseif sel == "Open with minimal template" then
            local params = { workspace_id = item.workspace_id, template = "minimal", background = background }
            self.api.open(params, function(oerr, res)
                if oerr then
                    self.notify("minimal open failed: " .. oerr.message, vim.log.levels.ERROR)
                    if o.on_done then o.on_done(oerr) end
                else
                    self.notify("Opened with minimal template: " .. (item.path or item.workspace_id))
                    if not background then self:close() end
                    if o.on_done then o.on_done(nil, res) end
                    if not o.silent_session_done and self.on_done then self.on_done(res) end
                end
            end)
        else
            if o.on_done then o.on_done(nil, { cancelled = true }) end
        end
    end)
end

function Session:run_action(action)
    if action == "toggle_scope" then
        self.scope = (self.scope == "global") and "project" or "global"
        self:refresh({ query = self.query })
    elseif action == "refresh" then
        self:refresh({ query = self.query })
    elseif action == "new" then
        self:prompt_new()
    elseif action == "register" then
        client.project_add(vim.fn.getcwd(), function(err)
            if err then
                self.notify("register failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
                return
            end
            self.notify("Registered current project")
            self:refresh({ query = self.query })
        end)
    elseif action == "last" then
        self.api.last({}, function(err)
            if err then
                self.notify("last failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
            else
                self:close()
            end
        end)
    elseif action == "waiting" then
        self:close()
        self.api.pick_waiting({ ui_select = self.ui_select, adapter = self.adapter })
    end
end

function Session:prompt_new(opts)
    opts = vim.tbl_extend("force", {
        adapter = self.adapter,
        ui_select = self.opts.ui_select,
        ui_input = self.ui_input,
        api = self.api,
        notify = self.notify,
    }, opts or {})
    return M.prompt_create(opts, function(err, res)
        if self.closed then
            if opts.cb then opts.cb(err, res) end
            return
        end
        if err or (res and res.cancelled) then
            self:refresh({ query = self.query })
        elseif res and res.background then
            self:refresh({ query = self.query })
        else
            self:close()
        end
        if opts.cb then opts.cb(err, res) end
    end)
end

---Run pin/stop/remove/diff for a workspace item with consistent notification feedback.
function Session:run_item_op(op, item, o)
    o = o or {}
    local label = (item and (item.path or item.workspace_id)) or ""
    local function tell(msg, level)
        if o.notice_to_cb then o.notice_to_cb(msg, level) else self.notify(msg, level) end
    end
    if op == "pin" then
        local verb = item.pinned and "unpin" or "pin"
        client.request({ verb, item.workspace_id }, function(err)
            if err then
                tell(verb .. " failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
            else
                item.pinned = not item.pinned
                tell((item.pinned and "Pinned " or "Unpinned ") .. label, vim.log.levels.INFO)
            end
            if o.on_done then o.on_done(err) end
        end, {})
    elseif op == "stop" then
        self.api.stop({ workspace_id = item.workspace_id, ui_select = self.ui_select, adapter = self.adapter }, function(err, res)
            if err then
                self.notify("stop failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
            elseif res and res.cancelled then
                self.notify("stop cancelled", vim.log.levels.INFO)
            else
                self.notify("Stopped " .. label, vim.log.levels.INFO)
            end
            if o.on_done then o.on_done(err, res) end
        end)
    elseif op == "remove" then
        self.api.remove({ workspace_id = item.workspace_id, ui_select = self.ui_select, adapter = self.adapter }, function(err, res)
            if err then
                self.notify("remove failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
            elseif res and res.cancelled then
                self.notify("remove cancelled", vim.log.levels.INFO)
            else
                self.notify("Removed " .. ((res and res.path) or label), vim.log.levels.INFO)
            end
            if o.on_done then o.on_done(err, res) end
        end)
    elseif op == "diff" then
        self:close()
        local diff_fn = self.api.diff_worktree or require("muxgrove.files").diff_with_worktree
        local params = { workspace_id = item.workspace_id }
        if o.rel then params.rel = o.rel end
        diff_fn(params)
    end
end

function Session:item_actions(item, o)
    o = o or {}
    local prompt = string.format(
        "Action for %s (%s)",
        fit_col(proj_branch(item), 26):gsub("%s+$", ""),
        M.short_path(item.path or item.workspace_id, 48)
    )
    local actions = {
        { action = "open", label = "Open (foreground)" },
        { action = "background", label = "Open in background" },
        { action = "pin", label = item.pinned and "Unpin" or "Pin" },
        { action = "diff", label = "Diff current buffer with this worktree" },
        { action = "stop", label = "Stop environment" },
        { action = "remove", label = "Remove worktree..." },
        { action = "cancel", label = "Cancel" },
    }
    local function after_action()
        if self.closed then return end
        if o.from_picker and o.reopen ~= false then
            self:refresh({ query = o.query or self.query })
        end
    end
    self.ui_select(actions, {
        prompt = prompt,
        kind = "muxgrove_item_actions",
        format_item = function(it)
            return type(it) == "table" and it.label or tostring(it)
        end,
    }, function(choice)
        if self.closed then return end
        local act = type(choice) == "table" and choice.action or choice
        if act == "open background" then act = "background" end
        if not act or act == "cancel" then
            after_action()
            if o.on_done then o.on_done(nil, { cancelled = true }) end
            return
        end
        if act == "open" then
            self:open_item(item, false, {
                on_done = function(err)
                    if err then after_action() end
                end,
            })
        elseif act == "background" then
            self:open_item(item, true, {
                on_done = function() after_action() end,
            })
        elseif act == "pin" or act == "stop" or act == "remove" then
            self:run_item_op(act, item, {
                on_done = function() after_action() end,
            })
        elseif act == "diff" then
            self:run_item_op("diff", item, {})
        end
    end)
end

---Unified interactive create flow shared by :MuxGroveNew and the picker "+ New worktree..." action.
---opts: branch, start, template, task, background (default false), interactive (default true),
---adapter, ui_select, ui_input, api, notify, cb. Cancellation has zero side effects.
function M.prompt_create(opts, cb)
    opts = vim.tbl_extend("force", {}, opts or {})
    cb = cb or opts.cb
    local session = Session.new(opts)
    local notify_fn = session.notify
    local api = session.api
    local background = opts.background == true
    local interactive = opts.interactive ~= false
    local done_called = false
    local function finish(err, res)
        if done_called then return end
        done_called = true
        if cb then cb(err, res) end
    end

    local branch, start_pt, tmpl, task

    local function do_open()
        local item = {
            workspace_id = session._created_ws_id,
            path = session._created_path or branch,
            project_id = opts.project_id,
        }
        session:open_item(item, background, {
            template = tmpl,
            task = task,
            created = true,
            silent_session_done = true,
            on_done = function(err, ores)
                if err then
                    finish(err)
                    return
                end
                if ores and ores.cancelled then
                    notify_fn("worktree created but open cancelled: " .. tostring(item.path), vim.log.levels.WARN)
                    finish(nil, { cancelled = true, created = true, workspace_id = item.workspace_id })
                    return
                end
                finish(nil, { create = session._created_res, open = ores, workspace_id = item.workspace_id, background = background })
            end,
        })
    end

    local function do_create()
        local copts = {
            branch = branch,
            start = start_pt,
            template = tmpl,
            no_open = true,
        }
        api.create(copts, function(err, cres)
            if err then
                notify_fn("create failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
                finish(err)
                return
            end
            local ws_id = cres and cres.workspace_id
            if not ws_id or ws_id == "" then
                local perr = { code = "protocol_error", message = "create returned no workspace_id" }
                notify_fn(perr.message, vim.log.levels.ERROR)
                finish(perr)
                return
            end
            session._created_ws_id = ws_id
            session._created_path = cres.path
            session._created_res = cres
            do_open()
        end)
    end

    local function step_task()
        if opts.task ~= nil or not interactive then
            task = (opts.task and opts.task ~= "") and opts.task or nil
            do_create()
            return
        end
        session:input({ prompt = "Initial task prompt (optional, <CR> to skip): " }, function(t)
            if t == nil then
                finish(nil, { cancelled = true })
                return
            end
            t = vim.trim(t)
            task = t ~= "" and t or nil
            do_create()
        end)
    end

    local function step_template()
        if opts.template ~= nil or not interactive then
            tmpl = (opts.template and opts.template ~= "" and opts.template ~= "default") and opts.template or nil
            step_task()
            return
        end
        local choices = { { label = "Default (project / auto)", value = nil } }
        for _, name in ipairs(collect_templates()) do
            table.insert(choices, { label = name, value = name })
        end
        session:select(choices, {
            prompt = "Select template (Default keeps project/builtin config)",
            kind = "muxgrove_template",
            format_item = function(c) return c.label end,
        }, function(choice)
            if not choice then
                finish(nil, { cancelled = true })
                return
            end
            tmpl = (type(choice) == "table") and choice.value or nil
            if type(choice) == "string" and choice ~= "" then
                tmpl = (choice:match("^Default")) and nil or choice
            end
            step_task()
        end)
    end

    local function step_start()
        if opts.start ~= nil or not interactive then
            start_pt = (opts.start and opts.start ~= "") and opts.start or nil
            step_template()
            return
        end
        session:input({ prompt = "Start point (optional, default HEAD): " }, function(s)
            if s == nil then
                finish(nil, { cancelled = true })
                return
            end
            s = vim.trim(s)
            start_pt = s ~= "" and s or nil
            step_template()
        end)
    end

    if opts.branch and vim.trim(tostring(opts.branch)) ~= "" then
        branch = vim.trim(tostring(opts.branch))
        step_start()
        return session
    end

    session:input({ prompt = "New branch name: " }, function(b)
        if b == nil then
            finish(nil, { cancelled = true })
            return
        end
        b = vim.trim(b)
        if b == "" then
            notify_fn("branch name is required; new worktree cancelled", vim.log.levels.WARN)
            finish(nil, { cancelled = true })
            return
        end
        branch = b
        step_start()
    end)
    return session
end

function M.open(opts)
    local session = Session.new(opts)
    session:refresh()
    return session
end

M._Session = Session

return M
