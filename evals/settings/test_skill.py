"""Every lgs line of the plugin parses against a built lgs, no file names a
private path, and commands stand only in fenced blocks."""

import unittest

from evals.settings import support

FORBIDDEN = ("/Users/", "/home/", ".ledger", "scripts/ledger.py")
EXIT_USAGE = 2


class LinesParse(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.place = support.Place()

    @classmethod
    def tearDownClass(cls) -> None:
        cls.place.close()

    def parse(self, line: str):
        return self.place.lgs(support.fill(line, TOOL="forma", NAME="extract.depth", VALUE="parts"))

    def test_there_are_lines(self) -> None:
        self.assertGreaterEqual(len(support.lgs_lines()), 4)

    def test_every_line_parses(self) -> None:
        for path, line in support.lgs_lines():
            with self.subTest(file=path.name, line=line):
                result = self.parse(line)
                self.assertNotEqual(result.returncode, EXIT_USAGE, result.stderr)

    def test_a_wrong_line_is_caught(self) -> None:
        for line in ("lgs config list --jsn", "lgs config get <TOOL> <NAME>", "lgs config set <TOOL> <NAME>"):
            with self.subTest(line=line):
                self.assertEqual(self.parse(line).returncode, EXIT_USAGE)

    def test_an_unknown_placeholder_is_refused(self) -> None:
        with self.assertRaises(KeyError):
            self.parse("lgs config unset <NOPE>")


class Text(unittest.TestCase):
    def test_no_private_path(self) -> None:
        for path in sorted(p for p in support.PLUGIN.rglob("*") if p.is_file() and p.name != "LICENSE"):
            for needle in FORBIDDEN:
                with self.subTest(file=path.name, needle=needle):
                    self.assertNotIn(needle, path.read_text())

    def test_lgs_is_found_by_simple_commands(self) -> None:
        """A host that allows commands one by one refuses a compound one."""
        blocks = support.fenced_blocks((support.PLUGIN / "references/cli.md").read_text())
        lines = [line for language, lines in blocks if language == "sh" for line in lines]
        self.assertEqual(lines[0], "command -v lgs")
        for line in lines:
            self.assertNotRegex(line, r"\|\||&&|;|\{ ")

    def test_commands_only_in_fenced_blocks(self) -> None:
        for path in support.instruction_files():
            inside = False
            for number, line in enumerate(path.read_text().splitlines(), 1):
                if line.lstrip().startswith("```"):
                    inside = not inside
                elif not inside:
                    with self.subTest(file=path.name, line=number):
                        self.assertFalse(line.strip().startswith("lgs "), line)


if __name__ == "__main__":
    unittest.main()
