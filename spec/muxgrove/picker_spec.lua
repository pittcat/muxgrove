local client = require("muxgrove.client")
local picker = require("muxgrove.picker")

describe("muxgrove.picker fzf-lua adapter and register action", function()
    local old_list
    local old_project_add
    local old_fzf

    before_each(function()
        old_list = client.list
        old_project_add = client.project_add
        old_fzf = package.loaded["fzf-lua"]
    end)

    after_each(function()
        client.list = old_list
        client.project_add = old_project_add
        package.loaded["fzf-lua"] = old_fzf
    end)

    local function fixtures()
        local wsA = { workspace_id = "id-AAA", project_name = "api", branch = "main", path = "/A/api" }
        local wsB = { workspace_id = "id-BBB", project_name = "api", branch = "fix/x", path = "/B/api" }
        return { workspaces = { wsA, wsB } }
    end

    it("renders via fzf_exec and selects workspace by identity mapping", function()
        client.list = function(_, cb) cb(nil, fixtures()) end
        local captured_lines, captured_opts
        package.loaded["fzf-lua"] = {
            fzf_exec = function(lines, opts)
                captured_lines = lines
                captured_opts = opts
            end,
        }
        local builtin_called = false
        local opened = {}
        local fake_api = {
            open = function(o, cb)
                table.insert(opened, o.workspace_id)
                if cb then cb(nil, {}) end
            end,
        }
        local s = picker._Session.new({
            adapter = "fzf-lua",
            ui_select = function() builtin_called = true end,
            api = fake_api,
            notify = function() end,
        })
        assert.are.equal("fzf-lua", s.adapter)
        s:refresh()

        assert.is_false(builtin_called)
        assert.is_not_nil(captured_lines)
        assert.is_true(#captured_lines > 5)
        local target_line = captured_lines[2]
        assert.truthy(target_line:find("/B/api", 1, true))
        captured_opts.actions["default"]({ target_line })
        assert.are.same({ "id-BBB" }, opened)

        captured_opts.actions["default"]({ nil })
        captured_opts.actions["default"]("not-a-list")
        assert.are.same({ "id-BBB" }, opened)

        s:close()
        captured_opts.actions["default"]({ target_line })
        assert.are.same({ "id-BBB" }, opened)
    end)

    it("register action calls project_add for cwd and refreshes list", function()
        local list_calls = 0
        client.list = function(_, cb)
            list_calls = list_calls + 1
            cb(nil, fixtures())
        end
        local added_path
        client.project_add = function(path, cb)
            added_path = path
            cb(nil, {})
        end
        local s = picker._Session.new({ adapter = "builtin", ui_select = function() end, notify = function() end })
        s:refresh()
        assert.are.equal(1, list_calls)
        s:run_action("register")
        assert.are.equal(vim.fn.getcwd(), added_path)
        assert.are.equal(2, list_calls)
    end)
end)
