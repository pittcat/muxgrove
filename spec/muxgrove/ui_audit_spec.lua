local client = require("muxgrove.client")
local picker = require("muxgrove.picker")
local ui = require("muxgrove.ui")
local mg = require("muxgrove")
local files = require("muxgrove.files")

local function ws_list()
    return {
        workspaces = {
            { workspace_id = "id-1", project_name = "proj-a", branch = "main", path = "/tmp/proj-a", state = "offline" },
            { workspace_id = "id-2", project_name = "proj-b", branch = "main", path = "/tmp/other/proj-b", state = "running", pinned = true },
        },
    }
end

describe("UIX-05/07: default callbacks and interactive workspace fallback", function()
    local old_req, old_list, old_notify
    local notes

    before_each(function()
        old_req = client.request
        old_list = client.list
        old_notify = vim.notify
        notes = {}
        vim.notify = function(msg, level, opts)
            table.insert(notes, { msg = msg, level = level, opts = opts })
        end
    end)

    after_each(function()
        client.request = old_req
        client.list = old_list
        vim.notify = old_notify
    end)

    local function has_note(pat)
        for _, n in ipairs(notes) do
            if n.msg:find(pat, 1, true) then return true end
        end
        return false
    end

    it("M.stop/M.remove/diff notify preflight errors by default instead of silence", function()
        client.request = function(args, cb)
            cb({ code = "conflict", message = "dirty worktree preflight" }, nil, {})
        end
        mg.stop({ workspace_id = "id-bad" })
        mg.remove({ workspace_id = "id-bad" })
        mg.diff_worktree({ workspace_id = "id-bad" })
        assert.is_true(vim.wait(500, function() return #notes >= 3 end))
        assert.is_true(has_note("stop failed: dirty worktree preflight"))
        assert.is_true(has_note("remove failed: dirty worktree preflight"))
        assert.is_true(has_note("diff failed: dirty worktree preflight"))
    end)

    it("stop/remove default callbacks notify cancel and success", function()
        local mode = "cancel"
        client.request = function(args, cb)
            if #args == 2 then
                cb({ code = "confirmation_required", message = "confirm" }, {
                    path = "/tmp/wt", branch = "main", confirm_token = "tok",
                    git_status = { tracked_count = 0, untracked_count = 0 },
                }, {})
                return
            end
            if mode == "cancel" then
                cb(nil, { cancelled = true }, {})
            else
                cb(nil, { stopped = true, removed = true, path = "/tmp/wt", branch = "main" }, {})
            end
        end
        mg.stop({ workspace_id = "id-1", confirm = function(pf, done) done(false) end })
        assert.is_true(has_note("stop cancelled"))
        notes = {}
        mode = "ok"
        mg.stop({ workspace_id = "id-1", confirm = function(pf, done) done(true) end })
        assert.is_true(has_note("Stopped workspace id-1"))

        notes = {}
        client.request = function(args, cb)
            if not vim.tbl_contains(args, "--confirm") then
                cb({ code = "confirmation_required" }, { path = "/tmp/wt", branch = "b", confirm_token = "t", git_status = {} })
            else
                cb(nil, { removed = true, path = "/tmp/wt", branch = "b" })
            end
        end
        mg.remove({ workspace_id = "id-1", confirm = function(pf, done) done(true) end })
        assert.is_true(has_note("Removed worktree /tmp/wt (branch b kept)"))
    end)

    it("remove blocked preflight shows reasons, cancel stays silent-safe, confirm notifies conflict", function()
        local prompts, confirm_called = {}, 0
        client.request = function(args, cb)
            if not vim.tbl_contains(args, "--confirm") then
                cb({ code = "confirmation_required" }, {
                    blocked = true, path = "/tmp/main", branch = "main", reasons = { "main worktree" },
                    confirm_token = "t", git_status = {},
                })
            else
                confirm_called = confirm_called + 1
                cb({ code = "conflict", message = "remove blocked by preflight: main worktree" }, nil)
            end
        end
        local fake_ui = function(items, opts, cb)
            table.insert(prompts, opts.prompt)
            cb("Cancel")
        end
        mg.remove({ workspace_id = "id-1", ui_select = fake_ui })
        assert.are.equal(1, #prompts)
        assert.truthy(prompts[1]:find("main worktree", 1, true))
        assert.are.equal(0, confirm_called)
        assert.is_true(has_note("remove cancelled"))

        notes = {}
        mg.remove({
            workspace_id = "id-1",
            ui_select = function(items, _, cb) cb("Confirm remove") end,
        })
        assert.are.equal(0, confirm_called)
        assert.is_true(has_note("remove failed: remove blocked by preflight"))
        assert.is_true(has_note("main worktree"))
    end)

    it("remove on window-closable preflight closes windows on confirm and skips on cancel", function()
        local calls = {}
        client.request = function(args, cb)
            table.insert(calls, args)
            if not vim.tbl_contains(args, "--confirm") then
                cb({ code = "confirmation_required" }, {
                    blocked = true, can_close_windows = true, closable_window_count = 1,
                    path = "/tmp/wt-win", branch = "feat/w", reasons = { "1 environment(s) still running" },
                    confirm_token = "tok-win", git_status = {},
                })
            else
                cb(nil, { removed = true, path = "/tmp/wt-win", branch = "feat/w", closed_window_count = 1 })
            end
        end

        local prompt_text
        mg.remove({
            workspace_id = "ws-win",
            ui_select = function(items, opts, cb) prompt_text = opts.prompt; cb("Cancel") end,
        })
        assert.is_nil(calls[2])
        assert.truthy(prompt_text:find("will close 1 running tmux window(s)", 1, true))
        assert.truthy(has_note("remove cancelled"))

        notes = {}
        local got
        mg.remove({
            workspace_id = "ws-win",
            ui_select = function(items, opts, cb) cb("Confirm remove") end,
        })
        local confirm_call = calls[#calls]
        assert.is_not_nil(confirm_call)
        assert.truthy(vim.tbl_contains(confirm_call, "--confirm"))
        assert.truthy(vim.tbl_contains(confirm_call, "tok-win"))
        assert.truthy(vim.tbl_contains(confirm_call, "--close-windows"))
        assert.truthy(has_note("Removed worktree /tmp/wt-win"))

        -- Explicit close_windows option on unblocked preflight also passes flag.
        client.request = function(args, cb)
            table.insert(calls, args)
            if not vim.tbl_contains(args, "--confirm") then
                cb({ code = "confirmation_required" }, {
                    blocked = false, path = "/tmp/wt2", branch = "b2", confirm_token = "t2", git_status = {},
                })
            else
                cb(nil, { removed = true, path = "/tmp/wt2", branch = "b2" })
            end
        end
        mg.remove({ workspace_id = "ws-2", close_windows = true, confirm = function(pf, done) done(true) end })
        assert.truthy(vim.tbl_contains(calls[#calls], "--close-windows"))
    end)

    it("M.stop without workspace_id picks workspace interactively and supports interactive=false", function()
        client.list = function(opts, cb) cb(nil, ws_list()) end
        local prompted, stopped_id
        local fake_ui = function(items, sopts, cb)
            prompted = sopts.prompt
            cb(items[2], 2)
        end
        local orig_stop_inner = client.request
        client.request = function(args, cb)
            if args[1] == "stop" and #args == 2 then
                stopped_id = args[2]
                cb({ code = "conflict", message = "cannot stop" })
            end
        end
        mg.stop({ ui_select = fake_ui, adapter = "builtin" })
        assert.is_not_nil(prompted)
        assert.are.equal("id-2", stopped_id)
        client.request = orig_stop_inner

        notes = {}
        mg.stop({ interactive = false })
        assert.is_true(has_note("stop requires workspace_id"))
    end)

    it("diff without workspace_id picks workspace and default cb notifies missing target file", function()
        client.list = function(opts, cb) cb(nil, ws_list()) end
        local diff_target
        client.request = function(args, cb)
            if args[1] == "editor" and args[2] == "locate" then
                for i, a in ipairs(args) do
                    if a == "--workspace" then diff_target = args[i + 1] end
                end
                cb(nil, { file_exists = false, symlink_safe = true, reason = "file absent in worktree" })
            end
        end
        mg.diff_worktree({ ui_select = function(items, _, cb) cb(items[1], 1) end, adapter = "builtin" })
        assert.is_true(vim.wait(500, function() return diff_target ~= nil and #notes > 0 end))
        assert.are.equal("id-1", diff_target)
        assert.is_true(has_note("diff not opened: file absent in worktree"))
    end)
end)

describe("UIX-10: client.list concurrency tags and create flags", function()
    local old_system
    before_each(function() old_system = vim.system end)
    after_each(function() vim.system = old_system end)

    it("concurrent list with different scopes do not drop each other callbacks", function()
        local pending = {}
        vim.system = function(_, _, on_exit)
            table.insert(pending, on_exit)
            return { kill = function() end }
        end
        local got = {}
        client.list({ scope = "project" }, function(err, res)
            if not err then table.insert(got, "project:" .. tostring(res.marker)) end
        end)
        client.list({ scope = "global" }, function(err, res)
            if not err then table.insert(got, "global:" .. tostring(res.marker)) end
        end)
        assert.are.equal(2, #pending)
        pending[1]({ code = 0, stdout = '{"version":1,"ok":true,"result":{"marker":1}}', stderr = "" })
        pending[2]({ code = 0, stdout = '{"version":1,"ok":true,"result":{"marker":2}}', stderr = "" })
        vim.wait(500, function() return #got == 2 end, 10)
        assert.are.equal(2, #got)
    end)

    it("client.create passes --no-open, template, task and client.trust_project handles nil id", function()
        local argv_seen
        local old_req = client.request
        client.request = function(args, cb, opts)
            argv_seen = args
            if cb then cb(nil, {}) end
        end
        client.create({ branch = "feat/x", start = "main", template = "claude", no_open = true, task = "hello" })
        assert.is_true(vim.tbl_contains(argv_seen, "--no-open"))
        assert.is_false(vim.tbl_contains(argv_seen, "--background"))
        assert.is_true(vim.tbl_contains(argv_seen, "--template"))
        assert.is_true(vim.tbl_contains(argv_seen, "hello"))
        assert.are.equal("feat/x", argv_seen[2])

        client.trust_project(nil)
        assert.are.same({ "template", "trust" }, argv_seen)
        client.request = old_req
    end)
end)

describe("UIX-02/03/06/09/10: picker adapters, item actions, close and prompt_create", function()
    local old_list, old_req, old_fzf, old_snacks
    local notes

    before_each(function()
        old_list = client.list
        old_req = client.request
        old_fzf = package.loaded["fzf-lua"]
        old_snacks = package.loaded["snacks.picker"]
        notes = {}
    end)

    after_each(function()
        client.list = old_list
        client.request = old_req
        package.loaded["fzf-lua"] = old_fzf
        package.loaded["snacks.picker"] = old_snacks
    end)

    local function fake_api(over)
        local a = {
            open = function(o, cb) cb(nil, { focus = { status = "switched" } }) end,
            stop = function(o, cb) cb(nil, { stopped = true }) end,
            remove = function(o, cb) cb(nil, { removed = true, path = "/tmp/p" }) end,
            diff_worktree = function(o, cb) if cb then cb(nil, { diff_opened = true }) end end,
            create = function(o, cb) cb(nil, { workspace_id = "new-ws", path = "/tmp/new" }) end,
            last = function(o, cb) if cb then cb(nil, {}) end end,
            pick_waiting = function() end,
            trust_project = function(pid, cb) cb(nil, {}) end,
        }
        for k, v in pairs(over or {}) do a[k] = v end
        return a
    end

    it("fzf-lua picker sets title/header/action keys/no_hide and keeps query on scope switch & refresh", function()
        local calls = {}
        local fzf_calls = {}
        client.list = function(opts, cb)
            table.insert(calls, opts.scope)
            cb(nil, ws_list())
        end
        package.loaded["fzf-lua"] = {
            fzf_exec = function(lines, opts)
                table.insert(fzf_calls, { lines = lines, opts = opts })
                return "thread"
            end,
        }
        local s = picker._Session.new({
            adapter = "fzf-lua",
            api = fake_api(),
            notify = function(m, l) table.insert(notes, { msg = m, level = l }) end,
        })
        s:refresh({ query = "main" })
        assert.are.equal(1, #fzf_calls)
        local o1 = fzf_calls[1].opts
        assert.truthy(o1.winopts.title:find("MuxGrove %(project%)"))
        assert.truthy(o1.header:find("ctrl-b", 1, true))
        assert.truthy(o1.header:find("ctrl-d", 1, true))
        assert.are.equal("2..", o1.fzf_opts["--with-nth"])
        assert.is_nil(o1.fzf_opts["--nth"]) -- --nth=2.. with --delimiter breaks fzf field matching
        assert.is_true(o1.no_hide)
        assert.are.equal("main", o1.query)
        assert.are.equal(false, o1.keymap.builtin["<C-d>"])
        assert.is_not_nil(o1.winopts.on_create)

        -- Ctrl-x toggles scope in place reusing window and preserving query.
        o1.actions["ctrl-x"].fn({}, { last_query = "feat" })
        assert.are.equal("global", s.scope)
        assert.are.equal(2, #fzf_calls)
        assert.are.equal("feat", fzf_calls[2].opts.query)
        assert.truthy(fzf_calls[2].opts.prompt:find("global", 1, true))
        assert.truthy(fzf_calls[2].opts.winopts.title:find("global", 1, true))

        -- Ctrl-r refreshes in place preserving query.
        fzf_calls[2].opts.actions["ctrl-r"].fn({}, { last_query = "feat/x" })
        assert.are.equal(3, #fzf_calls)
        assert.are.equal("feat/x", fzf_calls[3].opts.query)
        s:close()
    end)

    it("fzf-lua ctrl-b opens in background without closing session and refreshes list in place", function()
        local list_count = 0
        client.list = function(_, cb) list_count = list_count + 1 cb(nil, ws_list()) end
        local fzf_calls = {}
        package.loaded["fzf-lua"] = {
            fzf_exec = function(lines, opts) table.insert(fzf_calls, { lines = lines, opts = opts }) return {} end,
        }
        local opened_bg = {}
        local api = fake_api({
            open = function(o, cb)
                table.insert(opened_bg, o.background)
                cb(nil, { focus = { status = "not_requested" } })
            end,
        })
        local s = picker._Session.new({ adapter = "fzf-lua", api = api, notify = function() end })
        s:refresh()
        assert.are.equal(1, #fzf_calls)
        local line = fzf_calls[1].lines[1]
        fzf_calls[1].opts.actions["ctrl-b"].fn({ line }, { last_query = "proj-a" })
        assert.are.same({ true }, opened_bg)
        assert.is_false(s.closed)
        assert.are.equal(2, list_count)
        assert.are.equal(2, #fzf_calls)
        assert.are.equal("proj-a", fzf_calls[2].opts.query)
        s:close()
    end)

    it("fzf-lua lines have unique keys, hidden index field and action prefix separate from worktrees", function()
        client.list = function(_, cb) cb(nil, ws_list()) end
        local got_lines
        package.loaded["fzf-lua"] = {
            fzf_exec = function(lines, _) got_lines = lines return {} end,
        }
        local s = picker._Session.new({ adapter = "fzf-lua", api = fake_api(), notify = function() end })
        s:refresh()
        assert.are.equal(8, #got_lines)
        assert.truthy(got_lines[1]:find("\t", 1, true))
        assert.truthy(got_lines[7]:find("[action]", 1, true))
        local plain7 = picker.format_item(s.items[7])
        assert.truthy(plain7:find("[action]", 1, true))
        assert.truthy(s.items[1].path and got_lines[1]:find(s.items[1].path, 1, true))
        s:close()
    end)

    it("snacks adapter disables file preview, formats chunks and Session:close closes handle", function()
        client.list = function(_, cb) cb(nil, ws_list()) end
        local captured_pick, close_calls = nil, 0
        package.loaded["snacks.picker"] = {
            pick = function(opts)
                captured_pick = opts
                return { close = function() close_calls = close_calls + 1 end }
            end,
        }
        local opened = {}
        local api = fake_api({
            open = function(o, cb) table.insert(opened, o.workspace_id) cb(nil, { focus = { status = "switched" } }) end,
        })
        local s = picker._Session.new({ adapter = "snacks", api = api, notify = function() end })
        s:refresh()
        assert.is_not_nil(captured_pick)
        assert.are.equal("select", captured_pick.layout.preset)
        assert.are.equal("function", type(captured_pick.preview))
        assert.is_nil(captured_pick.preview()) -- no-op preview never touches item.file

        local w_chunks = captured_pick.format(captured_pick.items[1])
        local a_chunks = captured_pick.format(captured_pick.items[#captured_pick.items])
        assert.is_true(#w_chunks >= 3 and type(w_chunks[1][1]) == "string")
        assert.is_true(#a_chunks >= 2 and type(a_chunks[1][1]) == "string")

        s:close()
        assert.are.equal(1, close_calls)
        assert.is_true(s.closed)
    end)

    it("Session:close invokes stored fzf close_fn exactly once", function()
        local s = picker._Session.new({ adapter = "builtin", ui_select = function() end, notify = function() end })
        local n = 0
        s.close_fn = function() n = n + 1 end
        s:close()
        s:close()
        assert.are.equal(1, n)
        assert.is_true(s.closed)
    end)

    it("item_actions includes diff, distinguishes project/path, notifies pin/stop/remove and passes ui_select", function()
        local captured_items, captured_prompt
        local fake_ui = function(items, sopts, cb)
            captured_items, captured_prompt = items, sopts.prompt
            local _ = cb
        end
        local stop_arg, remove_arg, diff_arg
        local api = fake_api({
            stop = function(o, cb)
                stop_arg = o
                cb(nil, { stopped = true })
            end,
            remove = function(o, cb)
                remove_arg = o
                cb(nil, { cancelled = true })
            end,
            diff_worktree = function(o, cb)
                diff_arg = o
                if cb then cb(nil, { diff_opened = true }) end
            end,
        })
        client.request = function(args, cb)
            if args[1] == "pin" then cb(nil, { pinned = true }) end
        end
        local s = picker._Session.new({ adapter = "builtin", ui_select = fake_ui, api = api, notify = function(m, l) table.insert(notes, { msg = m, level = l }) end })
        local item = ws_list().workspaces[1]

        -- pin flow
        s:item_actions(item, {})
        assert.truthy(captured_prompt:find("proj-a:main", 1, true))
        assert.truthy(captured_prompt:find("/tmp/proj-a", 1, true))
        local has_diff = false
        for _, a in ipairs(captured_items) do
            if a.action == "diff" then has_diff = true end
        end
        assert.is_true(has_diff)

        notes = {}
        s.ui_select = function(items, sopts, cb) cb({ action = "pin" }) end
        s:item_actions(item, { from_picker = false })
        local joined = ""
        for _, n in ipairs(notes) do joined = joined .. n.msg .. "\n" end
        assert.truthy(joined:find("Pinned", 1, true))

        notes = {}
        s.ui_select = function(items, sopts, cb) cb({ action = "stop" }) end
        s:item_actions(item, { from_picker = false })
        assert.is_not_nil(stop_arg.ui_select)
        assert.are.equal("function", type(stop_arg.ui_select))
        assert.are.equal("id-1", stop_arg.workspace_id)
        joined = ""
        for _, n in ipairs(notes) do joined = joined .. n.msg .. "\n" end
        assert.truthy(joined:find("Stopped", 1, true))

        notes = {}
        s.ui_select = function(items, sopts, cb) cb({ action = "remove" }) end
        s:item_actions(item, { from_picker = false })
        assert.is_not_nil(remove_arg.ui_select)
        joined = ""
        for _, n in ipairs(notes) do joined = joined .. n.msg .. "\n" end
        assert.truthy(joined:find("remove cancelled", 1, true))

        -- diff closes session and calls diff_worktree
        s.ui_select = function(items, sopts, cb) cb({ action = "diff" }) end
        s:item_actions(item, { from_picker = true })
        assert.are.equal("id-1", diff_arg.workspace_id)
        assert.is_true(s.closed)
    end)

    it("item_actions from standalone M.actions never opens a new picker on finish/cancel", function()
        local old_client_list = client.list
        local list_calls = 0
        client.list = function(_, cb) list_calls = list_calls + 1 cb(nil, ws_list()) end
        local calls = {}
        local fake_ui = function(items, sopts, cb)
            table.insert(calls, { items = items, sopts = sopts })
            if #calls == 1 then
                -- M.actions workspace list: choose first workspace
                cb(items[1], 1)
            else
                -- item_actions menu: choose cancel
                cb(nil)
            end
        end
        mg.actions({ adapter = "builtin", ui_select = fake_ui, api = fake_api(), notify = function() end })
        assert.are.equal(1, list_calls) -- no refresh/reopen of a picker that wasn't open
        assert.are.equal(2, #calls)
        client.list = old_client_list
    end)

    it("prompt_create collects branch/start/template/task, creates with --no-open then opens foreground", function()
        local create_opts, open_opts, result, res_err
        local api = fake_api({
            create = function(o, cb) create_opts = o cb(nil, { workspace_id = "ws-new", path = "/tmp/wt-new" }) end,
            open = function(o, cb) open_opts = o cb(nil, { focus = { status = "switched" } }) end,
        })
        local ui_input = function(iopts, cb)
            if iopts.prompt:find("branch") then cb("feat/auth") end
            if iopts.prompt:find("Start point") then cb("main") end
            if iopts.prompt:find("task") then cb("build login") end
        end
        local ui_select = function(items, sopts, cb)
            assert.are.equal("muxgrove_template", sopts.kind)
            local labels = {}
            for _, c in ipairs(items) do table.insert(labels, c.value) end
            assert.is_true(vim.tbl_contains(labels, "minimal") or #items == 0)
            cb(items[1]) -- Default option -> template nil unless chosen below
        end
        -- Choose explicit claude template in second run
        picker.prompt_create({
            adapter = "builtin", api = api, ui_input = ui_input, ui_select = ui_select, notify = function() end,
        }, function(err, res) res_err, result = err, res end)

        assert.is_nil(res_err)
        assert.are.equal("feat/auth", create_opts.branch)
        assert.are.equal("main", create_opts.start)
        assert.is_true(create_opts.no_open)
        assert.are.equal("ws-new", open_opts.workspace_id)
        assert.are.equal("build login", open_opts.task)
        assert.are.equal(false, open_opts.background)
        assert.is_false(result.background)

        -- Now pick template value explicitly via table choice
        create_opts, open_opts = nil, nil
        picker.prompt_create({
            adapter = "builtin", api = api, ui_input = ui_input,
            ui_select = function(items, _, cb)
                for _, c in ipairs(items) do if c.value == "claude" then cb(c) return end end
                cb(items[1])
            end,
            notify = function() end,
        }, function() end)
        assert.are.equal("claude", create_opts.template)
        assert.are.equal("claude", open_opts.template)
    end)

    it("prompt_create cancel and empty branch make zero create calls", function()
        local created = 0
        local api = fake_api({ create = function() created = created + 1 end })
        local res
        picker.prompt_create({
            adapter = "builtin", api = api, notify = function() end,
            ui_input = function(iopts, cb)
                if iopts.prompt:find("branch") then cb("feat/cancel") else cb("main") end
            end,
            ui_select = function(_, _, cb) cb(nil) end,
        }, function(_, r) res = r end)
        assert.are.equal(0, created)
        assert.is_true(res.cancelled)

        notes = {}
        picker.prompt_create({
            adapter = "builtin", api = api,
            ui_input = function(_, cb) cb("   ") end,
            ui_select = function() end,
            notify = function(m, l) table.insert(notes, { msg = m, level = l }) end,
        }, function() end)
        assert.are.equal(0, created)
        assert.are.equal(1, #notes)
    end)

    it("M.prompt_create branch given skips branch input and reuses same flow", function()
        local inputs, created_branch = 0, nil
        local api = fake_api({
            create = function(o, cb) created_branch = o.branch cb(nil, { workspace_id = "w", path = "/p" }) end,
        })
        local ui_input = function(iopts, cb)
            inputs = inputs + 1
            if iopts.prompt:find("branch") then cb("SHOULD_NOT_BE_USED") return end
            cb("")
        end
        picker.prompt_create({
            branch = "given-branch", adapter = "builtin", api = api, ui_input = ui_input,
            ui_select = function(_, _, cb) cb(nil) end, notify = function() end,
        }, function() end)
        assert.are.equal(1, inputs) -- only start point prompt ran before template select cancel
        assert.is_nil(created_branch) -- cancelled before create
    end)
end)

describe("UIX-04: unified ui.select adapter & command nargs", function()
    local old_fzf
    before_each(function() old_fzf = package.loaded["fzf-lua"] end)
    after_each(function() package.loaded["fzf-lua"] = old_fzf end)

    it("ui.select fzf adapter passes no_hide and invokes callback(nil) on esc exactly once", function()
        local captured
        package.loaded["fzf-lua"] = {
            fzf_exec = function(lines, opts) captured = { lines = lines, opts = opts } return {} end,
        }
        local calls = {}
        ui.select({ "one", "two" }, { adapter = "fzf-lua", prompt = "Choose thing:" }, function(item, idx)
            table.insert(calls, { item = item, idx = idx })
        end)
        assert.is_true(captured.opts.no_hide)
        assert.truthy(captured.opts.winopts.title:find("Choose thing", 1, true))
        captured.opts.actions.esc()
        captured.opts.actions.default(captured.lines and { captured.lines[1] } or nil)
        assert.are.equal(1, #calls)
        assert.is_nil(calls[1].item)
    end)

    it("ui.select fzf adapter maps selected line back to item and index", function()
        local lines_seen, opts_seen
        package.loaded["fzf-lua"] = {
            fzf_exec = function(lines, opts) lines_seen, opts_seen = lines, opts return {} end,
        }
        local got_item, got_idx
        ui.select({ "alpha", "beta" }, { adapter = "fzf-lua", prompt = "Pick" }, function(it, idx)
            got_item, got_idx = it, idx
        end)
        opts_seen.actions.default({ lines_seen[2] })
        assert.are.equal("beta", got_item)
        assert.are.equal(2, got_idx)
    end)

    it("MuxGroveStop/Remove/Diff commands use nargs=? and delegate empty args to interactive API", function()
        local mg_mod = require("muxgrove")
        local old = { stop = mg_mod.stop, remove = mg_mod.remove, diff_worktree = mg_mod.diff_worktree, new = mg_mod.new }
        local seen = {}
        mg_mod.stop = function(o) seen.stop = o end
        mg_mod.remove = function(o) seen.remove = o end
        mg_mod.diff_worktree = function(o) seen.diff = o end
        mg_mod.new = function(o) seen.new = o end

        local script = vim.api.nvim_get_runtime_file("plugin/muxgrove.lua", false)[1]
        assert.is_not_nil(script)
        local prev_loaded = vim.g.loaded_muxgrove
        vim.g.loaded_muxgrove = nil
        dofile(script)
        vim.g.loaded_muxgrove = prev_loaded or 1

        local cmds = vim.api.nvim_get_commands({})
        for _, name in ipairs({ "MuxGroveStop", "MuxGroveRemove", "MuxGroveDiff", "MuxGroveNew" }) do
            assert.are.equal("?", tostring(cmds[name].nargs))
        end

        vim.cmd("MuxGroveStop")
        assert.are.same({}, seen.stop)
        vim.cmd("MuxGroveRemove")
        assert.are.same({}, seen.remove)
        vim.cmd("MuxGroveDiff")
        assert.are.same({}, seen.diff)
        vim.cmd("MuxGroveStop some-id")
        assert.are.same({ workspace_id = "some-id" }, seen.stop)
        vim.cmd("MuxGroveNew feat/z")
        assert.are.same({ branch = "feat/z" }, seen.new)

        mg_mod.stop = old.stop
        mg_mod.remove = old.remove
        mg_mod.diff_worktree = old.diff_worktree
        mg_mod.new = old.new
    end)
end)
