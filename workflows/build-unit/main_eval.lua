-- The eval of the model turns of a build: a case holds what `lgs step
-- build-look` gives the builder of a unit (first asking for a file, then
-- writing, then after a failure), what it gives the builder of a patch, what it
-- gives the judge (of code that is wrong, and of code that holds) and what it
-- gives the judge when asked whether a patch changed what a unit gives.
--
-- The checks are of structure and facts: that a builder asks only for files
-- there are and writes inside the repository, that a judge gives a verdict for
-- every eval and names evidence for each, and that it is not told what a
-- builder is. None checks wording. Code and the workflow have the last word.
--
-- THE RECORDINGS ARE NOT A MODEL'S. testdata/main_eval/recordings.jsonl was
-- made against a stand-in that answers from replies written by hand. They show
-- the shape of the workflow and nothing about what a model would build or find.

local function set_of(list)
  local set = {}
  for _, each in ipairs(list) do
    set[each] = true
  end
  return set
end

-- No name of the path is "..", or git's own.
local function inside(path)
  if string.sub(path, 1, 1) == "/" then
    return false
  end
  local whole, from = "/" .. path .. "/", 1
  for at = 2, #whole do
    if string.sub(whole, at, at) == "/" then
      local name = string.sub(whole, from + 1, at - 1)
      if name == ".." or name == ".git" then
        return false
      end
      from = at
    end
  end
  return true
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
    "cases/build-reads.json",
    "cases/build-writes.json",
    "cases/build-repairs.json",
    "cases/judge-fails.json",
    "cases/judge-passes.json",
    "cases/patch-writes.json",
    "cases/gives-changed.json",
    "cases/gives-same.json",
  },
  checks = {
    completed = function(_, output)
      return output.outcome == "completed", output.outcome
    end,
    reads_what_is_there = function(case, output)
      if case.input.turn.role == "gives" then
        return true
      end
      local there = set_of(json.decode(case.input.turn.task).files)
      for _, path in ipairs(output.reply.read) do
        if not there[path] then
          return false, path .. " is no file of the repository"
        end
      end
      for _, path in ipairs(case.expect.read or {}) do
        if not set_of(output.reply.read)[path] then
          return false, path .. " is not asked for"
        end
      end
      return true
    end,
    writes_inside = function(case, output)
      local written = {}
      for _, file in ipairs(output.reply.write or {}) do
        if not inside(file.path) then
          return false, file.path .. " is outside the repository"
        end
        written[file.path] = true
      end
      for _, path in ipairs(case.expect.write or {}) do
        if not written[path] then
          return false, path .. " is not written"
        end
      end
      return true
    end,
    a_verdict_for_each_eval = function(case, output)
      if case.input.turn.role ~= "judge" then
        return true
      end
      local verdicts = {}
      for _, verdict in ipairs(output.reply.verdicts) do
        verdicts[verdict.id] = verdict
      end
      for _, eval in ipairs(json.decode(case.input.turn.task).evals) do
        local verdict = verdicts[eval.id]
        if verdict == nil then
          return false, "no verdict on " .. eval.id
        elseif #verdict.evidence == 0 then
          return false, "no evidence for " .. eval.id
        elseif verdict.status ~= case.expect.status then
          return false, eval.id .. " is " .. verdict.status
        end
      end
      return true
    end,
    says_whether_it_gives_the_same = function(case, output)
      if case.input.turn.role ~= "gives" then
        return true
      end
      return output.reply.changed == case.expect.changed, output.reply.changed
    end,
    told_only_its_own = function(case)
      local task = json.decode(case.input.turn.task)
      if case.input.turn.role == "judge" then
        return task.task == "judge" and task.failures == nil, "a judge's task"
      end
      if case.input.turn.role == "gives" then
        return task.task == "gives" and task.failures == nil and task.findings == nil, "that question's task"
      elseif case.input.turn.role == "patch" then
        return task.task == "patch" and task.evals == nil, "the task of a patch"
      end
      return task.task == "build" and task.evals == nil and task.findings == nil, "a builder's task"
    end,
  },
}
