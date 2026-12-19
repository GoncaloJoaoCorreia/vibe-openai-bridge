import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("release.py")

CHANGELOG = """# Changelog

## [Unreleased]

### Added

- New feature

## [0.1.0] - 2026-01-01

### Added

- Initial release
"""


def git(cwd, *args):
    subprocess.run(["git", *args], cwd=cwd, check=True, capture_output=True)


class ReleaseTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        git(self.root, "init", "-q")
        git(self.root, "config", "user.email", "test@example.com")
        git(self.root, "config", "user.name", "test")
        self.commit("chore: initial")

    def tearDown(self):
        self.tmp.cleanup()

    def commit(self, subject, body=""):
        message = f"{subject}\n\n{body}" if body else subject
        git(self.root, "commit", "--allow-empty", "-q", "-m", message)

    def run_script(self, *args):
        return subprocess.run(
            ["python3", str(SCRIPT), *args],
            cwd=self.root,
            capture_output=True,
            text=True,
        )

    def version(self):
        result = self.run_script("version")
        self.assertEqual(result.returncode, 0, result.stderr)
        return result.stdout.strip()

    def test_first_release_is_0_1_0(self):
        self.assertEqual(self.version(), "0.1.0")

    def test_head_already_tagged_skips(self):
        git(self.root, "tag", "v0.1.0")
        self.assertEqual(self.version(), "")

    def test_release_commit_head_skips(self):
        git(self.root, "tag", "v0.1.0")
        self.commit("chore: release v0.2.0")
        self.assertEqual(self.version(), "")

    def test_feat_bumps_minor(self):
        git(self.root, "tag", "v0.1.0")
        self.commit("feat(server): streaming")
        self.assertEqual(self.version(), "0.2.0")

    def test_fix_bumps_patch(self):
        git(self.root, "tag", "v0.1.0")
        self.commit("fix: cancel ordering")
        self.assertEqual(self.version(), "0.1.1")

    def test_breaking_bumps_major(self):
        git(self.root, "tag", "v0.1.0")
        self.commit("feat: new api", "BREAKING CHANGE: old api removed")
        self.assertEqual(self.version(), "1.0.0")

    def test_chore_only_skips(self):
        git(self.root, "tag", "v0.1.0")
        self.commit("docs: readme")
        self.commit("ci: workflow")
        self.assertEqual(self.version(), "")

    def test_changelog_moves_unreleased_entries(self):
        (self.root / "CHANGELOG.md").write_text(CHANGELOG)
        result = self.run_script("changelog", "0.2.0")
        self.assertEqual(result.returncode, 0, result.stderr)
        text = (self.root / "CHANGELOG.md").read_text()
        self.assertIn("## [Unreleased]\n\n## [0.2.0] - ", text)
        self.assertIn("### Added\n\n- New feature", text)
        self.assertIn("## [0.1.0] - 2026-01-01", text)
        self.assertLess(text.index("## [0.2.0]"), text.index("## [0.1.0]"))

    def test_changelog_second_release_stacks(self):
        (self.root / "CHANGELOG.md").write_text(CHANGELOG)
        self.run_script("changelog", "0.2.0")
        text = (self.root / "CHANGELOG.md").read_text()
        text = text.replace("## [Unreleased]\n", "## [Unreleased]\n\n### Fixed\n\n- Bugfix\n", 1)
        (self.root / "CHANGELOG.md").write_text(text)
        self.run_script("changelog", "0.2.1")
        text = (self.root / "CHANGELOG.md").read_text()
        self.assertLess(text.index("## [0.2.1]"), text.index("## [0.2.0]"))
        self.assertIn("- Bugfix", text)


if __name__ == "__main__":
    unittest.main()
