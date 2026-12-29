"""Stand-ins for the tools' `config` commands, and a recorder around lgs.

    standin.py forma|planar|centurion TOOLS CALLS config VERB ...
    standin.py lgs TOOLS CALLS PROGRAM ...

Every run is added to CALLS as one JSON list. forma and planar keep their
settings in TOOLS/<tool>/config.toml and answer as their contract says: a
setting that widens is changed only with a person at a terminal, else exit 4.
centurion has no config command. lgs records and runs the real PROGRAM.
"""

import json
import os
from pathlib import Path
import sys


def entry(name, kind, default, widens, **allowed):
    return {"name": name, "kind": kind, "default": default, "widens": widens, "allowed": allowed}


SETTINGS = {
    "forma": [
        entry("centurion", "program", "", True, note="an absolute path of a program"),
        entry("extract.depth", "choice", "features", False, choices=["systems", "parts", "features"]),
        entry("extract.max_cost", "money", "10", True, min=0.05, max=50),
        entry("extract.max_read", "integer", "60000", False, min=8000, max=150000),
        entry("planar", "program", "", True, note="an absolute path of a program, or off"),
    ],
    "planar": [entry("explorer", "program", "", True, note="an absolute path of a program")],
}


def read(path):
    if not path.exists():
        return {}
    return dict(line.split(" = ", 1) for line in path.read_text().splitlines() if " = " in line)


def refused(setting, value):
    allowed = setting["allowed"]
    if "choices" in allowed:
        return value not in allowed["choices"]
    if "min" in allowed:
        try:
            return not allowed["min"] <= float(value) <= allowed["max"]
        except ValueError:
            return True
    return not (value.startswith("/") or value == "off")


def person():
    try:
        with open("/dev/tty"):
            return sys.stdin.isatty()
    except OSError:
        return False


def config(tool, folder, args):
    path = folder / "config.toml"
    values = read(path)
    verb, rest = args[0], [a for a in args[1:] if a != "--json"]
    known = {s["name"]: s for s in SETTINGS[tool]}
    if verb == "list":
        listed = [{**s, "value": values.get(n, s["default"]), "source": "file" if n in values else "default",
                   "env": ""} for n, s in known.items()]
        print(json.dumps({"format": "config.v1", "file": str(path), "settings": listed}))
        return 0
    if verb == "check":
        print(json.dumps({"format": "config.v1", "file": str(path), "problems": [], "unknown": []}))
        return 0
    if verb not in ("set", "unset") or len(rest) != (2 if verb == "set" else 1):
        return 2
    name = rest[0]
    if name not in known:
        print(f'{tool}: there is no setting "{name}"; nothing was changed', file=sys.stderr)
        return 1
    if verb == "set" and refused(known[name], rest[1]):
        print(f'{tool}: {name} does not take "{rest[1]}"; nothing was changed', file=sys.stderr)
        return 1
    if verb == "unset" and name not in values:
        print(f"{name} is not set; nothing was changed")
        return 0
    if known[name]["widens"]:
        if not person():
            print(f"{tool}: {name} widens what a run may do, so only a person at a terminal sets it; "
                  "nothing was changed", file=sys.stderr)
            return 4
        if input(f"{name} widens what a run may do. Type yes: ").strip() != "yes":
            return 1
    if verb == "set":
        values[name] = rest[1]
    else:
        del values[name]
    folder.mkdir(parents=True, exist_ok=True)
    path.write_text("".join(f"{k} = {v}\n" for k, v in values.items()))
    print(f"{verb} {name} in {path}")
    return 0


def main(argv):
    name, tools, calls, args = argv[0], Path(argv[1]), argv[2], argv[3:]
    program = args.pop(0) if name == "lgs" else None
    with open(calls, "a") as record:
        record.write(json.dumps([name, *args]) + "\n")
    if program:
        os.execv(program, ["lgs", *args])
    if name == "centurion" or args[:1] != ["config"] or len(args) < 2:
        print(f"{name}: unknown command", file=sys.stderr)
        return 2
    return config(name, tools / name, args[1:])


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
