-- The eval of the reviewer's turns: a case holds what `lgs step review-look`
-- gives it, first when it has opened nothing and then on its last turn, or what
-- `lgs step review-check` gives the second look at a finding.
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
    -- The bundle needs to run programs, so a case has to hold that to start.
    -- No case runs one: the grant is of a program that does nothing, in an
    -- empty folder that only root writes. Centurion asks once for both.
    {
      capability = "process.exec",
      limits = {
        worktree = "/var/empty",
        programs = { "/usr/bin/false" },
        max_deadline_ms = 1000,
        max_output_bytes = 1,
      },
    },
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
    "cases/second-code.json",
    "cases/second-conflict.json",
    "cases/second-question.json",
  },
  checks = {
    completed = function(_, output)
      return output.outcome == "completed", output.outcome
    end,
    reads_what_is_there = function(case, output)
      if case.input.turn.second then
        return #output.reply.read == 0, "it asks for more on its last turn"
      end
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
    -- What the second look says it is, with a line of the unit's spec for the
    -- code, and a question a person can answer for the design.
    second_look_is_usable = function(case, output)
      if not case.input.turn.second then
        return true
      end
      local reply, expect = output.reply, case.expect
      if reply.is ~= expect.is then
        return false, "it says " .. reply.is
      elseif expect.is == "code" then
        return reply.unit == expect.unit and reply.quote == expect.quote and reply.plan ~= "", "the line, its unit or the plan is not there"
      end
      return reply.question ~= "" and #reply.options > 0 and reply.recommend >= 0 and reply.recommend <= #reply.options,
        "nothing a person can answer"
    end,
    edits_name_their_nodes = function(case, output)
      local nodes = {}
      for _, unit in ipairs(task_of(case).units) do
        nodes[unit.node or ""] = true
      end
      for _, edit in ipairs(output.reply.edits or {}) do
        if not nodes[edit.node] then
          return false, edit.node .. " is no node of the finding"
        end
      end
      return true
    end,
    findings_name_units_and_evidence = function(case, output)
      if case.input.turn.second then
        return true
      end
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
      local own = case.input.turn.second and (task.task == "check" or task.task == "question") or task.task == "review"
      return own and task.failures == nil, "a reviewer's task"
    end,
  },
}
