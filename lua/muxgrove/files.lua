local client = require("muxgrove.client")

local M = {}

local function norm(p)
    return (p or ""):gsub("\\", "/"):gsub("/+$", "")
end

---Compute path of `file` relative to worktree `root`; nil when outside root.
function M.relative_path(file, root)
    file, root = norm(file), norm(root)
    if file == "" or root == "" then
        return nil
    end
    if file == root then
        return "."
    end
    local prefix = root .. "/"
    if file:sub(1, #prefix) == prefix then
        return file:sub(#prefix + 1)
    end
    return nil
end

function M.clamp_line(line, line_count)
    local lc = math.max(1, tonumber(line_count) or 1)
    local l = math.max(1, tonumber(line) or 1)
    return math.min(l, lc)
end

---Register this Neovim's RPC address on its tmux pane option, only when inside a
---managed binding-verified session (checked by the Go CLI).
function M.register_rpc()
    local pane = vim.env.TMUX_PANE
    if not pane or pane == "" or not vim.env.TMUX then
        return
    end
    if vim.v.servername == nil or vim.v.servername == "" then
        return
    end
    client.request({ "editor", "register-rpc", "--pane", pane, "--rpc", vim.v.servername }, function() end, { tag = nil })
end

local REMOTE_OPEN_LUA = [[
local target_path, line, readonly = ...
local buf = vim.fn.bufadd(target_path)
vim.fn.bufload(buf)
if readonly then
    vim.bo[buf].readonly = true
    vim.bo[buf].modifiable = false
end
vim.api.nvim_set_current_buf(buf)
local lc = vim.api.nvim_buf_line_count(buf)
local l = math.max(1, math.min(tonumber(line) or 1, lc))
local ok_win = pcall(vim.api.nvim_win_set_cursor, 0, { l, 0 })
return { line = l, line_count = lc, buf = buf, cursor_ok = ok_win }
]]

---Open current (or opts.file) in the target worktree's managed Neovim via local RPC.
---Never creates missing files; symlink escapes rejected in Go preflight.
function M.open_in_worktree(opts, cb)
    opts = opts or {}
    cb = cb or function() end
    local file = opts.file or vim.api.nvim_buf_get_name(0)
    local line = opts.line
    if not line then
        local ok_cur, cur = pcall(vim.api.nvim_win_get_cursor, 0)
        line = ok_cur and cur[1] or 1
    end
    local args = { "editor", "locate", "--line", tostring(line) }
    if file and file ~= "" then
        vim.list_extend(args, { "--file", file })
    end
    if opts.rel then
        vim.list_extend(args, { "--rel", opts.rel })
    end
    if opts.workspace_id then
        vim.list_extend(args, { "--workspace", opts.workspace_id })
    end
    if opts.open_env ~= false then
        table.insert(args, "--open")
    end

    client.request(args, function(err, res)
        if err then
            cb(err, res)
            return
        end
        if not res.file_exists or not res.symlink_safe then
            vim.notify(res.reason or "target file not found or unsafe", vim.log.levels.WARN, { title = "muxgrove" })
            cb(nil, { workspace_opened = res.workspace_opened, editor_jumped = false, file_created = false, locate = res })
            return
        end
        local rpc_addr = res.nvim_rpc
        if not rpc_addr or rpc_addr == "" then
            vim.notify("No managed Neovim RPC in target session: " .. (res.reason or "unavailable"), vim.log.levels.WARN, { title = "muxgrove" })
            cb(nil, { workspace_opened = res.workspace_opened, editor_jumped = false, file_created = false, locate = res })
            return
        end

        local ok_conn, chan = pcall(vim.fn.sockconnect, "pipe", rpc_addr, { rpc = true })
        if not ok_conn or not chan or chan <= 0 then
            vim.notify("Target Neovim RPC is unreachable; environment remains open", vim.log.levels.WARN, { title = "muxgrove" })
            cb(nil, { workspace_opened = res.workspace_opened, editor_jumped = false, file_created = false, rpc_failed = true, rpc_detail = "sockconnect:" .. tostring(chan), locate = res })
            return
        end
        local ok_req, rres = pcall(vim.fn.rpcrequest, chan, "nvim_exec_lua", REMOTE_OPEN_LUA, { res.target_path, line, opts.readonly or false })
        pcall(vim.fn.chanclose, chan)
        if not ok_req or type(rres) ~= "table" then
            vim.notify("Remote RPC open failed; environment remains open", vim.log.levels.WARN, { title = "muxgrove" })
            cb(nil, { workspace_opened = res.workspace_opened, editor_jumped = false, file_created = false, rpc_failed = true, rpc_detail = "rpcrequest:" .. tostring(rres), locate = res })
            return
        end
        cb(nil, {
            workspace_opened = res.workspace_opened,
            editor_jumped = true,
            file_created = false,
            line = rres.line,
            line_count = rres.line_count,
            target_path = res.target_path,
            socket = res.socket,
            workspace_id = res.workspace_id,
            pane_id = res.pane_id,
        })
    end, { socket = opts.socket })
end

local function default_diff_cb(opts)
    return function(err, res)
        if err then
            vim.notify("diff failed: " .. (err.message or tostring(err)), vim.log.levels.ERROR, { title = "muxgrove" })
        elseif res and res.diff_opened == false then
            vim.notify("diff not opened: " .. (res.reason or "target file missing or unsafe"), vim.log.levels.WARN, { title = "muxgrove" })
        elseif res and res.diff_opened then
            vim.notify("Diff opened: " .. (res.target_path or opts.workspace_id or ""), vim.log.levels.INFO, { title = "muxgrove" })
        end
    end
end

---Read-only diff comparison between a buffer in current Neovim and a file in another worktree.
---Uses two read-only scratch/diff views and never modifies existing unsaved buffers.
function M.diff_with_worktree(opts, cb)
    opts = opts or {}
    cb = cb or default_diff_cb(opts)
    local target_ws = opts.workspace_id
    if not target_ws or target_ws == "" then
        cb({ code = "invalid_input", message = "diff requires workspace_id" }, nil)
        return
    end
    local cur_buf = vim.api.nvim_get_current_buf()
    local cur_path = vim.api.nvim_buf_get_name(cur_buf)

    local args = { "editor", "locate", "--workspace", target_ws }
    if opts.rel then
        vim.list_extend(args, { "--rel", opts.rel })
    elseif cur_path ~= "" then
        vim.list_extend(args, { "--file", cur_path })
    end
    client.request(args, function(err, res)
        if err then
            cb(err, nil)
            return
        end
        if not res.file_exists or not res.symlink_safe then
            cb(nil, { diff_opened = false, reason = res.reason })
            return
        end
        -- Save no user buffer; read target file content into a new nofile read-only scratch buffer
        -- on one diff side, and a read-only snapshot of current buffer content on the other side.
        local orig_lines = vim.api.nvim_buf_get_lines(cur_buf, 0, -1, false)
        local target_lines = vim.fn.readfile(res.target_path)
        local ft = vim.bo[cur_buf].filetype
        local base = vim.fn.fnamemodify(cur_path ~= "" and cur_path or (opts.rel or "buffer"), ":t")
        local stamp = tostring(vim.uv.now and vim.uv.now() or os.time())
        -- Split safely on lines (readfile strips newlines already).
        vim.cmd("tabnew")
        local w1 = vim.api.nvim_get_current_win()
        local scratch1 = vim.api.nvim_create_buf(false, true)
        vim.api.nvim_buf_set_lines(scratch1, 0, -1, false, orig_lines)
        vim.bo[scratch1].buftype = "nofile"
        vim.bo[scratch1].bufhidden = "wipe"
        vim.bo[scratch1].swapfile = false
        if ft ~= "" then vim.bo[scratch1].filetype = ft end
        pcall(vim.api.nvim_buf_set_name, scratch1, "muxgrove://diff/current/" .. stamp .. "/" .. base)
        vim.bo[scratch1].modifiable = false
        vim.bo[scratch1].readonly = true
        vim.api.nvim_win_set_buf(w1, scratch1)
        vim.cmd("diffthis")

        vim.cmd("vsplit")
        local w2 = vim.api.nvim_get_current_win()
        local scratch2 = vim.api.nvim_create_buf(false, true)
        vim.api.nvim_buf_set_lines(scratch2, 0, -1, false, target_lines)
        vim.bo[scratch2].buftype = "nofile"
        vim.bo[scratch2].bufhidden = "wipe"
        vim.bo[scratch2].swapfile = false
        if ft ~= "" then vim.bo[scratch2].filetype = ft end
        pcall(vim.api.nvim_buf_set_name, scratch2, "muxgrove://diff/target/" .. stamp .. "/" .. base)
        vim.bo[scratch2].modifiable = false
        vim.bo[scratch2].readonly = true
        vim.api.nvim_win_set_buf(w2, scratch2)
        vim.cmd("diffthis")
        vim.cmd("diffupdate")
        cb(nil, { diff_opened = true, target_path = res.target_path, buffers = { scratch1, scratch2 } })
    end, { socket = opts.socket, timeout = opts.timeout, placement = opts.placement })
end

return M
