-- Drafts the profile of each repository a build needs one for: its commands,
-- which are heavy and how long each may take. A model reads the build files and
-- drafts it, code checks the draft, and a person approves it before it is
-- written to the project's folder.
-- Input: {"project": ID, "repositories": [{"name": n, "branch": b, "commit": c}],
--         "max_cost_usd": n, "env": {...}}.
-- Every read, check and write is done by `lgs step`.
local wf = require("centurion.workflow")

local TURNS, TURN_USD, LEAST_USD = 3, 1.0, 0.05

local input = json.decode(workflow.input())
local spent = 0

-- Runs one step of lgs, or returns nil and why it did not run.
local function step(key, name, value)
  local ran = json.decode(workflow.activity(key, "centurion.check@1", json.encode({
    name = key, argv = json.array({ "lgs", "step", name }), stdin = json.encode(value), env = input.env,
  })))
  if not ran.passed or ran.stdout.truncated then
    return nil, ran.stderr.text ~= "" and ran.stderr.text or "the step " .. name .. " did not finish"
  end
  return json.decode(ran.stdout.text)
end

-- One model turn in a run of its own, or nil and why it gave nothing.
local function draft(key, task, feedback, budget)
  workflow.children(key, {
    workflow = "legatus/assess-draft@3",
    items = { { key = "draft", input = json.encode({ task = task, feedback = json.array(feedback), max_budget_usd = budget }) } },
    concurrency = 1,
    on_failure = "collect_all",
    grants = { "turn.call" },
  })
  local status, body = workflow.child_result(key, "draft")
  if status ~= "completed" then
    local why = tostring(body)
    local cost = budget -- unless the failure says what it cost
    if string.sub(why, 1, 1) == "{" then
      local failure = json.decode(why)
      if type(failure.cost_usd) == "number" then
        cost = failure.cost_usd
      end
      why = failure.message or why
    end
    spent = spent + cost
    return nil, why
  end
  local done = json.decode(body)
  spent = spent + done.cost_usd
  return done
end

local written, left = {}, {}
for at, repository in ipairs(input.repositories) do
  wf.phase("Profile " .. at)
  local of = { project = input.project, repository = repository.name, branch = repository.branch, commit = repository.commit }
  local function with(fields)
    for name, value in pairs(of) do
      fields[name] = value
    end
    return fields
  end
  local feedback, outcome = {}, nil
  local read, problem = step("read-" .. at, "assess-read", with({}))
  if read == nil then
    outcome = problem
  end
  for turn = 1, read and TURNS or 0 do
    local budget = math.min(TURN_USD, input.max_cost_usd - spent)
    if budget < LEAST_USD then
      outcome = "the cost limit was reached"
      break
    end
    local made, why = draft("draft-" .. at .. "-" .. turn, read.task, feedback, budget)
    if made == nil then
      outcome = "no draft: " .. why
      break
    end
    local commands = json.array(made.commands)
    local ok, unchecked = step("check-" .. at .. "-" .. turn, "assess-check", with({ commands = commands, why = made.why }))
    if ok == nil then
      outcome = unchecked
      break
    elseif not ok.ok then
      outcome = "the draft could not be used: " .. ok.refused
      feedback[#feedback + 1] = { drafted = commands, reason = ok.refused }
    else
      local approved, answer = wf.gate("profile-" .. at .. "-" .. turn, ok.summary)
      if approved then
        local done, failed = step("write-" .. at, "assess-write", with({ commands = commands }))
        outcome = done == nil and ("it was not written: " .. failed) or nil
        break
      end
      outcome = "rejected"
      if answer.reason == nil or answer.reason == "" then
        break
      end
      feedback[#feedback + 1] = { drafted = commands, reason = answer.reason }
    end
  end
  if outcome == nil then
    written[#written + 1] = repository.name
  else
    left[#left + 1] = repository.name .. ": " .. outcome
  end
end

local summary = #written == 1 and "1 profile written." or #written .. " profiles written."
for _, each in ipairs(left) do
  summary = summary .. " No profile of " .. each .. "."
end
return wf.finish({ summary = summary, written = json.array(written), left = json.array(left), cost_usd = spent })
