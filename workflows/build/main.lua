-- Builds the units of a project's design that are not built: it plans them,
-- rehearses the run against stand-ins, asks a person once, builds each unit in
-- a child run of legatus/build-unit, gives forma the results, and when every
-- unit is built has a child run of legatus/review read what was built as a
-- whole. With nothing to build it checks the evals and reviews. Nothing is written in
-- a repository and no model is called before the person approves. Nothing is
-- merged, pushed or deleted.
--
-- Input: {"project": ID, "node": a node of the design or "", "max_cost_usd": n,
--         "env": {...}}
-- Every read, check and write is done by `lgs step`.
local wf = require("centurion.workflow")

local UNIT = "legatus/build-unit@2"
local REVIEW = "legatus/review@1"
local LEAST_COST, MOST_COST = 0.05, 50
local CHECK_MS = 3600000
local AT_ONCE = 4

local input = json.decode(workflow.input())
local max_cost = input.max_cost_usd
if type(max_cost) ~= "number" or max_cost < LEAST_COST or max_cost > MOST_COST then
  return wf.fail("bad_input", "max_cost_usd is a number from " .. LEAST_COST .. " to " .. MOST_COST)
end

-- Runs one step of lgs, and gives its answer and the text of it. A step gives
-- the same end when it is run again, so one whose daemon died is. When soft is
-- set, a step that fails is a refusal, so that what is known by then is said.
local function step(name, value, deadline_ms, soft)
  value.project = input.project
  local answered, lost = workflow.try_activity(name, "centurion.check@1", json.encode({
    name = name, argv = json.array({ "lgs", "step", "build-" .. name }), stdin = json.encode(value), env = input.env,
    deadline_ms = deadline_ms,
  }), { attempt_timeout_ms = deadline_ms + 60000, retry = { max_attempts = 5 } })
  local why = "the step " .. name .. " did not finish"
  if answered ~= nil then
    local ran = json.decode(answered)
    if ran.passed and not ran.stdout.truncated then
      return json.decode(ran.stdout.text), ran.stdout.text
    end
    why = ran.stderr.text ~= "" and ran.stderr.text or why
  elseif type(lost) == "table" then
    why = why .. " (" .. tostring(lost.code) .. ")"
  end
  if soft then
    return { refused = "step", why = why }
  end
  return wf.fail("cut_short", why)
end

local plan, planned = step("plan", { node = input.node, max_cost_usd = max_cost }, 900000)
if plan.refused then
  return wf.fail(plan.refused, plan.why)
end
if plan.nothing then
  return wf.finish({ state = "nothing", summary = plan.summary .. " No model was called.", cost_usd = 0 })
end

local tried = step("rehearse", { max_cost_usd = max_cost, plan = planned }, 900000)
if not tried.ok then
  return wf.fail("rehearsal_failed", "The rehearsal failed: " .. tried.why .. ". Nothing was written and no model was called.")
end

local approved, answer = wf.gate("begin", plan.summary .. "\n\n" .. tried.said .. "\n\n" .. plan.cost)
if not approved then
  local why = answer.reason ~= nil and answer.reason ~= "" and (": " .. answer.reason) or ""
  return wf.finish({
    state = "not_started", summary = "Nothing was changed: you did not approve" .. why .. ". No model was called.", cost_usd = 0,
  })
end

local cost, stopped, no_money = 0, nil, false
local built, failed, blocked, notes, failures = {}, {}, {}, {}, {}
local done, unpaid = {}, {}

