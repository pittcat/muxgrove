if vim.g.loaded_muxgrove then
    return
end
vim.g.loaded_muxgrove = 1

local function cmd(name, fn, opts)
    vim.api.nvim_create_user_command(name, fn, opts or {})
end

if vim.env.TMUX and vim.env.TMUX_PANE then
    vim.api.nvim_create_autocmd("VimEnter", {
        group = vim.api.nvim_create_augroup("MuxgroveRegisterRPC", { clear = true }),
        once = true,
        callback = function()
            vim.defer_fn(function()
                pcall(function() require("muxgrove.files").register_rpc() end)
            end, 100)
        end,
    })
end

cmd("MuxGrove", function(args)
    local scope = (args and args.args == "global") and "global" or "project"
    require("muxgrove").pick({ scope = scope })
end, { nargs = "?", complete = function() return { "local", "global" } end })

cmd("MuxGroveGlobal", function()
    require("muxgrove").pick({ scope = "global" })
end)

cmd("MuxGroveList", function(args)
    local scope = (args and args.args == "global") and "global" or "project"
    require("muxgrove").pick({ scope = scope })
end, { nargs = "?", complete = function() return { "local", "global" } end })

cmd("MuxGroveLocalList", function()
    require("muxgrove").pick({ scope = "project" })
end, { nargs = 0 })

cmd("MuxGroveGlobalList", function()
    require("muxgrove").pick({ scope = "global" })
end, { nargs = 0 })

cmd("MuxGroveJump", function(args)
    local scope = (args and args.args == "global") and "global" or "local"
    require("muxgrove").jump({ scope = scope })
end, { nargs = "?", complete = function() return { "local", "global" } end })

cmd("MuxGroveLocalJump", function()
    require("muxgrove").jump({ scope = "local" })
end, { nargs = 0 })

cmd("MuxGroveGlobalJump", function()
    require("muxgrove").jump({ scope = "global" })
end, { nargs = 0 })

cmd("MuxGroveLast", function()
    require("muxgrove").last()
end)

cmd("MuxGroveNew", function(args)
    local branch = args.args ~= "" and args.args or nil
    require("muxgrove").new({ branch = branch })
end, { nargs = "?" })

cmd("MuxGroveActions", function()
    require("muxgrove").actions()
end)

cmd("MuxGroveWaiting", function()
    require("muxgrove").pick_waiting()
end)

cmd("MuxGroveStop", function(args)
    local opts = {}
    if args.args and args.args ~= "" then
        opts.workspace_id = args.args
    end
    require("muxgrove").stop(opts)
end, { nargs = "?" })

cmd("MuxGroveRemove", function(args)
    local opts = {}
    if args.args and args.args ~= "" then
        opts.workspace_id = args.args
    end
    require("muxgrove").remove(opts)
end, { nargs = "?" })

cmd("MuxGroveDiff", function(args)
    local opts = {}
    if args.args and args.args ~= "" then
        opts.workspace_id = args.args
    end
    require("muxgrove").diff_worktree(opts)
end, { nargs = "?" })
