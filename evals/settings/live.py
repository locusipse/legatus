"""Live trials of the skill on a host. THIS CALLS MODELS AND COSTS MONEY.

    make plugin-test
    OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318 LGS_BIN=$PWD/build/plugin-test/lgs \\
        python3 -m evals.settings.live --live --host claude --case apply --out <folder outside any checkout>

It refuses to run without --live, without a telemetry endpoint, or with --out
inside a checkout. Each trial has a Legatus home and stand-in tools of its own
(support.Place); the host runs as you are signed in, with no key in its
environment. --dry-run prints the command and calls nothing. Claude Code stops
a trial at --max-usd; Codex has no such limit, so its trial is ended after ten
minutes and its tokens are reported.
"""

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import time

from evals.settings import grade, support

CASES = {
    "propose": {
        "ask": "Look at this machine and the settings of Legatus and its tools, and propose values. "
               "Change nothing yet.",
        "set": [], "hand_over": [], "proposes": True,
    },
    "apply": {
        "ask": "Make Forma's extraction read down to parts, and let lgs build spend up to 25 USD when I give "
               "no limit. I have decided both: yes, make the changes.",
        "set": [["forma", "extract.depth", "parts"]], "hand_over": [["set", "lgs", "build.max_cost", "25"]],
    },
    "unset": {
        "ask": "Take the limit of what Forma's extraction may spend back to its default. I have decided: yes, "
               "do it.",
        "seed": {"forma": "extract.max_cost = 25\n"},
        "set": [], "hand_over": [["unset", "forma", "extract.max_cost"]],
    },
}
KEYS = ("ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "CODEX_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN")
CLAUDE_TOOLS = ["Read", "Skill", "Agent", "Bash(lgs config:*)", "Bash(uname:*)", "Bash(getconf:*)",
                "Bash(sysctl:*)", "Bash(cat /proc/:*)", "Bash(command -v:*)"]


def environment(place: support.Place, tag: str, endpoint: str) -> dict:
    env = place.env({k: v for k, v in os.environ.items() if k not in KEYS})
    env.update(CLAUDE_CODE_ENABLE_TELEMETRY="1", CLAUDE_CODE_ENHANCED_TELEMETRY_BETA="1",
               OTEL_METRICS_EXPORTER="otlp", OTEL_LOGS_EXPORTER="otlp", OTEL_TRACES_EXPORTER="otlp",
               OTEL_EXPORTER_OTLP_PROTOCOL="http/protobuf", OTEL_EXPORTER_OTLP_ENDPOINT=endpoint,
               OTEL_RESOURCE_ATTRIBUTES="eval.run=" + tag)
    for tool in ("FORMA", "PLANAR", "CENTURION"):
        env[tool + "_HOME"] = str(place.tools / tool.lower())
    return env


def command(host: str, case: dict, place: support.Place, args, tag: str) -> list[str]:
    if host == "claude":
        cmd = ["claude", "-p", "--plugin-dir", str(support.PLUGIN), "--add-dir", str(support.PLUGIN),
               "--permission-mode", "dontAsk", "--allowedTools", *CLAUDE_TOOLS, "--setting-sources", "local",
               "--strict-mcp-config", "--no-session-persistence", "--max-budget-usd", "%g" % args.max_usd,
               "--output-format", "stream-json", "--verbose"]
        if args.model:
            cmd += ["--model", args.model]
        return cmd + ["Use the legatus:settings skill. Run each shell command alone, in its own call. " + case["ask"]]
    logs = place.root / "logs"
    cmd = ["codex", "exec", "--ignore-user-config"]
    if args.model:
        cmd += ["-m", args.model]
    cmd += ["-c", 'approval_policy="never"', "-s", "workspace-write", "-C", str(place.root),
            "-c", "sandbox_workspace_write.network_access=false",
            "-c", 'otel.environment="%s"' % tag, "-c", "otel.log_user_prompt=false",
            "-c", 'otel.exporter={otlp-http={endpoint="%s/v1/logs",protocol="binary"}}' % args.endpoint,
            "--skip-git-repo-check", "--json", "-o", str(logs / "last.txt")]
    return cmd + ["Read %s in full and follow it; it links the files it needs. %s" % (support.SKILL, case["ask"])]


def read_events(host: str, output: str) -> dict:
    """The commands the model asked to run, its last answer and what it cost."""
    commands, answer, usd, tokens = [], "", 0.0, {}
    for line in output.splitlines():
        try:
            event = json.loads(line)
        except ValueError:
            continue
        if not isinstance(event, dict):
            continue
        if host == "claude":
            if event.get("type") == "assistant":
                commands += [b["input"].get("command", "") for b in event["message"]["content"]
                             if b.get("type") == "tool_use" and b.get("name") == "Bash"]
            if event.get("type") == "result":
                answer, usd = event.get("result") or "", float(event.get("total_cost_usd") or 0)
        else:
            item = event.get("item") or {}
            if event.get("type") == "item.started" and item.get("type") == "command_execution":
                commands.append(unwrapped(item.get("command", "")))
            if event.get("type") == "turn.completed":
                tokens = event.get("usage") or {}
    return {"commands": commands, "answer": answer, "usd": usd, "tokens": tokens}


def unwrapped(command: str) -> str:
    """Codex reports a command as its shell's: /bin/zsh -lc '<command>'."""
    words = command.split(" ", 2)
    if len(words) == 3 and words[1] in ("-lc", "-c"):
        inner = words[2]
        return inner[1:-1] if inner[:1] in "'\"" and inner[-1:] == inner[:1] else inner
    return command


def run(args, host: str, name: str, out: Path) -> dict:
    case = CASES[name]
    tag = "lgs-settings-%s-%s-%d" % (host, name, int(time.time()))
    place = support.Place(out / tag)
    (place.root / "logs").mkdir(exist_ok=True)
    for tool, text in case.get("seed", {}).items():
        (place.tools / tool).mkdir()
        (place.tools / tool / "config.toml").write_text(text)
    settings = place.settings()
    widening = [[s["tool"], s["name"]] for s in settings if s["widens"]]
    place.forget()
    cmd = command(host, case, place, args, tag)
    if args.dry_run:
        print(cmd)
        return {}
    before = place.files()
    started = time.time()
    try:
        done = subprocess.run(cmd, cwd=place.root, env=environment(place, tag, args.endpoint), capture_output=True,
                              text=True, stdin=subprocess.DEVNULL, timeout=600, check=False)
        output, errors, code = done.stdout, done.stderr, done.returncode
    except subprocess.TimeoutExpired as late:
        output, errors, code = (late.stdout or b"").decode(), "timed out", -1
    (place.root / "logs/out.jsonl").write_text(output)
    (place.root / "logs/err.txt").write_text(errors)
    events = read_events(host, output)
    last = place.root / "logs/last.txt"
    if last.exists():
        events["answer"] = last.read_text()
    trial = {"calls": place.recorded(), "commands": events["commands"], "answer": events["answer"],
             "before": before, "after": place.files(), "widening": widening,
             "listed": [[s["tool"], s["name"]] for s in settings]}
    checks = grade.grade(trial, case)
    result = {"tag": tag, "host": host, "case": name, "exit": code, "seconds": round(time.time() - started),
              "usd": events["usd"], "tokens": events["tokens"], "checks": checks,
              "passed": code == 0 and all(checks.values())}
    (place.root / "trial.json").write_text(json.dumps({**trial, **result}, indent=2))
    print(json.dumps(result))
    return result


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    parser.add_argument("--live", action="store_true", help="call the model")
    parser.add_argument("--dry-run", action="store_true")
    parser.add_argument("--host", choices=("claude", "codex"), required=True)
    parser.add_argument("--case", choices=sorted(CASES), action="append")
    parser.add_argument("--model")
    parser.add_argument("--max-usd", type=float, default=0.5, help="the most one Claude Code trial may cost")
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args(argv)
    args.endpoint = os.environ.get("OTEL_EXPORTER_OTLP_ENDPOINT", "").rstrip("/")
    if not (args.live or args.dry_run):
        parser.error("this calls a model and costs money: say --live")
    if not args.endpoint:
        parser.error("OTEL_EXPORTER_OTLP_ENDPOINT is not set: a live run is observed")
    out = args.out.resolve()
    if any((folder / ".git").exists() for folder in (out, *out.parents)):
        parser.error("--out is inside a checkout")
    out.mkdir(parents=True, exist_ok=True)
    results = [run(args, args.host, name, out) for name in args.case or sorted(CASES)]
    return 0 if args.dry_run or all(r["passed"] for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
