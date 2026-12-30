import os
from pathlib import Path
import subprocess
import tempfile
import unittest


SCRIPT = Path(__file__).resolve().with_name("verify_issues.py")


class VerifyIssuesTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.repo = Path(tmp.name)
        self.env = dict(
            PATH=os.environ["PATH"], HOME=tmp.name, GIT_CONFIG_NOSYSTEM="1",
            GIT_CONFIG_GLOBAL=os.devnull, GIT_AUTHOR_NAME="Test", GIT_COMMITTER_NAME="Test",
            GIT_AUTHOR_EMAIL="test@example.invalid", GIT_COMMITTER_EMAIL="test@example.invalid",
        )
        self.git("init", "-q")
        (self.repo / "VERSION").write_text("v1.0.0\n")
        self.base = self.commit("Initial version")
        self.register(1)

    def git(self, *args):
        return subprocess.check_output(["git", *args], cwd=self.repo, env=self.env, text=True).strip()

    def commit(self, message):
        self.git("add", "-A")
        self.git("commit", "-qm", message)
        return self.git("rev-parse", "HEAD")

    def register(self, *numbers):
        entries = "".join(
            f"\n### ISS-{n:03} 事项{n}\n\n**待实现** · v1.0.0 · 2026-12-30 · 测试\n\n"
            f"**要求**　显示事项{n}。\n\n**验收条件**\n\n- [ ] 显示事项{n}。\n"
            for n in numbers
        )
        (self.repo / "issue.md").write_text("# 问题清单\n\n## 下一版本\n" + entries, encoding="utf-8")

    def verify(self, expected, **variables):
        result = subprocess.run(
            ["python3", str(SCRIPT)], cwd=self.repo, env={**self.env, **variables},
            capture_output=True, text=True,
        )
        self.assertEqual(result.returncode == 0, expected, result.stdout + result.stderr)

    def archive_first(self):
        archive = self.repo / "docs/issues.md"
        archive.parent.mkdir()
        self.register()
        archive.write_text(
            "# 归档\n\n### ISS-001 事项1\n\n**已完成**\n\n**验收条件**\n\n- [x] 显示事项1。\n",
            encoding="utf-8",
        )
        return archive

    def test_migrate_legacy_registry_and_archive_last_issue(self):
        self.commit("Register first issue")
        root = self.repo / "issue.md"
        root.write_text(root.read_text().replace("待实现", "已完成").replace("[ ]", "[x]"))
        self.commit("Complete first issue in legacy registry")
        archive = self.archive_first()
        self.verify(True)
        self.commit("Move to archive")
        archive.write_text(archive.read_text().replace("已完成", "已发布 v1.1.0"))
        self.verify(True)
        self.commit("Record release")
        self.verify(True, ISSUE_BASE=self.base, ISSUE_HEAD="HEAD")
        root.unlink()
        self.verify(False)

    def test_duplicate_and_lost_archive_entries(self):
        self.commit("Register first issue")
        archive = self.archive_first()
        base = self.commit("Archive first issue")
        self.register(1)
        self.verify(False)
        self.register(2)
        archive.write_text("# 归档\n")
        self.verify(False)
        self.verify(False, ISSUE_BASE=base, ISSUE_HEAD=self.commit("Lose first issue"))

    def test_archive_requires_previous_registration(self):
        base = self.commit("Register first issue")
        archive = self.archive_first()
        archive.write_text(archive.read_text().replace("ISS-001", "ISS-002"))
        self.register(1)
        self.verify(False)
        self.verify(False, ISSUE_BASE=base, ISSUE_HEAD=self.commit("Invent closed issue"))

    def test_only_completed_issues_move_to_archive(self):
        self.commit("Register first issue")
        archive = self.archive_first()
        done = archive.read_text().replace("已完成", "待发布")
        archive.write_text(done)
        self.verify(True)
        archive.write_text(done + "- [ ] 仍有未解决问题。\n")
        self.verify(False)
        archive.write_text(done.replace("待发布", "处理中"))
        self.verify(False)
        archive.write_text(done)
        self.register(2)
        root = self.repo / "issue.md"
        root.write_text(root.read_text().replace("[ ]", "[x]"))
        self.verify(False)

    def split_registry(self):
        self.register(1, 2, 9)
        self.commit("Register three issues")
        archive = self.archive_first()
        self.register(2, 9)
        self.commit("Archive first issue")
        return self.repo / "issue.md", archive

    def test_renumber_tracks_each_mapping_and_future_references(self):
        root, _ = self.split_registry()
        root.write_text(root.read_text().replace("ISS-002", "ISS-101").replace("ISS-009", "ISS-102"))
        self.verify(True)
        msg = "Resolve collisions\n\nIssue-Renumber: ISS-002 -> ISS-101"
        self.verify(False, ISSUE_BASE=self.base, ISSUE_HEAD=self.commit(msg))
        self.git("commit", "--amend", "-qm", msg + "\nIssue-Renumber: ISS-009 -> ISS-102")
        (self.repo / "app.py").touch()
        self.verify(False, ISSUES="ISS-002")
        self.verify(True, ISSUE_BASE=self.base, ISSUE_HEAD=self.commit("Implement ISS-101 ISS-102"))

    def test_renumber_permits_only_new_heading_numbers(self):
        root, archive = self.split_registry()
        original = root.read_text()
        moved = original.replace("ISS-002", "ISS-101")
        for invalid in (
            moved.replace("事项2", "修改内容"), moved.replace("\n", "\r\n"),
            moved.replace("ISS-009", "ISS-002"), moved.replace("ISS-101", "ISS-003"),
            moved.split("### ISS-009")[0],
        ):
            root.write_text(invalid)
            self.verify(False)
        root.write_text(moved)
        (self.repo / "app.py").touch()
        self.verify(False, ISSUES="ISS-002")
        (self.repo / "app.py").unlink()
        archive.write_text(archive.read_text() + "\n")
        self.verify(False)
        msg = "Change both files\n\nIssue-Renumber: ISS-002 -> ISS-101"
        self.verify(False, ISSUE_BASE=self.base, ISSUE_HEAD=self.commit(msg))

    def test_renumber_cannot_hide_merge_loss(self):
        root, _ = self.split_registry()
        branch = self.git("branch", "--show-current")
        self.git("switch", "-qc", "batch")
        self.git("commit", "--allow-empty", "-qm", "Batch")
        self.git("switch", "-q", branch)
        self.git("merge", "--no-ff", "-qm", "Merge batch", "batch")
        root.write_text(root.read_text().replace("ISS-002", "ISS-101"))
        self.git("commit", "-qa", "--amend", "-m", "Merge batch\n\nIssue-Renumber: ISS-002 -> ISS-101")
        self.verify(False, ISSUE_BASE=self.base, ISSUE_HEAD="HEAD")

    def test_registration_and_history(self):
        self.verify(True)
        self.verify(True, ISSUE_BASE=self.base, ISSUE_HEAD=self.commit("Register first issue"))
        self.register(1, 2)
        self.commit("Register second issue")
        self.register(1, 2, 2)
        self.verify(False)
        self.register(1)
        self.verify(False)

    def test_untracked_work_and_multiple_references(self):
        self.register(1, 2)
        self.commit("Register issues")
        (self.repo / "app.py").touch()
        self.verify(False)
        self.verify(False, ISSUES="ISS-001 ISS-999")
        self.verify(True, ISSUES="ISS-001 ISS-002")
        head = self.commit("Implement ISS-001\n\nAlso covers ISS-002")
        self.verify(True, ISSUE_BASE=self.base, ISSUE_HEAD=head)
        (self.repo / "app.py").write_text("pass\n")
        self.verify(False, ISSUE_BASE=head, ISSUE_HEAD=self.commit("ISS-001 and ISS-999"))

    def test_registration_must_precede_implementation(self):
        base = self.commit("Register first issue")
        self.register(1, 2)
        (self.repo / "app.py").touch()
        self.verify(False, ISSUES="ISS-002")
        self.verify(False, ISSUE_BASE=base, ISSUE_HEAD=self.commit("Implement ISS-002"))

    def test_acceptance_criteria_required(self):
        registry = self.repo / "issue.md"
        registry.write_text(registry.read_text().split("- [ ]")[0])
        self.verify(False)

    def test_merge_keeps_both_registries(self):
        base = self.commit("Register first issue")
        branch = self.git("branch", "--show-current")
        self.git("switch", "-qc", "batch")
        self.register(1, 2)
        self.commit("Register second issue")
        self.git("switch", "-q", branch)
        self.git("merge", "--no-ff", "-qm", "Merge batch", "batch")
        self.verify(True, ISSUE_BASE=base, ISSUE_HEAD="HEAD")
        (self.repo / "app.py").touch()
        self.git("add", "app.py")
        self.git("commit", "--amend", "--no-edit", "-q")
        self.verify(False, ISSUE_BASE=base, ISSUE_HEAD="HEAD")
        self.git("commit", "--amend", "-qm", "Merge batch ISS-002")
        self.verify(True, ISSUE_BASE=base, ISSUE_HEAD="HEAD")
        self.register(1)
        self.git("commit", "-qa", "--amend", "--no-edit")
        self.verify(False, ISSUE_BASE=base, ISSUE_HEAD="HEAD")

    def test_missing_reference_in_middle_of_range(self):
        self.commit("Register first issue")
        app = self.repo / "app.py"
        app.touch()
        self.commit("Missing reference")
        app.write_text("pass\n")
        head = self.commit("Finish ISS-001")
        self.verify(False, ISSUE_BASE=self.base, ISSUE_HEAD=head)

    def test_release_only_exempts_metadata(self):
        base = self.commit("Register first issue")
        (self.repo / "VERSION").write_text("v1.0.1\n")
        self.verify(True, ISSUE_BASE=base, ISSUE_HEAD=self.commit("Release v1.0.1"))
        (self.repo / "app.py").touch()
        self.git("add", "app.py")
        self.git("commit", "--amend", "--no-edit", "-q")
        self.verify(False, ISSUE_BASE=base, ISSUE_HEAD=self.git("rev-parse", "HEAD"))


if __name__ == "__main__":
    unittest.main()
