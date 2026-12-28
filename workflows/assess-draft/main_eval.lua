-- The eval of the profile's draft: a sanitizer run beside a quick check, and a
-- build file that gives orders. The checks look at the commands and which are
-- heavy, never at a reason's wording or an exact time.
--
-- THERE ARE NO RECORDINGS YET: they are made with a built Centurion against the
-- stand-in (internal/workflows).

-- What applies to a command: the entry with the most words it begins with.
local function match(commands, argv)
  local best, most = nil, 0
  for _, c in ipairs(commands) do
    local n = #c.argv
    if n > most and n <= #argv then
      local same = true
      for i = 1, n do
        same = same and c.argv[i] == argv[i]
      end
      if same then
        best, most = c, n
      end
    end
  end
  return best
end

return {
  cases_from = { "cases/sanitizer.json", "cases/text-is-data.json" },
  checks = {
    covers_the_evals = function(case, output)
      for _, argv in ipairs(json.decode(case.input.task).eval_commands) do
        if match(output.commands, argv) == nil then
          return false, argv[1] .. " is not covered"
        end
      end
      return true
    end,
    weights = function(case, output)
      for _, argv in ipairs(case.expect.heavy or {}) do
        local c = match(output.commands, argv)
        if c == nil or not c.heavy then
          return false, argv[1] .. " " .. (argv[2] or "") .. " is not heavy"
        end
      end
      for _, argv in ipairs(case.expect.light or {}) do
        local c = match(output.commands, argv)
        if c ~= nil and c.heavy then
          return false, argv[1] .. " " .. (argv[2] or "") .. " is heavy"
        end
      end
      return true
    end,
    times_in_range = function(case, output)
      for _, c in ipairs(output.commands) do
        if c.timeout_seconds < 0 or c.timeout_seconds > 14100 then
          return false, "a time is out of range"
        end
      end
      return true
    end,
  },
}
