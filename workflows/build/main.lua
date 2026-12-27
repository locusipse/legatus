-- Builds the units of a project's design that are not built: it plans them,
-- rehearses the run against stand-ins, asks a person once, builds each unit in
-- a child run of legatus/build-unit, gives forma the results, and when every
-- unit is built has a child run of legatus/review read what was built as a
-- whole. What that finds the code to break is patched, again in child runs of
-- legatus/build-unit, and the branch is reviewed again, at most two times. With
-- nothing to build it checks the evals and reviews, or goes on from a recorded
-- review. Nothing is written in a repository and no model is called before the
-- person approves. Nothing is merged, pushed or deleted.
--
-- Input: {"project": ID, "node": a node of the design or "", "max_cost_usd": n,
--         "env": {...}, "recorded": the recorded review of the build's branches
--         as they are, when there is one and something is left to do,
--         "prior": what the latest completed review of this work kept, which
--         every review of the run goes on from, "settled": the patch commits
--         that earlier builds followed up, "gave": the patch commits known to
--         have changed what their unit gives}
-- The result's "settled" adds those of this run: a patch whose unit what
-- requires it was not checked for is in none, and the next run checks it.
-- Every read, check and write is done by `lgs step`.
local wf = require("centurion.workflow")

local UNIT = "legatus/build-unit@3"
local REVIEW = "legatus/review@2"
local LEAST_COST, MOST_COST = 0.05, 50
local CHECK_MS = 3600000
local AT_ONCE = 4
-- A run has at most CHILDREN child runs; FIX_ROUNDS rounds of fixing are each
-- followed by a review.
local CHILDREN, FIX_ROUNDS = 64, 2

-- An empty list must stay a list when it is written again, and one that was
-- read is no list until it is said to be.
local function listed_findings(findings)
  for _, each in ipairs(findings) do
    each.units, each.evidence = json.array(each.units or {}), json.array(each.evidence or {})
  end
  return json.array(findings)
end

local function listed_fix(waves)
  for _, wave in ipairs(waves) do
    for _, u in ipairs(wave) do
      u.waits = json.array(u.waits)
      for _, each in ipairs(u.findings) do
        each.evidence = json.array(each.evidence or {})
      end
      u.findings = json.array(u.findings)
    end
    json.array(wave)
  end
  return json.array(waves)
end

local input = json.decode(workflow.input())
local max_cost = input.max_cost_usd
if type(max_cost) ~= "number" or max_cost < LEAST_COST or max_cost > MOST_COST then
  return wf.fail("bad_input", "max_cost_usd is a number from " .. LEAST_COST .. " to " .. MOST_COST)
end

