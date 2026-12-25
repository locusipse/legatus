-- Hands a cluster of a project's graph over to be built: it plans the builds,
-- runs each against stand-ins, and a person approves the plan. It builds
-- nothing and calls no model; `lgts handoff` starts `forma build` after it.
-- Input: {"project": ID, "node": ID, "max_cost_usd": n or 0, "env": {...}}.
-- Every read, check and write is done by `lgts step`, which asks forma.
local wf = require("centurion.workflow")

local input = json.decode(workflow.input())

local function finish(text)
  return wf.finish({ summary = text, cost_usd = 0 })
end

-- Runs one step of lgts.
-- With again, a step whose daemon died during it is run once more: only for one
-- that writes nothing.
local function step(key, name, value, deadline_ms, again)
  local ran = json.decode(workflow.activity(key, "centurion.check@1", json.encode({
    name = key, argv = json.array({ "lgts", "step", name }), stdin = json.encode(value), env = input.env,
    deadline_ms = deadline_ms,
  }), { attempt_timeout_ms = deadline_ms + 60000, retry = { max_attempts = again and 2 or 1 } }))
  if not ran.passed or ran.stdout.truncated then
    return wf.fail("cut_short", ran.stderr.text ~= "" and ran.stderr.text or "the step " .. name .. " did not finish")
  end
  return json.decode(ran.stdout.text)
end

local function of(digest, graph, part)
  return { project = input.project, node = input.node, max_cost_usd = input.max_cost_usd, digest = digest, graph = graph, part = part }
end

local planned = step("plan", "handoff-plan", of(), 900000, true)
if planned.nothing then
  return finish("There is nothing to build: " .. planned.why .. ". No model was called.")
end
if planned.why ~= nil and planned.why ~= "" then
  return wf.fail("not_ready", planned.why)
end

local waves = 0
for build = 1, planned.builds do
  local tried = step("dry-" .. build, "handoff-dry", of(nil, planned.graph, planned.parts[build]), 900000, true)
  if not tried.ok then
    return wf.fail("dry_run_failed", "The dry run of build " .. build .. " of " .. planned.builds .. " failed: " .. tried.why ..
      ". Nothing was written and no model was called.")
  end
  waves = waves + tried.waves
end

local dry = string.format(
  "\nDry run: passed. Forma's build ran against stand-ins for %d units in %d waves of %d builds and reached its end. " ..
  "It shows that the build starts, reaches every wave and ends on this plan; not that a model will succeed, " ..
  "and no command of an eval ran.\n\n", planned.units, waves, planned.builds)

local approved, answer = wf.gate("begin", planned.head .. dry .. planned.tail)
if not approved then
  local why = answer.reason ~= nil and answer.reason ~= "" and (": " .. answer.reason) or ""
  return finish("Nothing was changed: you did not begin" .. why .. ". No model was called.")
end

local kept = step("approve", "handoff-approve", of(planned.digest), 900000)
if not kept.ok then
  return finish("Nothing was changed: " .. kept.why .. ".")
end
return finish(kept.summary)