-- Every eval of a unit that is not committed, as a result: what it did, or a
-- skip.
local function left(u, results, why)
  local said = {}
  for _, each in ipairs(results or {}) do
    said[each.id] = each
  end
  local own = {}
  for _, id in ipairs(u.evals) do
    own[id] = true
    local each = said[id]
    failures[#failures + 1] = each and { id = id, status = each.status, detail = each.detail }
      or { id = id, status = "skip", detail = why }
  end
  -- An accept line of another unit that this one completed, and did not pass.
  for _, each in ipairs(results or {}) do
    if not own[each.id] and each.status == "fail" then
      failures[#failures + 1] = { id = each.id, status = each.status, detail = each.detail }
    end
  end
end

local function block(u, on)
  blocked[#blocked + 1] = { unit = u.unit, on = on }
  left(u, nil, "not built: it requires " .. on .. ", which is not built")
end

local function fail(u, why, results)
  failed[#failed + 1] = { unit = u.unit, repository = u.repository, why = why }
  left(u, results, "not built: " .. why)
end

-- Money for one review is not for the units.
local hold = plan.review.hold_usd

for number, stage in ipairs(plan.stages or {}) do
  wf.phase("Stage " .. number)
  -- What of each batch can be built: a unit waits for those it requires, which
  -- are built by now or are before it in its batch.
  local batches, ready = {}, 0
  for _, batch in ipairs(stage) do
    local units, before = {}, {}
    for _, u in ipairs(batch) do
      local on = nil
      for _, required in ipairs(u.waits) do
        if not done[required] and not before[required] then
          on = on or required
        end
      end
      if stopped ~= nil or no_money then
        if no_money then
          unpaid[#unpaid + 1] = u.unit
        end
        left(u, nil, "the build stopped before it")
      elseif on ~= nil then
        block(u, on)
      else
        units[#units + 1], before[u.unit] = u, true
      end
    end
    if #units > 0 then
      batches[#batches + 1], ready = units, ready + #units
    end
  end

  -- A limit that cannot pay for all of them builds the first: each takes the
  -- least a turn needs. In its batch a unit is after those it requires.
  local fits = math.max(0, math.floor((math.floor((max_cost - hold - cost) * 100 + 1e-6)) / math.floor(LEAST_COST * 100 + 0.5)))
  while ready > fits do
    local units = batches[#batches]
    local u = table.remove(units)
    if #units == 0 then
      table.remove(batches)
    end
    ready, no_money = ready - 1, true
    unpaid[#unpaid + 1] = u.unit
    left(u, nil, "not built: the cost limit is reached")
  end
  if ready > 0 then
    local items, budgets, spendable = {}, {}, max_cost - hold - cost
    for at, units in ipairs(batches) do
      local list = {}
      for i, u in ipairs(units) do
        list[i] = { unit = u.unit, base = u.base, waits = json.array(u.waits) }
      end
      budgets[at] = math.floor(spendable * #units / ready * 100) / 100
      items[at] = { key = "b" .. at, input = json.encode({
        project = input.project, graph = plan.graph, branch = plan.branch, units = json.array(list),
        budget_usd = budgets[at], env = input.env,
      }) }
    end
    local group = "stage-" .. number
    workflow.children(group, {
      workflow = UNIT, items = items, concurrency = AT_ONCE, on_failure = "collect_all",
      grants = { "process.exec", "turn.call" },
    })
    for at, units in ipairs(batches) do
      local status, body = workflow.child_result(group, "b" .. at)
      local made = {}
      if status ~= "completed" then
        -- What it spent is not known: all it was allowed is counted.
        cost = cost + budgets[at]
      else
        local result = json.decode(body)
        cost = cost + result.cost_usd
        for _, line in ipairs(result.notes) do
          notes[#notes + 1] = line
        end
        for _, each in ipairs(result.units) do
          made[each.unit] = each
        end
      end
      for _, u in ipairs(units) do
        local each = made[u.unit]
        if each == nil then
          if status ~= "completed" then
            fail(u, "its run ended " .. status)
          else
            left(u, nil, "the build stopped before it")
          end
        elseif each.state == "built" then
          done[u.unit] = true
          built[#built + 1] = { unit = u.unit, repository = u.repository, commit = each.commit }
        elseif each.state == "blocked" then
          block(u, each.on)
        elseif each.state == "cost" then
          -- The money ran out on it: it did not fail.
          no_money = true
          unpaid[#unpaid + 1] = u.unit
          left(u, each.results, "not built: the cost limit is reached")
        else
          fail(u, each.why, each.results)
          if each.state == "stop" then
            stopped = each.why
          end
        end
      end
    end
  end
end

wf.phase("End")
local branch = plan.branch or ""
-- Also before a review alone: it reads what the evals give on the code as it is.
local recorded = step("record", {
  graph = plan.graph, branch = branch, results = json.array(failures), only = json.array(plan.only or {}),
}, CHECK_MS, true)
if recorded.refused then
  notes[#notes + 1] = "The results were not recorded: " .. recorded.why
  if #failed > 0 then
    notes[#notes + 1] = "A unit listed as failed may be committed: run lgs build again to see."
  end
end
-- What the branch holds is built, also when the run of its unit did not say so.
local commits, still, late = recorded.commits or {}, {}, {}
for _, f in ipairs(failed) do
  if commits[f.unit] then
    late[f.unit] = true
    built[#built + 1] = { unit = f.unit, repository = f.repository, commit = commits[f.unit] }
    notes[#notes + 1] = f.unit .. " was committed, though its build did not end well: " .. f.why
  else
    still[#still + 1] = f
  end
end
failed = still
for _, line in ipairs(recorded.broken or {}) do
  notes[#notes + 1] = line
end
local cleaned = step("clean", { graph = plan.graph, branch = branch }, 900000, true)
if cleaned.refused then
  notes[#notes + 1] = "The build's worktrees are still there, and lgs build removes them: " .. cleaned.why
end

-- The sandbox's strings have no pattern functions.
local function first_line(why)
  for at = 1, #why do
    if why:sub(at, at) == "\n" then
      return why:sub(1, at - 1) .. " ..."
    end
  end
  return why
end
if stopped ~= nil then
  return wf.fail("stopped", string.format("%s (%d units were committed to %s before; %.2f USD spent)",
    stopped, #built, plan.branch, cost))
elseif #built == 0 and #failed > 0 and not no_money then
  return wf.fail("nothing_built", string.format("no unit passed: %s: %s; %.2f USD spent", failed[1].unit, first_line(failed[1].why), cost))
end

-- The review of the branch, when every unit of the plan is built.
local review = { reviewed = false, ready = false, findings = json.array({}), not_shown = json.array({}), tips = {} }
local review_lines = {}
if #failed > 0 or #blocked > 0 or #unpaid > 0 then
  review.why = "a unit failed, was blocked or was not paid for"
elseif recorded.refused then
  -- A review is kept and not paid for again, so none is started on results
  -- that are not there: the next build records them and reviews.
  review.why = "the results of the evals were not recorded"
else
  local budget = math.floor(math.min(plan.review.most_usd, max_cost - cost) * 100 + 1e-6) / 100
  if budget < math.max(LEAST_COST, plan.review.typical_usd) then
    review.why = "the cost limit is reached"
  else
    wf.phase("Review")
    workflow.children("review", {
      workflow = REVIEW, items = { { key = "r", input = json.encode({
        project = input.project, graph = plan.graph, branch = branch, budget_usd = budget, env = input.env,
        recorded_tips = recorded.tips,
      }) } }, concurrency = 1, on_failure = "collect_all", grants = { "process.exec", "turn.call" },
    })
    local status, body = workflow.child_result("review", "r")
    if status ~= "completed" then
      cost = cost + budget
      review.why = "its run ended " .. status
    else
      local result = json.decode(body)
      cost = cost + result.cost_usd
      for _, line in ipairs(result.notes) do
        notes[#notes + 1] = line
      end
      review.reviewed, review.ready, review.why = result.reviewed, result.ready, result.why
      review.findings, review.not_shown = json.array(result.findings), json.array(result.not_shown)
      review.tips, review_lines = result.tips, result.lines
    end
  end
end

local lines = { "Build is done." }
if plan.review_only then
  lines[1] = review.reviewed and "Reviewed what was built. Nothing was built now." or "Built, not reviewed. Nothing was built now."
elseif no_money then
  lines[1] = "Build stopped at its cost limit: run lgs build again to build what is left."
elseif not review.reviewed and #failed == 0 and #blocked == 0 then
  lines[1] = "Built, not reviewed."
end
local function say(line)
  lines[#lines + 1] = line
end
local names, committed = {}, {}
for _, b in ipairs(built) do
  names[#names + 1] = b.unit .. " (" .. b.commit:sub(1, 12) .. ")"
  committed[b.repository] = true
end
if #names == 0 then
  if not plan.review_only then
    say("No unit was built.")
  end
else
  say("Built: " .. table.concat(names, ", "))
  for _, r in ipairs(plan.repositories) do
    if committed[r.name] then
      say("Look: branch " .. plan.branch .. " of " .. r.name .. ", in " .. r.path)
    end
  end
end
for _, f in ipairs(failed) do
  say("Failed: " .. f.unit .. ": " .. first_line(f.why))
end
for _, b in ipairs(blocked) do
  if late[b.on] then
    say("Not built: " .. b.unit .. ", which requires " .. b.on .. ": that was not known to be committed in time, so run lgs build again")
  else
    say("Not built: " .. b.unit .. ", which requires " .. b.on)
  end
end
if #unpaid > 0 then
  say("Not built, for the cost limit: " .. table.concat(unpaid, ", "))
end
for _, line in ipairs(notes) do
  say(line)
end
if review.reviewed then
  for _, line in ipairs(review_lines) do
    say(line)
  end
else
  say("Not reviewed: " .. first_line(review.why or "no reason was given") .. ". The branch is not ready to merge.")
  if not plan.review_only and #failed == 0 and #blocked == 0 and #unpaid == 0 then
    say("Run lgs build again to review it, without checking out its branch first.")
  end
end
if not recorded.refused then
  say(string.format("Evals: %d pass, %d fail, %d skipped.", recorded.pass, recorded.fail, recorded.skip))
end
say(string.format("Cost: %.2f USD of at most %.2f.", cost, max_cost))
say("Nothing is merged, pushed or deleted.")

return wf.finish({
  state = no_money and "stopped_at_cost" or "done", summary = table.concat(lines, "\n"), branch = branch,
  built = json.array(built), failed = json.array(failed), blocked = json.array(blocked), notes = json.array(notes),
  review = review,
  cost_usd = cost, max_cost_usd = max_cost,
})
