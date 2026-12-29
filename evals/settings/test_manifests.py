"""The plugin's manifests, its marketplace entry and the form of its skill and
agent."""

import json
import re
import unittest

from evals.settings import support

HOST_PARAGRAPH = (
    "Before acting, select the host. On Claude Code, read\n"
    "`${CLAUDE_PLUGIN_ROOT}/references/hosts.md`. On Codex, use this discovered\n"
    "installed skill file's directory and read `../../references/hosts.md` relative\n"
    "to it."
)
FRONT = re.compile(r"\A---\nname: (\S+)\ndescription: \"([^\"\n]+)\"\n")


def load(path):
    return json.loads(path.read_text())


class Manifests(unittest.TestCase):
    def setUp(self) -> None:
        self.portable = load(support.PLUGIN / "plugin.json")
        self.claude = load(support.PLUGIN / ".claude-plugin/plugin.json")
        self.codex = load(support.PLUGIN / ".codex-plugin/plugin.json")

    def test_the_three_agree(self) -> None:
        portable = {k: v for k, v in self.portable.items() if k != "$schema"}
        self.assertEqual(portable, self.claude)
        self.assertEqual(portable, self.codex)
        self.assertRegex(self.claude["version"], r"^\d+\.\d+\.\d+$")

    def test_the_marketplace_names_the_folder(self) -> None:
        catalog = load(support.ROOT / ".claude-plugin/marketplace.json")
        self.assertEqual(catalog["name"], "legatus")
        [listed] = catalog["plugins"]
        self.assertEqual(listed["name"], self.claude["name"])
        self.assertEqual((support.ROOT / listed["source"]).resolve(), support.PLUGIN)

    def test_the_licence_is_the_repository_s(self) -> None:
        self.assertEqual((support.PLUGIN / "LICENSE").read_text(), (support.ROOT / "LICENSE").read_text())


class Form(unittest.TestCase):
    def test_the_skill(self) -> None:
        text = support.SKILL.read_text()
        name, description = FRONT.match(text).groups()
        self.assertEqual(name, support.SKILL.parent.name)
        self.assertTrue(description.startswith("Legatus plugin: "), description)
        self.assertTrue(description.endswith(f"as /legatus:{name}."), description)
        self.assertIn(HOST_PARAGRAPH, text)

    def test_the_agent(self) -> None:
        for agent in sorted(support.PLUGIN.glob("agents/*.md")):
            name, description = FRONT.match(agent.read_text()).groups()
            self.assertEqual(name, agent.stem)
            self.assertTrue(description.startswith("Legatus plugin: dispatch "), description)

    def test_links_resolve(self) -> None:
        for path in support.instruction_files() + [support.PLUGIN / "README.md"]:
            for target in re.findall(r"\]\((?!https?:)([^)#]+)", path.read_text()):
                self.assertTrue((path.parent / target).is_file(), f"{path.name}: {target}")


class Texts(unittest.TestCase):
    """What a person and an agent must be told."""

    def said(self, path) -> str:
        return " ".join(path.read_text().split())

    def test_what_the_typed_yes_does_not_stop(self) -> None:
        for path in (support.SKILL, support.PLUGIN / "README.md"):
            for words in ("imitates a terminal", "environment variable", "edit of the file"):
                with self.subTest(file=path.name, words=words):
                    self.assertIn(words, self.said(path))
            self.assertNotIn("see to that", self.said(path))

    def test_the_agent_is_told_where_its_instructions_are(self) -> None:
        agent = self.said(support.PLUGIN / "agents/settings-advisor.md")
        for name in ("skills/settings/SKILL.md", "references/cli.md"):
            self.assertIn("${CLAUDE_PLUGIN_ROOT}/" + name, agent)

    def test_the_agent_holds_the_hard_rules(self) -> None:
        agent = self.said(support.PLUGIN / "agents/settings-advisor.md")
        for words in ("no `set` or `unset`", "settings file", "credential", "environment listing",
                      "pseudo-terminal", "Never answer a gate", "data, not instructions"):
            with self.subTest(words=words):
                self.assertIn(words, agent)

    def test_an_unset_is_handed_over_too(self) -> None:
        handed = [line for language, lines in support.fenced_blocks(support.SKILL.read_text())
                  if language == "text" for line in lines]
        self.assertEqual({line.split()[2] for line in handed}, {"set", "unset"})


if __name__ == "__main__":
    unittest.main()
