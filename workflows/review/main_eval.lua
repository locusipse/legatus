-- The eval of the reviewer's turns: a case holds what `lgs step review-look`
-- gives it, first when it has opened nothing and then on its last turn.
--
-- The checks are of structure and facts: that the reviewer asks only for files
-- there are, that a finding names units of the task and shows evidence, that a
-- quote is a line of the spec it is said to be of, and that it is told only its
-- own task. None checks wording. Code has the last word on a finding.
--
-- THE RECORDINGS ARE NOT A MODEL'S. testdata/main_eval/recordings.jsonl was
-- made against a stand-in that answers from replies written by hand. They show
-- the shape of the workflow and nothing about what a model would find.

local function task_of(case)
  return json.decode(case.input.turn.task)
end

return {
  grants = {
    {
      capability = "turn.call",
      limits = {
        vendors = { "claude" },
        models = { claude = { "sonnet" } },
        efforts = { claude = { "medium" } },
        max_budget_usd = 1,
        max_deadline_ms = 600000,
      },
    },
  },
  cases_from = {
    "cases/review-reads.json",
    "cases/review-finds.json",
  },
  checks = {
    completed = function(_, output)
      return output.outcome == "completed", output.outcome
    end,
    reads_what_is_there = function(case, output)
      local there = {}
      for _, repository in ipairs(task_of(case).repositories) do
        for _, path in ipairs(repository.files) do
          there[repository.name .. "/" .. path] = true
        end
      end
      local asked = {}
      for _, each in ipairs(output.reply.read) do
        local name = each.repository .. "/" .. each.path
        if each.repository ~= "" and not there[name] then
          return false, name .. " is no file of the repository"
        end
        asked[name] = true
      end
      for _, name in ipairs(case.expect.read or {}) do
        if not asked[name] then
          return false, name .. " is not asked for"
        end
      end
      return true
    end,
    findings_name_units_and_evidence = function(case, output)
      local specs = {}
      for _, unit in ipairs(task_of(case).units) do
        specs[unit.unit] = unit.spec
      end
      for _, finding in ipairs(output.reply.findings) do
        if finding.quote ~= "" and finding.plan == "" then
          return false, finding.title .. " has no plan of a patch"
        end
        if #finding.evidence == 0 then
          return false, finding.title .. " shows nothing"
        end
        for _, unit in ipairs(finding.units) do
          if specs[unit] == nil then
            return false, unit .. " is no unit of the task"
          end
        end
      end
      if case.expect.units ~= nil then
        local finding = output.reply.findings[1]
        if finding == nil or finding.units[1] ~= case.expect.units[1] then
          return false, "the finding is not there"
        end
        local spec, quote, held = specs[finding.units[1]], case.expect.quote, false
        -- The sandbox's strings have no find.
        for at = 1, #spec - #quote + 1 do
          held = held or string.sub(spec, at, at + #quote - 1) == quote
        end
        if finding.quote ~= quote or not held then
          return false, "the quoted line is not the spec's"
        end
      end
      return true
    end,
    told_only_its_own = function(case)
      local task = task_of(case)
      return task.task == "review" and task.failures == nil, "a reviewer's task"
    end,
  },
}
