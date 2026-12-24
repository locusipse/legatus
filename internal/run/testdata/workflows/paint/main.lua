-- A question, then an approval, and no model: enough to start, follow and
-- answer a run. Input: {"wall": "..."}.
local wf = require("centurion.workflow")
local input = json.decode(workflow.input())

local colour = wf.ask("colour", "Which colour for the " .. input.wall .. "?", { choices = { "red", "blue" } })
local approved = wf.gate("paint", "Paint the " .. input.wall .. " " .. tostring(colour) .. ".")
if not approved then
  return wf.fail("rejected", "The " .. input.wall .. " was not painted.")
end
return wf.finish({ summary = "The " .. input.wall .. " is " .. tostring(colour) .. "." })
