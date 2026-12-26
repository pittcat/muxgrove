local client = require("muxgrove.client")
local mg = require("muxgrove")
local picker = require("muxgrove.picker")

local function argv_has_socket(argv, sock)
    for i, v in ipairs(argv) do
        if v == "--socket" and argv[i + 1] == sock then
            return true
        end
    end
    return false
end

describe("MCP audit regressions", function()
    local old_system
    before_each(function()
        old_system = vim.system
    end)
    after_each(function()
        vim.system = old_system
    end)

    it("non-zero exit with empty stderr produces non-empty error message (async and sync)", function()
        vim.system = function(_, _, on_exit)
            if on_exit then
                vim.schedule(function() on_exit({ code = 124, stdout = "", stderr = "" }) end)
            end
            return { kill = function() end, wait = function() return { code = 124, stdout = "", stderr = "" } end }
        end
        local err
        client.request({ "list" }, function(e) err = e end, {})
        vim.wait(1000, function() return err ~= nil end)
        assert.is_not_nil(err)
        assert.is_string(err.message)
        assert.is_true(#err.message > 0)

        local serr = client.request_sync({ "list" })
        assert.is_not_nil(serr)
        assert.is_string(serr.message)
        assert.is_true(#serr.message > 0)
    end)

    it("forwards per-call socket option in open/create/last/stop/remove/diff argv", function()
        local sock = "/tmp/mg-spec-sock-two.sock"
        local captured = {}
        vim.system = function(argv, _, on_exit)
            table.insert(captured, argv)
            local result = { workspace_id = "w1" }
            if argv and argv[1] and vim.tbl_contains(argv, "stop") then
                result = { stopped = true }
            end
            if vim.tbl_contains(argv, "remove") then result = { removed = true, path = "/p" } end
            if vim.tbl_contains(argv, "locate") then result = { file_exists = false } end
            if on_exit then
                vim.schedule(function()
                    on_exit({ code = 0, stdout = vim.json.encode({ version = 1, ok = true, result = result }), stderr = "" })
                end)
            end
            return { kill = function() end }
        end

        client.open({ workspace_id = "w1", socket = sock, background = true }, function() end)
        client.create({ branch = "b1", socket = sock, background = true }, function() end)
        client.last({ socket = sock }, function() end)
        mg.stop({ workspace_id = "w1", socket = sock, interactive = false }, function() end)
        mg.remove({ workspace_id = "w1", socket = sock, interactive = false }, function() end)
        mg.diff_worktree({ workspace_id = "w1", socket = sock, interactive = false }, function() end)
        vim.wait(1000, function() return #captured >= 6 end)
        vim.wait(100, function() return false end)

        assert.is_true(#captured >= 6)
        for _, argv in ipairs(captured) do
            assert.is_true(argv_has_socket(argv, sock), "missing socket in argv: " .. vim.inspect(argv))
        end
    end)

    it("M.stop does not prompt Confirm when preflight is already blocked", function()
        local old_req = client.request
        client.request = function(_, cb)
            cb({ code = "confirmation_required", message = "blocked" }, {
                confirm_token = "tok-blocked", blocked = true,
                reasons = { "workspace is not running on target socket" },
            }, {})
        end
        local select_calls = 0
        local cb_err, cb_res
        local ok, run_err = pcall(function()
            mg.stop({
                workspace_id = "w1",
                ui_select = function() select_calls = select_calls + 1 end,
            }, function(err, res) cb_err, cb_res = err, res end)
        end)
        client.request = old_req
        assert.is_true(ok, tostring(run_err))
        assert.are.equal(0, select_calls)
        assert.is_nil(cb_res and cb_res.cancelled or nil)
        assert.is_not_nil(cb_err)
    end)

    it("default Session notify uses non-blocking single-line echo on fzf in-place ops", function()
        local old_echo = vim.api.nvim_echo
        local notified, echo_opts = {}, {}
        vim.api.nvim_echo = function(chunks, hist, opts)
            local parts = {}
            for _, c in ipairs(chunks or {}) do parts[#parts + 1] = c[1] end
            table.insert(notified, table.concat(parts))
            table.insert(echo_opts, opts or {})
        end
        local api = {
            open = function(_, cb) cb(nil, { focus = { status = "not_requested" } }) end,
        }
        local s = picker._Session.new({ adapter = "fzf-lua", api = api })
        s.adapter = "fzf-lua"
        local done_called = false
        s:open_item({ workspace_id = "w1", path = "/very/long/path/that/keeps/going/on/and/on/for/many/segments/to/wrap/cmdline/worktrees/feature-branch-name" }, true, {
            on_done = function() done_called = true end,
        })
        vim.api.nvim_echo = old_echo

        assert.is_true(done_called)
        assert.is_true(#notified >= 1)
        local maxw = math.max(24, (vim.o.columns or 80) - 8)
        for i, msg in ipairs(notified) do
            assert.is_nil(msg:find("\n"), "notify message contains newline: " .. msg)
            assert.is_true(vim.fn.strdisplaywidth(msg) <= maxw, "notify message too wide: " .. msg)
            assert.is_false(echo_opts[i].verbose, "fzf notify echo must set verbose=false")
        end
    end)

    it("fzf ctrl-b and ctrl-p surface notice in refreshed header without cmdline echo", function()
        local old_list, old_req = client.list, client.request
        local old_fzf = package.loaded["fzf-lua"]
        client.list = function(_, cb)
            cb(nil, { workspaces = { { workspace_id = "w1", branch = "main", path = "/tmp/w1", project_name = "p" } } })
        end
        client.request = function(_, cb) cb(nil, {}) end
        local headers = {}
        local actions_ref
        package.loaded["fzf-lua"] = {
            fzf_exec = function(_, o)
                headers[#headers + 1] = o.header
                actions_ref = o.actions
                return {}
            end,
        }
        local old_echo = vim.api.nvim_echo
        local echo_calls = 0
        vim.api.nvim_echo = function() echo_calls = echo_calls + 1 end
        local api = { open = function(_, cb) cb(nil, { focus = { status = "not_requested" } }) end }
        local s = picker._Session.new({ adapter = "fzf-lua", api = api })
        s.adapter = "fzf-lua"
        s:refresh()
        -- grab exact raw line via one more refresh capturing lines
        local lines
        package.loaded["fzf-lua"].fzf_exec = function(l, o)
            headers[#headers + 1] = o.header
            actions_ref = o.actions
            lines = l
            return {}
        end
        s:refresh()
        local exact = lines[1]
        actions_ref["ctrl-b"].fn({ exact }, { last_query = "p" })
        actions_ref["ctrl-p"].fn({ exact }, { last_query = "p" })
        vim.api.nvim_echo = old_echo
        client.list, client.request = old_list, old_req
        package.loaded["fzf-lua"] = old_fzf
        s:close()

        assert.are.equal(0, echo_calls)
        assert.is_true(headers[#headers - 1]:find("Opened in background", 1, true) ~= nil)
        assert.is_true(headers[#headers]:find("Pinned", 1, true) ~= nil)
    end)
end)
