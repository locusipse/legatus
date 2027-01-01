-- Builds the units of a project's design that are not built: it plans them,
-- rehearses the run against stand-ins, asks a person once, builds each unit in
-- a child run of legatus/build-unit, gives forma the results, and when every
-- unit is built has a child run of legatus/review read what was built as a
-- whole. What that finds the code to break is patched, again in child runs of
-- legatus/build-unit, and the branch is reviewed again, as often as the option
-- "fix_rounds" says. With
-- nothing to build it checks the evals and reviews, or goes on from a recorded
-- review. Nothing is written in a repository and no unit is built before the
-- person approves. Nothing is merged, pushed or deleted.
--
-- What the review leaves to the person is asked in Forma at the end, and the
-- run then ends waiting. With "drafts" set, questions that the person answered
-- come first: a model drafts the change of the design that follows, and the
-- person accepts it before anything is planned.
--
-- Input: {"project": ID, "node": a node of the design or "", "max_cost_usd": n,
--         "env": {...}, "recorded": the recorded review of the build's branches
--         as they are, when there is one and something is left to do,
--         "prior": what the latest completed review of this work kept, which
--         every review of the run goes on from, "did": what recorded runs of the
--         unit workflow did to units,
--         "profiles": the profiles of the repositories, as a JSON text, when there
--         are any: each unit run is given it as it is, and so are the steps
--         that read it; a copy is given its repository's commands only,
--         "drafts": whether answered questions wait for their change,
--         "options": as the manifest declares them}
-- What a branch still owes is decided by `lgs step` alone, from the commits, what
-- the runs did and what Forma holds: this one passes on what its own did.
-- Every read, check and write is done by `lgs step`.
local wf = require("centurion.workflow")

local UNIT = "legatus/build-unit@9"
local REVIEW = "legatus/review@5"
local DRAFT = "legatus/build-draft@2"
local LEAST_COST, MOST_COST = 0.05, 50
-- A run has at most CHILDREN child runs.
local CHILDREN = 64
-- The drafts of changes that follow from answers: how many a run makes, and
-- what one may cost.
local DRAFTS, DRAFT_USD = 3, 0.5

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
-- The manifest holds each option within its bounds, and takes a number between
-- two whole ones as any other.
for _, name in ipairs({ "at_once", "attempts", "fix_rounds" }) do
  if input.options[name] % 1 ~= 0 then
    return wf.fail("bad_input", "options." .. name .. " is a whole number")
  end
end
-- AT_ONCE child runs build at the same time; FIX_ROUNDS rounds of fixing are
-- each followed by a review.
local AT_ONCE, FIX_ROUNDS = math.floor(input.options.at_once), math.floor(input.options.fix_rounds)
local UNIT_OPTIONS = { attempts = math.floor(input.options.attempts) }
local max_cost = input.max_cost_usd
if type(max_cost) ~= "number" or max_cost < LEAST_COST or max_cost > MOST_COST then
  return wf.fail("bad_input", "max_cost_usd is a number from " .. LEAST_COST .. " to " .. MOST_COST)
end

-- A failure is a text of JSON.
local function code_of(lost)
  return type(lost) == "string" and json.decode(lost).code or tostring(lost)
end

-- Runs one step of lgs, and gives its answer and the text of it. A step gives
-- the same end when it is run again, so one whose daemon died is. When soft is
-- set, a step that fails is a refusal, so that what is known by then is said.
-- A copy is given only the commands of its own repository's profile: its text
-- is read again at every step of the run.
local profiles, profile_texts = nil, {}
local function profile_of(repository)
  if not repository or not input.profiles or input.profiles == "" then
    return ""
  end
  if not profile_texts[repository] then
    profiles = profiles or json.decode(input.profiles)
    local entry = profiles[repository]
    profile_texts[repository] = entry
      and json.encode({ [repository] = { commands = json.array(entry.commands or {}) } }) or ""
  end
  return profile_texts[repository]
end

