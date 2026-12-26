local client = require("muxgrove.client")
local picker = require("muxgrove.picker")
local health = require("muxgrove.health")

describe("muxgrove.client protocol and stale gate", function()
    local old_system

    before_each(function()
        old_system = vim.system
    end)

    after_each(function()
        vim.system = old_system
    end)

    it("drops stale out-of-order responses for same tag", function()
        local cbs = {}
        vim.system = function(argv, opts, on_exit)
            table.insert(cbs, on_exit)
            return { kill = function() end }
        end
        local got = {}
        client.request({ "list" }, function(err, res)
            assert.is_nil(err)
            table.insert(got, res.marker)
        end, { tag = "spec-stale" })
        client.request({ "list" }, function(err, res)
            assert.is_nil(err)
            table.insert(got, res.marker)
        end, { tag = "spec-stale" })

        assert.is_true(#cbs == 2)
        -- Newer request finishes first, older finishes second.
        cbs[2]({ code = 0, stdout = '{"version":1,"ok":true,"result":{"marker":"new"},"warnings":[]}', stderr = "" })
        cbs[1]({ code = 0, stdout = '{"version":1,"ok":true,"result":{"marker":"old"},"warnings":[]}', stderr = "" })
        vim.wait(500, function() return #got >= 1 end)
        vim.wait(50, function() return false end)
        assert.are.same({ "new" }, got)
    end)

    it("passes argv as array without shell and rejects non-v1 protocol", function()
        local captured_argv
        vim.system = function(argv, opts, on_exit)
            captured_argv = argv
            return { kill = function() end }
        end
        local got_err
        client.request({ "list", "--global" }, function(err)
            got_err = err
        end, { socket = "/tmp/fake-sock" })
        -- Execute captured callback synchronously.
        local cb = nil
        vim.system = function(argv, opts, on_exit)
            cb = on_exit
            captured_argv = argv
            return { kill = function() end }
        end
        client.request({ "list" }, function(err) got_err = err end, { socket = "/tmp/fake-sock" })
        assert.is_true(type(captured_argv) == "table")
        assert.are.equal("--socket", captured_argv[3])
        assert.are.equal("/tmp/fake-sock", captured_argv[4])
        cb({ code = 0, stdout = '{"version":99,"ok":true,"result":{}}', stderr = "" })
        vim.wait(500, function() return got_err ~= nil end)
        assert.is_not_nil(got_err)
        assert.are.equal("protocol_mismatch", got_err.code)
    end)

    it("health.diagnose gives repair hints for missing CLI and protocol mismatch", function()
        local d1 = health.diagnose({ binary = "/nonexistent/path/muxgrove-cli" })
        assert.is_false(d1.ok)
        assert.is_true(#d1.hints >= 1)
        assert.truthy(d1.hints[1]:find("go build", 1, true))

        local tmpbin = vim.fn.tempname()
        vim.fn.writefile({ "#!/bin/sh", 'echo "{\\"version\\":99,\\"ok\\":true,\\"result\\":{}}"' }, tmpbin)
        vim.uv.fs_chmod(tmpbin, 493) -- 0755
        local d2 = health.diagnose({ binary = tmpbin })
        os.remove(tmpbin)
        assert.is_false(d2.ok)
        local joined = table.concat(d2.issues, " ")
        assert.truthy(joined:lower():find("protocol", 1, true))
        assert.is_true(#d2.hints >= 1)
    end)
end)

describe("muxgrove.picker ID selection and builtin fallback", function()
    it("drops stale list responses and selects by workspace_id without parsing display", function()
        local client_mod = require("muxgrove.client")
        local old_list = client_mod.list
        local old_open = client_mod.open
        local pending = {}
        client_mod.list = function(opts, cb)
            table.insert(pending, cb)
        end

        local ui_calls = {}
        local fake_ui = function(items, opts, on_choice)
            table.insert(ui_calls, { items = items, on_choice = on_choice })
        end
        local opened = {}
        local fake_api = {
            open = function(o, cb)
                table.insert(opened, o.workspace_id)
                if cb then cb(nil, { focus = { status = "switched" } }) end
            end,
            last = function() end,
        }

        local s = picker._Session.new({ adapter = "auto", ui_select = fake_ui, api = fake_api, notify = function() end })
        s:refresh()
        s:refresh()
        assert.are.equal(2, #pending)
        assert.are.equal("builtin", s.adapter)

        local wsA = { workspace_id = "id-AAA", project_name = "api", branch = "fix/auth", path = "/A/api", state = "offline" }
        local wsB = { workspace_id = "id-BBB", project_name = "api", branch = "fix/auth", path = "/B/api", state = "offline" }
        -- Second (latest) refresh returns first.
        pending[2](nil, { workspaces = { wsA, wsB } })
        assert.are.equal(1, #ui_calls)
        -- First (stale) refresh returns later -> must be ignored.
        pending[1](nil, { workspaces = { { workspace_id = "stale-id", project_name = "x", branch = "y" } } })
        vim.wait(50, function() return false end)
        assert.are.equal(1, #ui_calls)

        local wAfmt = picker.format_item(ui_calls[1].items[1])
        local wBfmt = picker.format_item(ui_calls[1].items[2])
        assert.are_not.equal(wAfmt, wBfmt)
        assert.truthy(wAfmt:find("/A/api", 1, true) or wBfmt:find("/B/api", 1, true))

        -- Choose B -> open called with id-BBB only.
        ui_calls[1].on_choice(ui_calls[1].items[2], 2)
        assert.are.same({ "id-BBB" }, opened)
        client_mod.list = old_list
        client_mod.open = old_open
    end)
end)

describe("muxgrove.client placement option", function()
    after_each(function()
        client.setup({ placement = "" })
    end)

    it("passes --placement from global setup and per-call override", function()
        assert.is_false(vim.tbl_contains(client.build_argv({ "open", "w1" }), "--placement"))
        client.setup({ placement = "window" })
        local argv = client.build_argv({ "open", "w1" })
        assert.is_true(vim.tbl_contains(argv, "--placement"))
        assert.is_true(vim.tbl_contains(argv, "window"))

        local captured
        local old_system = vim.system
        vim.system = function(a, o, cb)
            captured = a
            cb({ code = 0, stdout = '{"version":1,"ok":true,"result":{}}', stderr = "" })
            return { kill = function() end }
        end
        client.open({ workspace_id = "w1", placement = "session" }, function() end)
        vim.system = old_system
        assert.is_true(vim.tbl_contains(captured, "--placement"))
        assert.is_true(vim.tbl_contains(captured, "session"))
    end)
end)
