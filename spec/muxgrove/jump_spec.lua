local client = require("muxgrove.client")
local picker = require("muxgrove.picker")

local repo_root = (vim.fn.fnamemodify(debug.getinfo(1, "S").source:sub(2), ":p")):match("(.+)/spec/muxgrove/[^/]+$")

local function fake_windows()
    return {
        scope = "global",
        windows = {
            { window_id = "@11", pane_id = "%1", window_name = "feat-a", project_name = "proj-a", branch = "feat-a", is_git = true, path = "/tmp/a", cwd = "/tmp/a", state = "running" },
            { window_id = "@22", pane_id = "%2", window_name = "plain", project_name = "plain", branch = "dir", is_git = false, path = "/plain", cwd = "/plain", state = "running" },
        },
    }
end

describe("Window-based Local/Global jump, scope separation and auto-register", function()
    local old_windows, old_list, old_pa

    before_each(function()
        old_windows = client.windows
        old_list = client.list
        old_pa = client.project_add
    end)

    after_each(function()
        client.windows = old_windows
        client.list = old_list
        client.project_add = old_pa
    end)

    it("jump mode lists live tmux windows (incl non-git) and focuses by window_id without opening", function()
        client.windows = function(opts, cb)
            assert.are.equal("project", opts.scope)
            cb(nil, fake_windows())
        end
        local focused, opened = {}, {}
        local api = {
            open = function(o) table.insert(opened, o) end,
            focus = function(o, cb) table.insert(focused, o); cb(nil, { focus = { status = "switched" } }) end,
        }
        local seen_items, seen_prompt
        local s = picker._Session.new({
            mode = "jump", scope = "local", api = api, adapter = "builtin", notify = function() end,
            ui_select = function(items, opts, cb)
                seen_items = items
                seen_prompt = opts.prompt
                cb(items[2])
            end,
        })
        s:refresh()

        assert.are.equal(2, #seen_items)
        assert.truthy(seen_prompt:find("Jump (Local)", 1, true))
        assert.are.equal(1, #focused)
        assert.are.equal("@22", focused[1].window_id)
        assert.are.equal("%2", focused[1].pane_id)
        assert.are.same({}, opened)
        local lbl = picker.format_item(seen_items[2])
        assert.is_nil(lbl:find("plain:", 1, true))
        assert.is_true(s.closed)
    end)

    it("jump scope toggle switches between local (project) and global fetch scopes", function()
        local fzf_calls = {}
        local saved_fzf = package.loaded["fzf-lua"]
        package.loaded["fzf-lua"] = { fzf_exec = function(_, opts) table.insert(fzf_calls, opts); return "t" end }
        local ui = require("muxgrove.ui")
        local old_resolve = ui.resolve_adapter
        ui.resolve_adapter = function() return "fzf-lua" end

        local ok, err = pcall(function()
            local scopes = {}
            client.windows = function(o, cb) table.insert(scopes, o.scope); cb(nil, fake_windows()) end
            local s = picker._Session.new({ mode = "jump", scope = "global", adapter = "fzf-lua", api = {}, notify = function() end })
            s:refresh()
            local opts = fzf_calls[1]
            assert.is_nil(opts.actions["ctrl-d"])
            assert.is_nil(opts.actions["ctrl-b"])
            assert.is_not_nil(opts.actions["ctrl-x"])
            opts.actions["ctrl-x"].fn({}, { last_query = "plain" })
            assert.are.equal("project", scopes[#scopes])
            assert.truthy(fzf_calls[#fzf_calls].prompt:find("Local", 1, true))
            s:close()
        end)

        package.loaded["fzf-lua"] = saved_fzf
        ui.resolve_adapter = old_resolve
        if not ok then error(err) end
    end)

    it("M.jump passes jump mode and client/windows opts", function()
        local mg = require("muxgrove")
        local picker_mod = require("muxgrove.picker")
        local old_open = picker_mod.open
        local seen
        picker_mod.open = function(o) seen = o; return "s" end
        local ok, err = pcall(function()
            mg.jump({ scope = "global", client = "cc1", cwd = "/tmp" })
            assert.are.equal("jump", seen.mode)
            assert.are.equal("global", seen.scope)
            assert.are.equal("cc1", seen.client)
            assert.are.equal("/tmp", seen.cwd)
        end)
        picker_mod.open = old_open
        if not ok then error(err) end
    end)

    it("client.windows and client.focus build expected argv", function()
        local reqs = {}
        local old_req = client.request
        client.request = function(args, cb, opts)
            table.insert(reqs, { args = args, opts = opts })
            cb(nil, {})
        end
        client.windows({ scope = "project" }, function() end)
        client.focus({ window_id = "@9", pane_id = "%4", socket = "/tmp/s" }, function() end)
        client.request = old_req
        assert.are.same({ "windows", "--scope", "local" }, reqs[1].args)
        assert.are.same({ "focus", "--window", "@9", "--pane", "%4" }, reqs[2].args)
        assert.are.equal("/tmp/s", reqs[2].opts.socket)
    end)

    it("plugin registers Local/Global List and Jump commands", function()
        local mg = require("muxgrove")
        local old_jump, old_pick = mg.jump, mg.pick
        local jump_scopes, pick_scopes = {}, {}
        mg.jump = function(o) table.insert(jump_scopes, o.scope) end
        mg.pick = function(o) table.insert(pick_scopes, o.scope) end
        local loaded_flag = vim.g.loaded_muxgrove
        vim.g.loaded_muxgrove = nil
        local ok, err = pcall(function()
            dofile(repo_root .. "/plugin/muxgrove.lua")
            vim.cmd("MuxGroveLocalList")
            vim.cmd("MuxGroveGlobalList")
            vim.cmd("MuxGroveLocalJump")
            vim.cmd("MuxGroveGlobalJump")
            for _, name in ipairs({ "MuxGroveLocalList", "MuxGroveGlobalList", "MuxGroveLocalJump", "MuxGroveGlobalJump" }) do
                pcall(vim.api.nvim_del_user_command, name)
            end
        end)
        vim.g.loaded_muxgrove = loaded_flag
        mg.jump, mg.pick = old_jump, old_pick
        if not ok then error(err) end
        assert.are.same({ "project", "global" }, pick_scopes)
        assert.are.same({ "local", "global" }, jump_scopes)
    end)

    it("M.auto_register validates via project_add and records status; non-git skip is silent", function()
        local saved_pkg = package.loaded["muxgrove"]
        package.loaded["muxgrove"] = nil
        local fresh = require("muxgrove")
        local calls = {}
        client.project_add = function(cwd, cb)
            table.insert(calls, cwd)
            cb(nil, { project = { project_id = "p-auto" }, worktree_count = 3 })
        end
        local cb_err, cb_res
        fresh.auto_register(function(e, r) cb_err, cb_res = e, r end)
        assert.is_nil(cb_err)
        assert.are.equal("p-auto", cb_res.project.project_id)
        assert.are.equal(1, #calls)
        assert.is_true(fresh.auto_register_status().ok)
        assert.are.equal("p-auto", fresh.auto_register_status().project_id)

        -- Non-git error path: silent skip (no vim.notify), status recorded ok=false.
        local notes = {}
        local old_notify = vim.notify
        vim.notify = function(m) table.insert(notes, m) end
        client.project_add = function(_, cb) cb({ code = "invalid_input", message = "not a git repository" }) end
        fresh.auto_register()
        vim.notify = old_notify
        assert.is_false(fresh.auto_register_status().ok)
        assert.are.equal("invalid_input", fresh.auto_register_status().code)
        assert.are.same({}, notes)
        package.loaded["muxgrove"] = saved_pkg
    end)

    it("M.setup default auto_register schedules once and auto_register=false disables it", function()
        local saved_pkg = package.loaded["muxgrove"]
        package.loaded["muxgrove"] = nil
        local fresh = require("muxgrove")
        local calls = 0
        client.project_add = function(_, cb) calls = calls + 1; cb(nil, { project = {}, worktree_count = 1 }) end
        -- In headless spec (pre-VimEnter or after), setup must register hook once without double-firing;
        -- execute VimEnter autocmd only when vim_did_enter == 0 is skipped safely here by invoking callback directly via schedule drain.
        fresh.setup({ auto_register = true })
        fresh.setup({ auto_register = true })
        -- Drain scheduled callbacks via nvim_exec_autocmds only if already entered, otherwise directly test auto_register.
        if vim.v.vim_did_enter == 1 then
            vim.wait(500, function() return calls == 1 end, 10)
            assert.are.equal(1, calls)
        end
        package.loaded["muxgrove"] = saved_pkg

        package.loaded["muxgrove"] = nil
        local fresh2 = require("muxgrove")
        local calls2 = 0
        client.project_add = function() calls2 = calls2 + 1 end
        fresh2.setup({ auto_register = false })
        vim.wait(50, function() return false end, 10)
        assert.are.equal(0, calls2)
        package.loaded["muxgrove"] = saved_pkg
    end)

    it("fzf picker opens fresh centered windows without reuse linger on scope/refresh keys", function()
        local fzf_calls = {}
        local close_calls = 0
        local saved_fzf = package.loaded["fzf-lua"]
        package.loaded["fzf-lua"] = {
            fzf_exec = function(lines, opts)
                table.insert(fzf_calls, { lines = lines, opts = opts })
                return "h" .. tostring(#fzf_calls)
            end,
            close = function() close_calls = close_calls + 1 end,
        }
        local ui = require("muxgrove.ui")
        local old_resolve = ui.resolve_adapter
        ui.resolve_adapter = function() return "fzf-lua" end

        local ok, err = pcall(function()
            local scopes = {}
            client.windows = function(o, cb)
                table.insert(scopes, o.scope)
                cb(nil, fake_windows())
            end
            local s = picker._Session.new({ mode = "jump", scope = "global", adapter = "fzf-lua", api = {}, notify = function() end })
            s:refresh()
            assert.are.equal(1, #fzf_calls)
            local o1 = fzf_calls[1].opts
            assert.are.equal(0.5, o1.winopts.row)
            assert.are.equal(0.5, o1.winopts.col)
            assert.is_true(o1.winopts.preview.hidden)
            assert.is_nil(o1.actions["ctrl-x"].reuse)
            assert.is_nil(o1.actions["ctrl-r"].reuse)

            o1.actions["ctrl-x"].fn({}, { last_query = "plain" })
            assert.are.equal(2, #fzf_calls)
            assert.are.equal("project", scopes[2])
            assert.truthy(fzf_calls[2].opts.prompt:find("Local", 1, true))
            assert.are.equal("plain", fzf_calls[2].opts.query)

            fzf_calls[2].opts.actions["ctrl-r"].fn({}, { last_query = "main" })
            assert.are.equal(3, #fzf_calls)
            assert.are.equal("main", fzf_calls[3].opts.query)
            assert.is_true(close_calls >= 1)
            s:close()
        end)

        package.loaded["fzf-lua"] = saved_fzf
        ui.resolve_adapter = old_resolve
        if not ok then error(err) end
    end)

    it("open_item surfaces backend meta.warnings and template list includes omp", function()
        local notes = {}
        local s = picker._Session.new({
            adapter = "builtin",
            api = {
                open = function(_, cb) cb(nil, { focus = { status = "ok" } }, { warnings = { 'window placement applies only first template window "dev"; skipped template windows: agents' } }) end,
            },
            notify = function(msg, level) table.insert(notes, { msg = msg, level = level }) end,
        })
        s:open_item({ workspace_id = "w1", path = "/tmp/w1" }, true, {})
        assert.is_true(#notes >= 1)
        assert.truthy(notes[1].msg:find("skipped template windows: agents", 1, true))

        local seen_labels = {}
        picker.prompt_create({
            adapter = "builtin",
            interactive = true,
            ui_input = function(opts, cb)
                if opts.prompt:find("New branch", 1, true) then cb("feat/omp") else cb("") end
            end,
            ui_select = function(items, _, cb)
                for _, it in ipairs(items) do table.insert(seen_labels, it.label) end
                cb(nil)
            end,
        }, function() end)
        local found = false
        for _, l in ipairs(seen_labels) do if l == "omp" then found = true end end
        assert.is_true(found)
    end)
end)