-- Runs one step of lgs, and gives its answer and the text of it. A step gives
-- the same end when it is run again, so one whose daemon died is. When soft is
-- set, a step that fails is a refusal, so that what is known by then is said.
-- A step that is run again after a round of fixing has a key of its own.
local ran_before = {}
local function step(name, value, deadline_ms, soft)
  value.project = input.project
  ran_before[name] = (ran_before[name] or 0) + 1
  local key = ran_before[name] > 1 and name .. "-" .. ran_before[name] or name
  local answered, lost = workflow.try_activity(key, "centurion.check@1", json.encode({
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

-- What an earlier review kept, as a step is given it.
local function kept_of(review)
  if not review then
    return nil
  end
  return { graph = review.graph, tips = review.tips, findings = listed_findings(review.findings or {}),
    evals_open = review.evals_open, keys = review.keys }
end
local prior = kept_of(input.prior)
local plan, planned = step("plan", { node = input.node, max_cost_usd = max_cost, recorded = kept_of(input.recorded),
  settled = json.array(input.settled or {}), gave = json.array(input.gave or {}), prior = prior }, 900000)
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
-- The child runs that were started.
local children = 0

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

-- Money for one review is not for the units, nor for patches.
local hold = plan.review.hold_usd

-- The units that money pays for, each taking the least a turn needs.
local function turns_in(money)
  return math.max(0, math.floor(money * 100 + 1e-6) // math.floor(LEAST_COST * 100 + 0.5))
end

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

  -- A limit that cannot pay for all of them builds the first: in its batch a
  -- unit is after those it requires.
  local fits = turns_in(max_cost - hold - cost)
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
    children = children + #items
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

local branch = plan.branch or ""
-- What the judges found of units that were checked after a patch.
local rejudged = {}
-- Records what was built as it is now, and removes the worktrees. Also before a
-- review alone: it reads what the evals give on the code as it is.
local function record()
  local recorded = step("record", {
    graph = plan.graph, branch = branch, results = json.array(failures), only = json.array(plan.only or {}),
    rejudged = json.array(rejudged),
  }, CHECK_MS, true)
  if recorded.refused then
    notes[#notes + 1] = "The results were not recorded: " .. recorded.why
    if #failed > 0 then
      notes[#notes + 1] = "A unit listed as failed may be committed: run lgs build again to see."
    end
  end
  local cleaned = step("clean", { graph = plan.graph, branch = branch }, 900000, true)
  if cleaned.refused then
    notes[#notes + 1] = "The build's worktrees are still there, and lgs build removes them: " .. cleaned.why
  end
  return recorded
end

wf.phase("End")
local recorded = record()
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

local reviews = 0
-- The units not known to work with a patched unit they require, by name.
local broken = {}
-- What the rounds learned, by unit: whether it was checked, whether it gives
-- something else, the commit of its patch, and why a finding of it that was
-- tried was not fixed.
local heard, changed_of, patch_of, tried = {}, {}, {}, {}
-- What each built unit requires, as the plan has it: not only of a round.
local waits_of = plan.waits or {}

local function finding_key(unit, title)
  return unit .. "\n" .. title
end

-- The units that require one, also through others, in order of name.
local function below(name)
  local found, out = {}, {}
  local function add(of)
    for unit, waits in pairs(waits_of) do
      for _, required in ipairs(waits) do
        if required == of and not found[unit] then
          found[unit], out[#out + 1] = true, unit
          add(unit)
        end
      end
    end
  end
  add(name)
  table.sort(out)
  return out
end

-- Whether what requires a unit was checked, as far as what it gives changed.
local function followed(name)
  if not changed_of[name] then
    return true
  end
  for unit, waits in pairs(waits_of) do
    for _, required in ipairs(waits) do
      if required == name and not (heard[unit] and followed(unit)) then
        return false
      end
    end
  end
  return true
end

local function settled(name)
  if not heard[name] or not followed(name) then
    return false
  end
  -- One that gives what it gave owes nothing, whatever else fails beside it.
  if not changed_of[name] then
    return true
  end
  for _, unit in ipairs(below(name)) do
    if broken[unit] then
      return false
    end
  end
  return true
end

-- The patch commits that are followed up, by earlier builds and by this one.
local function followed_up()
  local out = {}
  for _, commit in ipairs(input.settled or {}) do
    out[#out + 1] = commit
  end
  local mine = {}
  for name, commit in pairs(patch_of) do
    if settled(name) then
      mine[#mine + 1] = commit
    end
  end
  table.sort(mine)
  for _, commit in ipairs(mine) do
    out[#out + 1] = commit
  end
  return json.array(out), json.array(mine)
end

-- A unit gives something else: what requires it is not checked with that yet.
local function gives_another(name)
  changed_of[name] = true
  for _, unit in ipairs(below(name)) do
    heard[unit] = nil
  end
end

-- One review of the branch in a child run, or nil and why there was none. It
-- goes on from kept, the review before it: what of that is still owed is
-- decided there. With again, no model is called, and what kept found stands for
-- the commits it read.
local function review_branch(kept, again)
  local budget = math.floor(math.max(0, math.min(plan.review.most_usd, max_cost - cost)) * 100 + 1e-6) / 100
  if not again and budget < math.max(LEAST_COST, plan.review.typical_usd) then
    return nil, "the cost limit is reached"
  end
  reviews, children = reviews + 1, children + 1
  wf.phase("Review")
  local group = "review-" .. reviews
  local read = nil
  if again then
    read = { read = json.array(kept.read or {}), unopened = json.array(kept.unopened or {}) }
  end
  local followed_commits = followed_up()
  workflow.children(group, {
    workflow = REVIEW, items = { { key = "r", input = json.encode({
      project = input.project, graph = plan.graph, branch = branch, budget_usd = math.max(budget, LEAST_COST),
      env = input.env, recorded_tips = recorded.tips, prior = kept_of(kept), again = read, round = reviews,
      followed = followed_commits,
    }) } }, concurrency = 1, on_failure = "collect_all", grants = { "process.exec", "turn.call" },
  })
  local status, body = workflow.child_result(group, "r")
  if status ~= "completed" then
    cost = cost + (again and 0 or budget)
    return nil, "its run ended " .. status
  end
  local result = json.decode(body)
  cost = cost + result.cost_usd
  for _, line in ipairs(result.notes) do
    notes[#notes + 1] = line
  end
  if not result.reviewed then
    return nil, result.why
  end
  return result
end

local only = {}
for _, name in ipairs(plan.only or {}) do
  only[name] = true
end

-- The units of a list as batches, the units of one batch built in order.
local function split(units, n)
  local batches = {}
  for i, u in ipairs(units) do
    local at = (i - 1) % n + 1
    batches[at] = batches[at] or {}
    batches[at][#batches[at] + 1] = u
  end
  return batches
end

local function titles(findings)
  local out = {}
  for _, each in ipairs(findings) do
    out[#out + 1] = each.title
  end
  return json.array(out)
end

-- One round of fixing: the units of the waves, one wave after another and the
-- units of a wave at the same time, with at most allowance child runs. Answers
-- what it did, and whether it committed anything.
local function round(number, waves, reserve, allowance, known)
  wf.phase("Fix " .. number)
  local entry = { round = number, fixed = {}, not_fixed = {}, requiring = {} }
  local changed, committed = {}, false
  for name in pairs(known or {}) do
    changed[name] = true
  end
  -- With more waves than child runs, waves are put one after another in one.
  local groups = {}
  local each = math.max(1, math.ceil(#waves / allowance))
  for at, wave in ipairs(waves) do
    local g = (at - 1) // each + 1
    groups[g] = groups[g] or {}
    for _, u in ipairs(wave) do
      groups[g][#groups[g] + 1] = u
    end
  end
  local per_wave = math.max(1, allowance // #groups)

  local function left_out(u, why)
    if #u.findings > 0 then
      entry.not_fixed[#entry.not_fixed + 1] = { unit = u.unit, findings = titles(u.findings), why = why }
    end
    for _, required in ipairs(u.waits) do
      if changed[required] then
        entry.requiring[#entry.requiring + 1] = { unit = u.unit, of = json.array({ required }), did = "not checked", why = why }
        broken[u.unit] = true
        break
      end
    end
  end

  for g, group in ipairs(groups) do
    local units, among, names = {}, {}, {}
    for _, u in ipairs(group) do
      local needed = #u.findings > 0 or u.ask == true
      for _, required in ipairs(u.waits) do
        needed = needed or changed[required] or among[required]
      end
      if needed and not only[u.unit] then
        left_out(u, "the commands of its evals were not in the question")
      elseif needed then
        units[#units + 1], among[u.unit] = u, true
      end
    end
    for name, yes in pairs(changed) do
      if yes then
        names[#names + 1] = name
      end
    end
    table.sort(names)
    -- As in a build, a limit that cannot pay for all of them takes the first.
    local room = max_cost - reserve - cost
    while #units > turns_in(room) do
      left_out(table.remove(units), "the cost limit is reached")
    end
    if #units > 0 then
      -- Units of one child run after another cannot be shared out: they may
      -- require each other.
      local batches = each > 1 and { units } or split(units, math.min(#units, per_wave))
      local items, budgets = {}, {}
      for at, list in ipairs(batches) do
        local sent = {}
        for i, u in ipairs(list) do
          sent[i] = { unit = u.unit, base = (plan.bases or {})[u.repository] or u.base, was = u.was,
            waits = json.array(u.waits), findings = json.array(u.findings), required = u.required,
            ask = u.ask, through = u.through }
        end
        budgets[at] = math.floor(room * #list / #units * 100) / 100
        items[at] = { key = "b" .. at, input = json.encode({
          project = input.project, graph = plan.graph, branch = branch, fix = true, units = json.array(sent),
          changed = json.array(names), budget_usd = budgets[at], env = input.env,
        }) }
      end
      local key = "fix-" .. number .. "-" .. g
      children = children + #items
      workflow.children(key, {
        workflow = UNIT, items = items, concurrency = AT_ONCE, on_failure = "collect_all",
        grants = { "process.exec", "turn.call" },
      })
      for at, list in ipairs(batches) do
        local status, body = workflow.child_result(key, "b" .. at)
        if status ~= "completed" then
          cost = cost + budgets[at]
          for _, u in ipairs(list) do
            left_out(u, "its run ended " .. status)
            -- Whether it committed a patch is not known.
            if u.required then
              for _, name in ipairs(below(u.unit)) do
                broken[name] = true
              end
            end
          end
          -- What it committed is not known: the branch is reviewed again.
          committed = true
        else
          local result = json.decode(body)
          cost = cost + result.cost_usd
          for _, line in ipairs(result.notes) do
            notes[#notes + 1] = line
          end
          local of_unit, answered = {}, {}
          for _, u in ipairs(list) do
            of_unit[u.unit] = u
          end
          for _, done_to in ipairs(result.units) do
            local u = of_unit[done_to.unit]
            answered[u.unit] = true
            for _, verdict in ipairs(done_to.judged) do
              rejudged[#rejudged + 1] = verdict
            end
            if done_to.state == "asked" then
              heard[u.unit], patch_of[u.unit] = true, u.was
              changed[u.unit] = done_to.changed == true
              if done_to.changed then
                gives_another(u.unit)
              end
              if not done_to.changed then
                entry.unchanged = entry.unchanged or {}
                entry.unchanged[#entry.unchanged + 1] = u.unit
              end
            elseif done_to.state == "patched" then
              committed, broken[u.unit], heard[u.unit] = true, nil, true
              changed[u.unit] = done_to.changed == true or changed[u.unit]
              patch_of[u.unit] = done_to.commit
              if done_to.changed then
                gives_another(u.unit)
              end
              if done_to.finding then
                entry.fixed[#entry.fixed + 1] = { unit = u.unit, repository = u.repository, commit = done_to.commit,
                  findings = titles(u.findings) }
              end
              if #done_to.of > 0 then
                entry.requiring[#entry.requiring + 1] = { unit = u.unit, of = json.array(done_to.of),
                  did = done_to.finding and "patched" or "built again", commit = done_to.commit }
              end
              if u.required and not done_to.changed then
                entry.unchanged = entry.unchanged or {}
                entry.unchanged[#entry.unchanged + 1] = u.unit
              end
            elseif done_to.state == "holds" then
              broken[u.unit], heard[u.unit] = nil, true
              -- Checked because of what it requires: what requires it is too.
              if done_to.changed then
                changed[u.unit] = true
                gives_another(u.unit)
              end
              entry.requiring[#entry.requiring + 1] = { unit = u.unit, of = json.array(done_to.of), did = "its evals pass" }
            else
              local why = done_to.why or done_to.state
              if done_to.finding then
                entry.not_fixed[#entry.not_fixed + 1] = { unit = u.unit, findings = titles(u.findings), why = why }
                if done_to.state == "declined" or done_to.state == "failed" then
                  for _, each in ipairs(u.findings) do
                    tried[finding_key(u.unit, each.title)] = why
                  end
                end
              else
                broken[u.unit] = true
                entry.requiring[#entry.requiring + 1] = { unit = u.unit, of = json.array(done_to.of),
                  did = done_to.state == "failed" and "failed" or "not checked", why = why }
              end
            end
          end
          -- What the run did not come to, as after a stop.
          for _, u in ipairs(list) do
            if not answered[u.unit] then
              left_out(u, "the round stopped before it")
            end
          end
        end
      end
    end
  end
  entry.fixed, entry.not_fixed, entry.requiring = json.array(entry.fixed), json.array(entry.not_fixed), json.array(entry.requiring)
  entry.unchanged = json.array(entry.unchanged or {})
  return entry, committed
end

-- Says of each finding that was tried and not fixed why, for the next review
-- and the next run.
local function noted(review)
  for _, each in ipairs(review.findings) do
    local why = #each.units == 1 and tried[finding_key(each.units[1], each.title)]
    if why then
      each.left = why
    end
  end
  return review
end

-- The blocking findings of a review that the round's entry says nothing was
-- patched for: what is shown when no review follows. The next run tells what is
-- owed from the recorded review and the commits.
local function unpatched(review, entry)
  local out = {}
  for _, each in ipairs(review.findings) do
    local answered = false
    for _, done_to in ipairs(each.kind == "code" and entry.fixed or {}) do
      for _, title in ipairs(done_to.findings) do
        answered = answered or (done_to.unit == each.units[1] and title == each.title)
      end
    end
    if each.blocking and not answered then
      out[#out + 1] = each
    end
  end
  return out
end

-- The review of the branch, when every unit of the plan is built, what an
-- earlier run did not check first, and the rounds of fixing what it finds.
local latest, why_not, rounds, fixes, patched = nil, nil, {}, false, false
local still_open = {}
local whole = #failed == 0 and #blocked == 0 and #unpaid == 0 and not recorded.refused

-- A review alone was asked about for the commits that were there: with others
-- nothing is patched.
local moved = false
if plan.review_only then
  for name, tip in pairs(recorded.tips or {}) do
    moved = moved or plan.tips[name] ~= tip
  end
end

local pending, checked_first = listed_fix(plan.pending or {}), false
if #pending > 0 and not moved then
  local known = {}
  for _, wave in ipairs(pending) do
    for _, u in ipairs(wave) do
      if u.gave then
        known[u.unit], heard[u.unit], patch_of[u.unit] = true, true, u.was
        changed_of[u.unit] = true
      end
    end
  end
  local allowance = (CHILDREN - children - (FIX_ROUNDS + 1)) // (FIX_ROUNDS + 1)
  if whole and allowance >= 1 then
    local entry, committed = round(0, pending, hold, allowance, known)
    rounds[#rounds + 1], checked_first = entry, committed
    fixes = committed
    -- Also what was only judged is recorded.
    recorded = record()
    for _, line in ipairs(recorded.broken or {}) do
      notes[#notes + 1] = line
    end
  end
end

if #failed > 0 or #blocked > 0 or #unpaid > 0 then
  why_not = "a unit failed, was blocked or was not paid for"
elseif recorded.refused then
  -- A review is kept and not paid for again, so none is started on results
  -- that are not there: the next build records them and reviews.
  why_not = "the results of the evals were not recorded"
elseif moved then
  why_not = "the branch changed since its review"
elseif plan.review.again and plan.review.fix and not checked_first then
  latest = input.recorded
elseif plan.review.again and not checked_first then
  latest, why_not = review_branch(input.recorded, true)
else
  latest, why_not = review_branch(input.recorded or input.prior)
end

local uncommitted = false
for number = 1, FIX_ROUNDS do
  if latest == nil then
    break
  end
  local waves = listed_fix(latest.fix or {})
  local cheapest, found = nil, false
  for _, wave in ipairs(waves) do
    for _, u in ipairs(wave) do
      -- What this run tried and could not fix is not tried in it again.
      local left_to_do = {}
      for _, each in ipairs(u.findings) do
        if not tried[finding_key(u.unit, each.title)] then
          left_to_do[#left_to_do + 1] = each
        end
      end
      u.findings = json.array(left_to_do)
      if #u.findings > 0 then
        found = true
        if only[u.unit] and (cheapest == nil or u.typical_usd < cheapest) then
          cheapest = u.typical_usd
        end
      end
    end
  end
  if not found then
    break
  end
  -- The review that must follow a patch is held back before it starts.
  local reserve = hold
  local allowance = (CHILDREN - children - (FIX_ROUNDS + 1 - number)) // (FIX_ROUNDS + 1 - number)
  local none = number > 1 and "No further round of fixing was started: " or "No round of fixing was started: "
  if cheapest ~= nil and max_cost - cost - reserve < math.max(LEAST_COST, cheapest) then
    notes[#notes + 1] = none .. "what is left of the limit does not pay for a patch and the review after it."
    break
  elseif allowance < 1 then
    notes[#notes + 1] = none .. "the run can start no more child runs. Run lgs build again."
    break
  end
  local entry, committed = round(number, waves, reserve, allowance)
  rounds[#rounds + 1] = entry
  patched = patched or #entry.fixed > 0
  local before = noted(latest)
  if not committed then
    uncommitted = true
    break
  end
  still_open = unpatched(before, entry)
  fixes, latest = true, nil
  recorded = record()
  for _, line in ipairs(recorded.broken or {}) do
    notes[#notes + 1] = line
  end
  if recorded.refused then
    why_not = "the results of the evals were not recorded"
    break
  end
  latest, why_not = review_branch(before)
end
-- Without new commits the findings stand: they are recorded again, with why a
-- patch was not made and the evals as they are now.
if latest ~= nil and (uncommitted or (plan.review.fix and not fixes)) then
  local before = noted(latest)
  still_open = unpatched(before, { fixed = {} })
  latest, why_not = review_branch(before, true)
end

local review = { reviewed = false, ready = false, findings = json.array({}), not_shown = json.array({}), tips = {}, why = why_not }
local review_lines = {}
if latest ~= nil then
  review.reviewed, review.ready, review.why = latest.reviewed, latest.ready, latest.why
  review.findings, review.not_shown = listed_findings(latest.findings), json.array(latest.not_shown)
  review.tips, review_lines = latest.tips, latest.lines
elseif #still_open > 0 then
  review.findings = listed_findings(still_open)
end

local lines = { "Build is done." }
if plan.review_only then
  if fixes then
    lines[1] = review.reviewed and "Fixed and reviewed. Nothing was built now." or "Fixed, not reviewed. Nothing was built now."
  elseif plan.review.again then
    lines[1] = review.reviewed and "The recorded review stands. Nothing was built now." or "Built, not reviewed. Nothing was built now."
  else
    lines[1] = review.reviewed and "Reviewed what was built. Nothing was built now." or "Built, not reviewed. Nothing was built now."
  end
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
for _, entry in ipairs(rounds) do
  for _, each in ipairs(entry.fixed) do
    committed[each.repository] = true
  end
end
if #names == 0 then
  if not plan.review_only then
    say("No unit was built.")
  end
else
  say("Built: " .. table.concat(names, ", "))
end
if next(committed) ~= nil then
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
local function quoted(list)
  local out = {}
  for _, title in ipairs(list) do
    out[#out + 1] = '"' .. title .. '"'
  end
  return table.concat(out, ", ")
end
for _, entry in ipairs(rounds) do
  say(entry.round == 0 and "What requires a patched unit, which an earlier run did not check:" or "Fix round " .. entry.round .. ":")
  for _, each in ipairs(entry.fixed) do
    say("  Patched " .. each.unit .. " (" .. each.commit:sub(1, 12) .. ") for " .. quoted(each.findings))
  end
  for _, each in ipairs(entry.not_fixed) do
    say("  Not fixed in " .. each.unit .. ": " .. quoted(each.findings) .. ": " .. first_line(each.why))
  end
  for _, name in ipairs(entry.unchanged) do
    say("  What " .. name .. " gives to others did not change.")
  end
  for _, each in ipairs(entry.requiring) do
    local did = each.did
    if each.commit then
      did = did .. " (" .. each.commit:sub(1, 12) .. ")"
    end
    if each.why then
      did = did .. ": " .. first_line(each.why)
    end
    say("  " .. each.unit .. " requires " .. table.concat(each.of, ", ") .. ", which changed: " .. did)
  end
end
if patched then
  say("Whether a patched finding is still there, the review after it says.")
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
  for _, each in ipairs(still_open) do
    say("Still open, and blocking: " .. each.title)
  end
  if (not plan.review_only or fixes or review.why == "the branch changed since its review") and #failed == 0 and #blocked == 0 and #unpaid == 0 then
    say("Run lgs build again to review it, without checking out its branch first.")
  end
end
if not recorded.refused then
  say(string.format("Evals: %d pass, %d fail, %d skipped.", recorded.pass, recorded.fail, recorded.skip))
end
say(string.format("Cost: %.2f USD of at most %.2f.", cost, max_cost))
say("Nothing is merged, pushed or deleted.")

local _, mine = followed_up()

return wf.finish({
  project = input.project, settled = mine,
  state = no_money and "stopped_at_cost" or "done", summary = table.concat(lines, "\n"), branch = branch,
  built = json.array(built), failed = json.array(failed), blocked = json.array(blocked), notes = json.array(notes),
  review = review, rounds = json.array(rounds),
  cost_usd = cost, max_cost_usd = max_cost,
})