-- A step that is run again after a round of fixing has a key of its own. Only
-- the steps that read the profiles are given them: their text is read again at
-- every step, against the run's limit.
local PROFILED = { plan = true, record = true }
local ran_before = {}
local function step(name, value, deadline_ms, soft)
  value.project = input.project
  if PROFILED[name] then
    value.profiles, value.path = input.profiles, input.path
  end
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
      local out = json.decode(ran.stdout.text)
      return out, ran.stdout.text
    end
    why = ran.stderr.text ~= "" and ran.stderr.text or why
  else
    why = why .. " (" .. code_of(lost) .. ")"
  end
  if soft then
    return { refused = "step", why = why }
  end
  return wf.fail("cut_short", why)
end

local cost = 0
-- The child runs that were started.
local children = 0
local function called(before)
  return before > 0 and string.format(" %.2f USD spent.", before) or " No model was called."
end

-- Whether a drafted change of the design was made and committed.
local changed = false

-- The answers whose change is made, by name, and those that wait, as last read:
-- each with how a person settles it without a draft.
local made_of, waiting = {}, {}
-- Whether the step that makes a change was lost: it may have been made.
local cut = false

-- Why nothing is planned, with what of the answers is made and what is not.
local function answers_end(why)
  local names, hands = {}, {}
  for _, each in ipairs(waiting) do
    -- Of a change that was cut short, its own answers alone are spoken of, and
    -- nothing is to be done by hand: it may be made.
    if not cut or each.draft then
      names[#names + 1] = each.name
    end
    if not cut then
      hands[#hands + 1] = each.hand
    end
  end
  local made = "the change of the design that follows from your answers to " .. table.concat(made_of, ", ") ..
    " is made and committed"
  local said
  if cut then
    said = (#made_of > 0 and made .. ". " or "") .. "It is not known whether the change of the design that follows from your answers to " ..
      table.concat(names, ", ") .. " was made: " .. why .. "."
  elseif #made_of == 0 then
    said = "the change of the design that follows from what you decided is not made: " .. why ..
      ". The next lgs build drafts it again."
  elseif #names == 0 then
    said = made .. ", but nothing was planned: " .. why .. ". To go on, run lgs build again."
  else
    said = made .. ". That for " .. table.concat(names, ", ") .. " is not: " .. why ..
      ". Run lgs build again, which drafts what is left."
  end
  said = "Nothing was built: " .. said .. called(cost)
  if #hands > 0 then
    said = said .. "\nTo settle it by hand instead:\n" .. table.concat(hands, "\n")
  end
  return said
end

-- The changes of the design that follow from answered questions. Answers why
-- there is nothing to plan, or nil when every answer is followed.
local function follow_answers()
  local feedback, digest, outcome = {}, nil, nil
  for number = 1, DRAFTS + 1 do
    local read = step("answers", { node = input.node, round = number }, 900000, true)
    if read.refused then
      return read.why
    elseif read.questions == 0 then
      return nil
    end
    waiting = read.waiting
    if number > DRAFTS then
      return outcome or "there are more answers than one build drafts changes for"
    end
    if read.digest ~= digest then
      feedback, digest = {}, read.digest
    end
    local budget = math.floor(math.min(DRAFT_USD, max_cost - cost) * 100 + 1e-6) / 100
    if budget < LEAST_COST then
      return "the cost limit is reached"
    end
    local task = read.task
    task.task, task.nodes, task.feedback = "answers", json.array(task.nodes), json.array(feedback)
    children = children + 1
    -- Apart from the keys of the steps: that of a second check is "draft-2".
    local group = "drafting-" .. number
    workflow.children(group, {
      workflow = DRAFT, items = { { key = "d", input = json.encode({ task = json.encode(task), max_budget_usd = budget }) } },
      concurrency = 1, on_failure = "collect_all", grants = { "turn.call" },
    })
    local status, body = workflow.child_result(group, "d")
    if status ~= "completed" then
      cost = cost + budget
      return "the run of the draft ended " .. status
    end
    local made = json.decode(body)
    cost = cost + made.cost_usd
    if made.why_not then
      return "no change was drafted: " .. made.why_not
    end
    local draft = { digest = read.digest, edits = json.array(made.edits), why = made.why }
    local checked = step("draft", { node = input.node, draft = draft }, 900000, true)
    if checked.ok == nil then
      return checked.why
    elseif checked.stale then
      return checked.refused
    elseif not checked.ok then
      outcome = "the drafted change could not be used: " .. checked.refused
      feedback[#feedback + 1] = { edits = json.array(made.edits), reason = checked.refused }
    else
      local approved, answer = wf.gate("change-" .. number, checked.summary)
      if approved then
        local applied = step("follow", { node = input.node, draft = draft }, 900000, true)
        if applied.applied == nil then
          cut = true
          return "the change was cut short (" .. applied.why .. "): run lgs build again, which puts back what is half made"
        elseif not applied.applied then
          return applied.why
        end
        outcome, changed = nil, true
        local left = {}
        for _, each in ipairs(waiting) do
          if each.draft then
            made_of[#made_of + 1] = each.name
          else
            left[#left + 1] = each
          end
        end
        waiting = left
      else
        outcome = "you did not accept the change"
        if answer.reason == nil or answer.reason == "" then
          return outcome
        end
        feedback[#feedback + 1] = { edits = json.array(made.edits), reason = answer.reason }
      end
    end
  end
end

if input.drafts then
  wf.phase("Answers")
  local why = follow_answers()
  if why ~= nil then
    return wf.finish({
      project = input.project, state = "not_started", cost_usd = cost,
      summary = answers_end(why),
    })
  end
end

-- What an earlier review kept, as a step is given it.
local function kept_of(review)
  if not review then
    return nil
  end
  return { graph = review.graph, tips = review.tips, findings = listed_findings(review.findings or {}),
    evals_open = review.evals_open, keys = review.keys, seen = review.seen, cut = review.cut }
end
local prior = kept_of(input.prior)
local plan, planned = step("plan", { node = input.node, max_cost_usd = math.floor((max_cost - cost) * 100 + 1e-6) / 100,
  recorded = kept_of(input.recorded), did = json.array(input.did or {}), prior = prior,
  programs = input.programs, path = input.path }, 900000)
-- A change of the design gave a repository its first command: the change
-- stands, and the profile is drafted before the next build, by lgs.
if plan.refused == "unprofiled" then
  return wf.finish({
    project = input.project, state = "not_started", cost_usd = cost,
    summary = "Nothing was built: " .. plan.why .. "." .. (changed and
      " The change of the design that follows from what you decided is made and committed." or "") .. called(cost),
  })
end
if plan.refused then
  -- The limit is then what the drafts left of the person's.
  return wf.fail(plan.refused, plan.why .. (cost > 0 and string.format(
    " The design is changed, and its draft cost %.2f USD of the limit: run lgs build again.", cost) or ""))
end
if plan.nothing then
  return wf.finish({ state = "nothing", summary = plan.summary .. called(cost), cost_usd = cost })
end

local tried = step("rehearse", { max_cost_usd = max_cost, plan = planned }, 900000)
if not tried.ok then
  return wf.fail("rehearsal_failed", "The rehearsal failed: " .. tried.why .. ". Nothing was built." .. called(cost))
end

local approved, answer = wf.gate("begin", plan.summary .. "\n\n" .. tried.said .. "\n\n" .. plan.cost)
if not approved then
  local why = answer.reason ~= nil and answer.reason ~= "" and (": " .. answer.reason) or ""
  return wf.finish({
    state = "not_started", summary = "Nothing was " .. (cost > 0 and "built" or "changed") .. ": you did not approve" .. why .. "." .. called(cost),
    cost_usd = cost,
  })
end

local stopped, no_money = nil, false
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

-- Money for one review is not for the units, nor for patches.
local hold = plan.review.hold_usd

-- The units that money pays for, each taking the least a turn needs.
local function turns_in(money)
  return math.max(0, math.floor(money * 100 + 1e-6) // math.floor(LEAST_COST * 100 + 0.5))
end

-- What the runs of the unit workflow did to units, the earlier ones and those
-- of this run, as each said it.
local did = input.did or {}
local function record_did(units)
  for _, each in ipairs(units) do
    did[#did + 1] = { unit = each.unit, state = each.state, commit = each.commit, changed = each.changed, at = each.at }
  end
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
        budget_usd = budgets[at], env = input.env, profiles = input.profiles, options = UNIT_OPTIONS,
        lgs = input.lgs, work = input.work, programs = input.programs,
        path = input.path,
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
        record_did(result.units)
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

-- Whose commands they are, as the key of a command's step says it for the screen.
local function whose()
  return "on the branch"
end

local branch = plan.branch or ""
-- What the judges found of units that were checked after a patch.
local rejudged = {}
-- The commands of the evals that record what was built run here too.
-- The commands of an eval are steps of this run, each in a working copy that one
-- step makes and another removes. A command that was lost, as with the daemon,
-- is run again in a new copy: it says nothing about the code.
local LOST_TRIES, KEPT_BYTES = 5, 2000
-- What Centurion says of a command whose end was not seen. UNSTARTED cannot
-- start as the code has it: its eval fails, and the builder is told. NOT_LET is
-- one the run may not start: no other copy changes that, so it ends the unit at
-- once and no builder is paid for it. Every other code says nothing of the code:
-- the command is lost, and runs again in a new copy.
local UNSTARTED = { spawn_failed = true, script_missing = true, script_outside_folder = true,
  script_not_executable = true, invalid_input = true, cwd_outside_worktree = true }
local NOT_LET = { program_not_granted = true, env_not_granted = true, invalid_grant = true,
  capability_not_granted = true, exec_admission_refused = true }
local commands_run = 0

-- The last of a text, cut at a character.
local function ending(text, most)
  local from = math.max(1, #text - (most or KEPT_BYTES) + 1)
  while from > 1 and from <= #text and text:byte(from) & 0xC0 == 0x80 do
    from = from + 1
  end
  return text:sub(from)
end

-- The end of what a command wrote, each stream with room of its own, so that
-- noise on one does not push out what the other says.
local function said_by(ran)
  local parts, both = {}, ran.stdout.text ~= "" and ran.stderr.text ~= ""
  for _, name in ipairs({ "stdout", "stderr" }) do
    local stream = ran[name]
    if stream.text ~= "" then
      if stream.truncated then
        local of = stream.bytes and string.format(" of %d bytes", stream.bytes) or ""
        parts[#parts + 1] = name .. of .. ", only its end is kept:"
      elseif both then
        parts[#parts + 1] = name .. ":"
      end
      parts[#parts + 1] = ending(stream.text)
    end
  end
  return table.concat(parts, "\n")
end

-- What a command is given of the run's variables: its compiler's folders.
local function command_env()
  local out = {}
  for _, name in ipairs({ "GOCACHE", "GOMODCACHE", "RUSTUP_HOME" }) do
    out[name] = input.env[name]
  end
  return out
end

-- Runs one command in a copy. Answers what it did, or nil and why it was lost.
local function run_command(c, cwd)
  local argv = { c.program }
  for i = 2, #c.argv do
    argv[i] = c.argv[i]
  end
  commands_run = commands_run + 1
  local answered, lost = workflow.try_activity("run-" .. commands_run .. ":" .. ending(whose(), 100) .. ": " .. ending(table.concat(c.argv, " "), 120),
    "centurion.check@1", json.encode({
    name = ending(table.concat(c.argv, " ")):sub(1, 128), argv = json.array(argv), cwd = cwd, env = command_env(),
    deadline_ms = c.deadline_ms, output_bytes = KEPT_BYTES, output_keep = "end", hold_folder = true,
  }), { attempt_timeout_ms = c.deadline_ms + 60000, retry = { max_attempts = 1 }, uses = c.heavy and { heavy = 1 } or nil })
  local one = { argv = json.array(c.argv), deadline_ms = c.deadline_ms }
  if answered == nil then
    local code = code_of(lost)
    if UNSTARTED[code] then
      one.error = code .. ": " .. ending(json.decode(lost).message or "")
      return one
    end
    return nil, code
  end
  local ran = json.decode(answered)
  one.passed, one.exit_status, one.timed_out = ran.passed, ran.exit_status, ran.timed_out
  if not ran.passed then
    one.output = said_by(ran)
    one.signal = type(ran.signal) == "number" and ran.signal or nil
  end
  return one
end

-- Runs the commands of one eval, up to the first that does not pass, on of.commit
-- or else on the work of.base and of.tree name; asked(name, value) takes a step.
-- Answers what they did and the copy, or nil and the refusal.
local function run_eval(asked, id, of)
  local why
  for _ = 1, LOST_TRIES do
    -- A copy that could not be made is asked for again: the builder is paid by
    -- now, and one failure must not lose its work.
    local copy
    for _ = 1, LOST_TRIES do
      copy = asked("copy", { eval = id, commit = of.commit, base = of.base, tree = of.tree })
      if copy.refused ~= "step" then
        break
      end
    end
    if copy.refused then
      -- The work can still be had from git while it keeps what nothing names.
      if copy.refused == "step" and of.tree then
        copy.why = "what was written is in git tree " .. of.tree .. ", as no copy of it could be made: " .. copy.why
      end
      return nil, copy
    end
    -- What is run again, and what follows, is of the same commit.
    of.commit = copy.commit
    -- slow is the time limit of a heavy command that was lost.
    local said, lost, slow = {}, nil, nil
    for _, c in ipairs(copy.commands) do
      local one
      one, lost = run_command(c, copy.cwd)
      slow = lost and c.heavy and c.deadline_ms or nil
      if one then
        said[#said + 1] = one
      end
      if not one or not one.passed then
        break
      end
    end
    -- Removed only when nothing works there any more.
    local removed = asked("remove", { dir = copy.dir })
    if removed.refused then
      return nil, removed
    end
    -- A daemon that dies gives up the slot and leaves the command running: a
    -- lost heavy command is waited for, as long as it may take, one step for up
    -- to a minute of it. What still holds the copy then may be anything the
    -- command left, so the work goes on beside it.
    for _ = 1, math.ceil((slow or 0) / 60000) do
      if not removed.left then
        break
      end
      removed = asked("remove", { dir = copy.dir })
      if removed.refused then
        return nil, removed
      end
    end
    if removed.left then
      notes[#notes + 1] = slow
        and "A heavy command of " .. id .. " was lost and may still run in " .. removed.left
          .. ", which is kept. It was not waited for longer."
        or "A command may still be working in " .. removed.left .. ": it is kept."
    end
    if removed.stuck then
      notes[#notes + 1] = removed.stuck .. " could not be removed and is left behind: " .. removed.why
    end
    if not lost then
      return { id = id, commands = json.array(said) }, copy
    end
    if NOT_LET[lost] then
      return nil, { refused = "step", why = "the run was not let start a command of " .. id .. " (" .. lost .. ")" }
    end
    why = lost
  end
  return nil, { refused = "step", why = "a command of " .. id .. " did not finish (" .. why .. ")" }
end

-- Runs what build-record names. Answers a refusal, or nil and an entry for each
-- eval with the commit it ran on.
local function rerun(run)
  local ran, at = {}, {}
  for _, each in ipairs(run) do
    for _, e in ipairs(each.evals) do
      local function asked(name, value)
        value.unit, value.graph, value.branch = e.unit, plan.graph, plan.branch
        if name == "copy" then
          value.profiles, value.path = profile_of(each.repository), input.path
        end
        return step(name, value, 900000, true)
      end
      local one, copy = run_eval(asked, e.eval, { commit = each.commit })
      if not one then
        return copy
      end
      ran[#ran + 1], at[#at + 1] = one, each.commit
    end
  end
  local out = step("results", { ran = json.array(ran) }, 900000, true)
  if out.refused then
    return out
  end
  for i, entry in ipairs(out.results) do
    entry.at = at[i]
  end
  return nil, json.array(out.results)
end

-- The lines of files a profile was drawn from that were said.
local told = {}
-- Records what was built as it is now, and removes the worktrees. Also before a
-- review alone: it reads what the evals give on the code as it is.
local function record()
  local asked = {
    graph = plan.graph, branch = branch, results = json.array(failures), only = json.array(plan.only or {}),
    rejudged = json.array(rejudged), split = true,
  }
  local recorded = step("record", asked, 900000, true)
  if recorded.run then
    local refused, ran = rerun(recorded.run)
    if refused then
      recorded = refused
    else
      asked.ran = ran
      recorded = step("record", asked, 900000, true)
    end
  end
  if recorded.refused then
    notes[#notes + 1] = "The results were not recorded: " .. recorded.why
    if #failed > 0 then
      notes[#notes + 1] = "A unit listed as failed may be committed: run lgs build again to see."
    end
  end
  -- A build may change a file a profile was drawn from: it is said once.
  for _, line in ipairs(recorded.outdated or {}) do
    if not told[line] then
      told[line] = true
      notes[#notes + 1] = line
    end
  end
  local cleaned = step("clean", { graph = plan.graph, branch = branch }, 900000, true)
  if cleaned.refused then
    notes[#notes + 1] = "The build's worktrees are still there, and lgs build removes them: " .. cleaned.why
  end
  for _, dir in ipairs(cleaned.kept or {}) do
    notes[#notes + 1] = dir .. " is kept: a command may still be working in it, or it cannot be removed. A later lgs build"
      .. " tries again."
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
-- Why a finding that was tried was not fixed, by unit and title.
local tried = {}

local function finding_key(unit, title)
  return unit .. "\n" .. title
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
  workflow.children(group, {
    workflow = REVIEW, items = { { key = "r", input = json.encode({
      project = input.project, graph = plan.graph, branch = branch, budget_usd = math.max(budget, LEAST_COST),
      env = input.env, recorded_tips = recorded.tips, prior = kept_of(kept), again = read, round = reviews,
      did = json.array(did), lgs = input.lgs, work = input.work,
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
      if needed and u.held then
        left_out(u, "what is asked about its design waits for you")
      elseif needed and not only[u.unit] then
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
            ask = u.ask, asked = u.asked, through = u.through }
        end
        budgets[at] = math.floor(room * #list / #units * 100) / 100
        items[at] = { key = "b" .. at, input = json.encode({
          project = input.project, graph = plan.graph, branch = branch, fix = true, units = json.array(sent),
          changed = json.array(names), budget_usd = budgets[at], env = input.env, profiles = input.profiles,
          options = UNIT_OPTIONS, lgs = input.lgs, work = input.work, programs = input.programs,
          path = input.path,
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
          record_did(result.units)
          for _, done_to in ipairs(result.units) do
            local u = of_unit[done_to.unit]
            answered[u.unit] = true
            for _, verdict in ipairs(done_to.judged) do
              rejudged[#rejudged + 1] = verdict
            end
            -- What it gives may differ: what requires it is checked in this round.
            if done_to.changed or done_to.through then
              changed[u.unit] = true
            end
            if done_to.state == "asked" then
              if not done_to.changed then
                entry.unchanged = entry.unchanged or {}
                entry.unchanged[#entry.unchanged + 1] = u.unit
              end
            elseif done_to.state == "patched" then
              committed = true
              if done_to.finding then
                entry.fixed[#entry.fixed + 1] = { unit = u.unit, repository = u.repository, commit = done_to.commit,
                  findings = titles(u.findings) }
              end
              if #done_to.of > 0 then
                entry.requiring[#entry.requiring + 1] = { unit = u.unit, of = json.array(done_to.of),
                  did = "patched", commit = done_to.commit }
              end
              if u.required and done_to.changed == false then
                entry.unchanged = entry.unchanged or {}
                entry.unchanged[#entry.unchanged + 1] = u.unit
              end
            elseif done_to.state == "holds" then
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

local pending, checked_first = listed_fix(plan.pending or {}), false
-- What a recorded review or a patch left to do was asked about for the commits
-- that were there, in the repositories the question names: with others nothing
-- is patched. Without either, the review reads what is there.
local moved = false
if plan.review_only and (input.recorded or #pending > 0) then
  for name, tip in pairs(plan.tips) do
    moved = moved or (recorded.tips or {})[name] ~= tip
  end
end

if #pending > 0 and not moved then
  local known = {}
  for _, wave in ipairs(pending) do
    for _, u in ipairs(wave) do
      if u.gave then
        known[u.unit] = true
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
elseif plan.review.again and not checked_first then
  -- What is patched follows from it, as something may be decided since.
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
if latest ~= nil and uncommitted then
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

-- What the findings leave to the person is asked now, after the last commit of
-- the run: an open question makes its units not ready to build. Without a review
-- of the last commits nothing is asked: the next build has to review them first.
local waiting, decided, folder = json.array({}), {}, nil
if latest ~= nil then
  local steered = step("steer", { graph = plan.graph, findings = review.findings,
    waits = json.array(latest.waits or {}) }, 900000, true)
  if steered.refused then
    notes[#notes + 1] = "What the review leaves to you was not asked in Forma, and lgs build asks it: " .. steered.why
  else
    waiting, decided, folder = json.array(steered.waiting), steered.decided, steered.folder
    for _, each in ipairs(waiting) do
      each.units, each.how = json.array(each.units), json.array(each.how)
    end
    if steered.why ~= "" then
      notes[#notes + 1] = "Not all that the review leaves to you was asked in Forma, and lgs build asks it: " .. steered.why
    end
  end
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
if #waiting > 0 then
  say("Waiting for you: " .. (#waiting == 1 and "1 decision" or #waiting .. " decisions") ..
    " in Forma, listed at the end. The branch is not ready to merge.")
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
      local git = "git -C '" .. r.path .. "' "
      say("  " .. git .. "log --oneline HEAD.." .. plan.branch .. " lists its commits; " .. git .. "diff HEAD..." .. plan.branch .. " shows the code")
      say("  " .. (review.ready and "To merge it" or "It is not ready to merge; once it is") .. ": " .. git .. "merge --no-ff " .. plan.branch .. " (do not squash)")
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
if #waiting > 0 then
  say("For you to decide in Forma:")
  for _, each in ipairs(waiting) do
    say("  " .. each.says)
    say("    " .. (each.kind == "proposal" and "A proposed change" or "A question") .. " about " .. table.concat(each.units, ", ") .. ": " .. each.name)
    for i, how in ipairs(each.how) do
      say((i == 1 and "    To decide: " or "    or: ") .. how)
    end
  end
  say("See each with its options in Forma's queue: run 'lgs forma' on " .. folder .. ". Commit what you answered there; after you accept a change, " ..
    "first commit or put back what you changed under generated/specs, which it writes over, then run 'lgs forma spec' and commit the specs too. " ..
    "Then run lgs build again.")
end
if #decided > 0 then
  say(table.concat(decided, ", ") .. " was decided in Forma. Run lgs build again to go on from it.")
end
say(string.format("Cost: %.2f USD of at most %.2f.", cost, max_cost))
say("Nothing is merged, pushed or deleted.")

return wf.finish({
  project = input.project,
  state = #waiting > 0 and "waiting" or no_money and "stopped_at_cost" or "done", waiting = waiting, summary = table.concat(lines, "\n"), branch = branch,
  built = json.array(built), failed = json.array(failed), blocked = json.array(blocked), notes = json.array(notes),
  review = review, rounds = json.array(rounds),
  cost_usd = cost, max_cost_usd = max_cost,
})
