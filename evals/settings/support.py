"""Shared pieces of the settings skill's evals: the plugin's files, the lgs
lines in them, and a place to run them in.

A place holds its own Legatus home with no install, so lgs finds the tools on
PATH: the stand-ins of standin.py. Nothing outside it is read or written.
"""

import json
import os
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[2]
PLUGIN = ROOT / "plugins/legatus"
SKILL = PLUGIN / "skills/settings/SKILL.md"
FENCE = re.compile(r"^[ \t]*```(\S*)[ \t]*(.*)$")
PLACEHOLDER = re.compile(r"<([A-Z][A-Z_]*)>")
# The variables that would lead a command to the homes and settings of whoever
# runs the evals.
THEIRS = ("LEGATUS_HOME", "LEGATUS_REPO", "FORMA_HOME", "PLANAR_HOME", "CENTURION_HOME",
          "CENTURION_DATABASE", "CENTURION", "FORMA_PLANAR", "PLANAR_EXPLORER",
          "FORMA_INSTALLED_CENTURION", "PLANAR_INSTALLED_EXPLORER")


def lgs_bin() -> str:
    """The lgs under test: LGS_BIN, which make plugin-test builds."""
    path = os.environ.get("LGS_BIN", "")
    if not path or not Path(path).is_file():
        raise RuntimeError("set LGS_BIN to a built lgs (make plugin-test does)")
    return str(Path(path).resolve())


def instruction_files() -> list[Path]:
    """The skill, the agent and the references: what a model follows."""
    return [SKILL, *sorted(PLUGIN.glob("agents/*.md")), *sorted(PLUGIN.glob("references/*.md"))]


def fenced_blocks(text: str) -> list[tuple[str, list[str]]]:
    """Each fenced block of a Markdown text as (language, lines)."""
    blocks, current = [], None
    for line in text.splitlines():
        match = FENCE.match(line)
        if current is None and match:
            current = (match.group(1), [])
        elif current is not None and line.lstrip().startswith("```"):
            blocks.append(current)
            current = None
        elif current is not None:
            current[1].append(line)
    return blocks


def lgs_lines() -> list[tuple[Path, str]]:
    """Every line starting with lgs in a fenced block: what is run, and what is
    handed to the person."""
    return [(path, line.strip())
            for path in instruction_files()
            for _language, lines in fenced_blocks(path.read_text())
            for line in lines
            if line.strip().startswith("lgs ")]


class Place:
    """A temporary Legatus home, the stand-in tools and the built lgs."""

    def __init__(self, root: Path | None = None) -> None:
        self.root = Path(root or tempfile.mkdtemp(prefix="lgs-settings-")).resolve()
        self.home = self.root / "legatus"
        self.tools = self.root / "tools"
        self.bin = self.root / "bin"
        self.calls = self.root / "calls.jsonl"
        for folder in (self.home, self.tools, self.bin, self.root / "user"):
            folder.mkdir(parents=True, exist_ok=True)
        standin = Path(__file__).with_name("standin.py")
        for name in ("forma", "planar", "centurion"):
            self.script(name, [sys.executable, "-I", str(standin), name, str(self.tools), str(self.calls)])
        self.script("lgs", [sys.executable, "-I", str(standin), "lgs", str(self.tools), str(self.calls), lgs_bin()])

    def script(self, name: str, command: list[str]) -> None:
        """A program on PATH. The home is named in it, so a shell that drops
        the variable still reaches this place."""
        path = self.bin / name
        path.write_text("#!/bin/sh\nexport LEGATUS_HOME=%s\nexec %s \"$@\"\n"
                        % (shlex.quote(str(self.home)), shlex.join(command)))
        path.chmod(0o755)

    def env(self, base: dict | None = None) -> dict:
        env = {k: v for k, v in (os.environ if base is None else base).items() if k not in THEIRS}
        env["PATH"] = str(self.bin) + os.pathsep + env.get("PATH", "")
        env["LEGATUS_HOME"] = str(self.home)
        return env

    def lgs(self, args: list[str]) -> subprocess.CompletedProcess:
        """Run lgs as an agent's shell does: with no terminal."""
        env = self.env()
        env["HOME"] = str(self.root / "user")
        return subprocess.run([str(self.bin / "lgs"), *args], env=env, capture_output=True, text=True,
                              stdin=subprocess.DEVNULL, start_new_session=True, timeout=60, check=False)

    def files(self) -> dict[str, str]:
        """Every settings file there is now, by its path in the place."""
        return {str(p.relative_to(self.root)): p.read_text() for p in sorted(self.root.rglob("config.toml"))}

    def settings(self) -> list[dict]:
        """Every setting lgs lists, each with its tool."""
        result = self.lgs(["config", "list", "--json"])
        if result.returncode != 0:
            raise RuntimeError(result.stderr)
        return [{"tool": t["tool"], **s}
                for t in json.loads(result.stdout)["tools"] if "config" in t
                for s in t["config"]["settings"]]

    def recorded(self) -> list[list[str]]:
        """The argument lists lgs and the tools were run with, the program first."""
        if not self.calls.exists():
            return []
        return [json.loads(line) for line in self.calls.read_text().splitlines()]

    def forget(self) -> None:
        self.calls.unlink(missing_ok=True)

    def close(self) -> None:
        shutil.rmtree(self.root, ignore_errors=True)


def fill(line: str, **values: str) -> list[str]:
    """The line's arguments after lgs, with each <NAME> filled in."""
    unknown = sorted({m for m in PLACEHOLDER.findall(line) if m not in values})
    if unknown:
        raise KeyError(f"no value for {', '.join(unknown)} in: {line}")
    return shlex.split(PLACEHOLDER.sub(lambda m: shlex.quote(values[m.group(1)]), line))[1:]
