-- Minimal init for MuxGrove Neovim specs; never loads legacy worktree-tmux plugin.
local info = debug.getinfo(1, "S")
local this_dir = vim.fn.fnamemodify(info.source:sub(2), ":p:h")
local repo_root = vim.fn.fnamemodify(this_dir, ":h")

vim.opt.runtimepath:prepend(repo_root)

local plenary_candidates = {
    vim.env.PLENARY_PATH,
    vim.fn.expand("~/.local/share/nvim/lazy/plenary.nvim"),
    vim.fn.expand("~/.vim/plugged/plenary.nvim"),
}
for _, p in ipairs(plenary_candidates) do
    if p and p ~= "" and vim.fn.isdirectory(p) == 1 then
        vim.opt.runtimepath:append(p)
        break
    end
end
