if vim.g.loaded_muxgrove then
    return
end
vim.g.loaded_muxgrove = 1

local function cmd(name, fn, opts)
    vim.api.nvim_create_user_command(name, fn, opts or {})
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

cmd("MuxGroveNew", function(args)
    local branch = args.args ~= "" and args.args or nil
    if branch then
        require("muxgrove").create({ branch = branch })
    else
        vim.ui.input({ prompt = "New branch name: " }, function(b)
            if b and b ~= "" then
                require("muxgrove").create({ branch = b })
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
