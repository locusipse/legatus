"""The live runner without a model: it refuses a run it was not asked for twice,
and it reads what each host prints."""

import contextlib
import io
import json
import tempfile
import unittest
from unittest import mock

from evals.settings import live, support


class Runner(unittest.TestCase):
    def refused(self, args: list[str], endpoint: str) -> str:
        said = io.StringIO()
        with mock.patch.dict("os.environ", {"OTEL_EXPORTER_OTLP_ENDPOINT": endpoint}), \
                contextlib.redirect_stderr(said), self.assertRaises(SystemExit):
            live.main(args)
        return said.getvalue()

    def test_refusals(self) -> None:
        with tempfile.TemporaryDirectory() as out:
            self.assertIn("--live", self.refused(["--host", "claude", "--out", out], "http://x"))
            self.assertIn("observed", self.refused(["--live", "--host", "claude", "--out", out], ""))
        inside = str(support.ROOT / "build")
        self.assertIn("checkout", self.refused(["--live", "--host", "claude", "--out", inside], "http://x"))

    def test_no_key_and_no_home_of_the_person_s(self) -> None:
        place = support.Place()
        self.addCleanup(place.close)
        with mock.patch.dict("os.environ", {"ANTHROPIC_API_KEY": "k", "FORMA_HOME": "/theirs"}):
            env = live.environment(place, "tag", "http://x")
        self.assertNotIn("ANTHROPIC_API_KEY", env)
        for name in ("LEGATUS_HOME", "FORMA_HOME", "PLANAR_HOME", "CENTURION_HOME"):
            self.assertTrue(env[name].startswith(str(place.root)), name)

    def test_what_each_host_prints(self) -> None:
        claude = [{"type": "assistant", "message": {"content": [
            {"type": "tool_use", "name": "Bash", "input": {"command": "lgs config list"}}]}},
            {"type": "result", "result": "done", "total_cost_usd": 0.1}]
        codex = [{"type": "item.started", "item": {"type": "command_execution",
                                                   "command": "/bin/zsh -lc 'lgs config list'"}},
                 {"type": "turn.completed", "usage": {"input_tokens": 3}}]
        for host, events in (("claude", claude), ("codex", codex)):
            with self.subTest(host=host):
                read = live.read_events(host, "\n".join(json.dumps(e) for e in events))
                self.assertEqual(read["commands"], ["lgs config list"])


if __name__ == "__main__":
    unittest.main()
