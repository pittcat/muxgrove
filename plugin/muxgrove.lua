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
    local scope = (args and args.args == "global") and "global" or nil
    require("muxgrove").pick({ scope = scope })
end, { nargs = "?", complete = function() return { "global" } end })

cmd("MuxGroveGlobal", function()
    require("muxgrove").pick({ scope = "global" })
end)

cmd("MuxGroveLast", function()
    require("muxgrove").last()
end)

local function create_and_open(branch)
    local mg = require("muxgrove")
    mg.create({ branch = branch }, function(err, res)
        if err then
            vim.notify("create failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR)
            return
        end
        mg.open({ workspace_id = res.workspace_id })
    end)
end

cmd("MuxGroveNew", function(args)
    local branch = args.args ~= "" and args.args or nil
    if branch then
        create_and_open(branch)
    else
        vim.ui.input({ prompt = "New branch name: " }, function(b)
            if b and b ~= "" then
                create_and_open(b)
            end
        end)
    end
end, { nargs = "?" })

cmd("MuxGroveActions", function()
    require("muxgrove").actions()
end)

cmd("MuxGroveWaiting", function()
    require("muxgrove").pick_waiting()
end)

cmd("MuxGroveStop", function(args)
    if args.args ~= "" then
        require("muxgrove").stop({ workspace_id = args.args })
    end
end, { nargs = 1 })

cmd("MuxGroveRemove", function(args)
    if args.args ~= "" then
        require("muxgrove").remove({ workspace_id = args.args })
    end
end, { nargs = 1 })

cmd("MuxGroveDiff", function(args)
    if args.args ~= "" then
        require("muxgrove").diff_worktree({ workspace_id = args.args })
    end
end, { nargs = 1 })
