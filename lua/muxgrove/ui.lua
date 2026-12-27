local M = {}

function M.notify(msg, level)
    vim.notify(msg, level or vim.log.levels.INFO, { title = "muxgrove" })
end

function M.resolve_adapter(preferred)
    if preferred and preferred ~= "auto" then
        if preferred == "snacks" then
            local ok, sp = pcall(require, "snacks.picker")
            if ok and type(sp) == "table" and type(sp.pick) == "function" then return "snacks" end
        elseif preferred == "fzf-lua" or preferred == "fzf_lua" then
            local ok, fzf = pcall(require, "fzf-lua")
            if ok and type(fzf) == "table" and type(fzf.fzf_exec) == "function" then return "fzf-lua" end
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

local function clean_prompt(prompt, fallback)
    local p = prompt or fallback or "Select"
    p = p:gsub("[\r\n]+", " "):gsub("%s+$", "")
    if not p:match(">$") then
        p = (p:gsub(":$", "")) .. "> "
    end
    return p
end

local function title_from_prompt(prompt)
    local t = (prompt or "Select"):gsub("\n.*$", ""):gsub("[%s:>]+$", "")
    return " " .. t .. " "
end

---Unified vim.ui.select-like entrypoint that follows adapter when opts.ui_select is absent.
---Always invokes cb(item, idx) once on selection or cb(nil) on cancel.
function M.select(items, opts, cb)
    opts = opts or {}
    cb = cb or function() end
    items = items or {}
    local format_item = opts.format_item or tostring
    local finished = false
    local function finish(item, idx)
        if finished then return end
        finished = true
        cb(item, idx)
    end

    if opts.ui_select then
        return opts.ui_select(items, {
            prompt = opts.prompt,
            kind = opts.kind or "muxgrove",
            format_item = format_item,
            no_hide = true,
        }, function(choice, idx)
            if not choice and idx and items[idx] then choice = items[idx] end
            finish(choice, idx)
        end)
    end

    local adapter = M.resolve_adapter(opts.adapter)
    if adapter == "fzf-lua" then
        local ok, fzf = pcall(require, "fzf-lua")
        if ok and type(fzf.fzf_exec) == "function" then
            local lines, by_line = {}, {}
            for i, it in ipairs(items) do
                local line = string.format("%d\t%s", i, format_item(it))
                lines[i] = line
                by_line[line] = { item = it, idx = i }
                by_line[line:gsub("\27%[[0-9;]*m", "")] = { item = it, idx = i }
            end
            local prompt = clean_prompt(opts.prompt, "Select")
            local winopts = vim.tbl_extend("force", {
                title = title_from_prompt(opts.prompt or opts.title),
                title_pos = "center",
            }, opts.winopts or {})
            local fzf_opts = vim.tbl_extend("force", {
                ["--delimiter"] = "\t",
                ["--with-nth"] = "2..",
                ["--layout"] = "reverse",
                ["--ansi"] = true,
            }, opts.fzf_opts or {})
            local function lookup(selected)
                if type(selected) ~= "table" then return nil, nil end
                local hit = selected[1] and by_line[selected[1]]
                if not hit and type(selected[1]) == "string" then
                    hit = by_line[selected[1]:gsub("\27%[[0-9;]*m", "")]
                end
                if hit then return hit.item, hit.idx end
                return nil, nil
            end
            return fzf.fzf_exec(lines, {
                prompt = prompt,
                no_hide = true,
                winopts = winopts,
                fzf_opts = fzf_opts,
                actions = {
                    default = function(selected)
                        local item, idx = lookup(selected)
                        finish(item, idx)
                    end,
                    esc = function() finish(nil) end,
                    ["ctrl-c"] = function() finish(nil) end,
                },
            })
        end
    elseif adapter == "snacks" then
        local ok, snacks_p = pcall(require, "snacks.picker")
        if ok and type(snacks_p.select) == "function" then
            return snacks_p.select(items, {
                prompt = opts.prompt or "Select",
                kind = opts.kind or "muxgrove",
                format_item = format_item,
                snacks = { preview = "none", layout = { preset = "select" } },
            }, function(choice, idx)
                finish(choice, idx)
            end)
        end
    end

    return vim.ui.select(items, {
        prompt = opts.prompt,
        kind = opts.kind or "muxgrove",
        format_item = format_item,
        no_hide = true,
    }, function(choice, idx)
        if not choice and idx and items[idx] then choice = items[idx] end
        finish(choice, idx)
    end)
end

---vim.ui.input wrapper honoring opts.ui_input when provided.
function M.input(opts, on_confirm)
    opts = opts or {}
    local fn = opts.ui_input or vim.ui.input
    return fn(opts, on_confirm)
end

---Build a reusable vim.ui.select-compatible function bound to adapter/ui_select override.
function M.make_select(ui_select_fn, adapter)
    return function(items, opts, cb)
        opts = vim.tbl_extend("force", { adapter = adapter }, opts or {})
        opts.ui_select = ui_select_fn
        return M.select(items, opts, cb)
    end
end

return M
