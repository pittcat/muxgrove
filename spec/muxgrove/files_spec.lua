local files = require("muxgrove.files")
local status = require("muxgrove.status")
local client = require("muxgrove.client")

describe("muxgrove.files helpers and status cache", function()
    it("clamps lines and computes safe relative paths", function()
        assert.are.equal(5, files.clamp_line(25, 5))
        assert.are.equal(1, files.clamp_line(-3, 10))
        assert.are.equal(1, files.clamp_line(3, 0))
        assert.are.equal("src/foo.lua", files.relative_path("/wt/root/src/foo.lua", "/wt/root"))
        assert.is_nil(files.relative_path("/wt/other/foo.lua", "/wt/root"))
    end)

    it("notifies once per waiting event and statusline never spawns subprocess", function()
        status._reset_for_test()
        local notes = {}
        local function fake_notify(msg)
            table.insert(notes, msg)
        end
        local items = {
            { workspace_id = "w1", socket = "/s1", role = "claude", provider = "claude", status = "waiting", event_at = 100 },
            { workspace_id = "w1", socket = "/s1", role = "codex", provider = "codex", status = "working", event_at = 101 },
        }
        for i = 1, 5 do
            status.apply_items(items, { notify = fake_notify })
        end
        assert.are.equal(1, #notes)
        assert.are.equal("MG wait:1 work:1", status.line())

        local old_sys = vim.system
        local spawn_count = 0
        vim.system = function(...)
            spawn_count = spawn_count + 1
            return old_sys(...)
        end
        for _ = 1, 200 do
            status.line()
            status.statusline()
        end
        vim.system = old_sys
        assert.are.equal(0, spawn_count)

        -- New waiting event_at triggers exactly one more notification.
        local next_items = vim.deepcopy(items)
        next_items[1].event_at = 200
        status.apply_items(next_items, { notify = fake_notify })
        status.apply_items(next_items, { notify = fake_notify })
        assert.are.equal(2, #notes)
        status._reset_for_test()
    end)

    it("does not open or create local buffer when target file missing", function()
        local old_req = client.request
        client.request = function(args, cb)
            cb(nil, {
                file_exists = false, symlink_safe = true, reason = "missing",
                workspace_opened = true,
            }, {})
        end
        local old_sock = vim.fn.sockconnect
        local sock_calls = 0
        vim.fn.sockconnect = function(...) sock_calls = sock_calls + 1 return 1 end

        local got
        files.open_in_worktree({ workspace_id = "w1", file = "/a/nope.txt", open_env = true }, function(err, res)
            got = res
        end)
        vim.wait(200, function() return got ~= nil end)
        assert.is_not_nil(got)
        assert.is_false(got.editor_jumped)
        assert.is_false(got.file_created)
        assert.is_true(got.workspace_opened)
        assert.are.equal(0, sock_calls)

        vim.fn.sockconnect = old_sock
        client.request = old_req
    end)
end)
