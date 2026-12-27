local M = {}

M.defaults = {
  enabled = true,
  prefix = "muxgrove",
}

function M.validate(opts)
  if opts == nil then
    return {}
  end
  if type(opts) ~= "table" then
    error(("muxgrove.setup: expected a table, got %s"):format(type(opts)), 3)
  end
  for key, value in pairs(opts) do
    local default = M.defaults[key]
    if default == nil then
      error(("muxgrove.setup: unknown option %q"):format(tostring(key)), 3)
    end
    if type(value) ~= type(default) then
      error(
        ("muxgrove.setup: option %q must be %s, got %s"):format(
          tostring(key),
          type(default),
          type(value)
        ),
        3
      )
    end
  end
  return opts
end

function M.resolve(opts)
  local validated = M.validate(opts)
  return vim.tbl_deep_extend("force", vim.deepcopy(M.defaults), validated)
end

return M
