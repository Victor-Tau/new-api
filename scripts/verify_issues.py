"""Check issue.md against HEAD locally, or each incoming commit in CI."""

from functools import lru_cache
import os
from pathlib import Path
import re
import subprocess
import sys


def git(*args):
    return subprocess.check_output(["git", *args], text=True)


def entries(text):
    ids = set()
    for section in re.split(r"^### ", text, flags=re.M)[1:]:
        title, _, body = section.partition("\n")
        match = re.fullmatch(r"(ISS-(?:[0-9]{3}|[1-9][0-9]{3,}))[ \t]+\S.*", title)
        if not match or match[1] == "ISS-000":
            raise ValueError("issue.md 三级标题须为「### ISS-001 标题」格式")
        number = match[1]
        if number in ids:
            raise ValueError(f"issue.md 编号重复 {number}")
        criteria = body.partition("**验收条件**")[2]
        if not re.search(r"^- \[[ xX]\] \S", criteria, re.M):
            raise ValueError(f"{number} 缺少可勾选的验收条件")
        ids.add(number)
    if not ids:
        raise ValueError("issue.md 为空或缺少登记条目")
    return ids


@lru_cache(maxsize=128)
def registered(ref):
    # The parent of the initial registry commit has no issue.md.
    if not git("ls-tree", ref, "--", "issue.md"):
        return set()
    return entries(git("show", f"{ref}:issue.md"))


def check(previous, current, implementation, references):
    if not current:
        raise ValueError("缺少 issue.md")
    if previous - current:
        raise ValueError("请保留登记编号 " + ", ".join(sorted(previous - current)))
    if implementation and not references:
        raise ValueError("请在实施提交中注明 ISS 编号，本地用 make verify-issues ISSUES='ISS-001'")
    if references - previous:
        raise ValueError("请先单独登记 " + ", ".join(sorted(references - previous)))


def check_worktree():
    paths = git("diff", "--no-renames", "--name-only", "-z", "HEAD", "--")
    paths += git("ls-files", "--others", "--exclude-standard", "-z")
    work = set(paths.split("\0")) - {"", "issue.md"}
    current = entries(Path("issue.md").read_text(encoding="utf-8"))
    check(registered("HEAD"), current, bool(work), set(os.getenv("ISSUES", "").split()))


# Note: 实施提交的编号须先登记 — 见 .agents/notes/implemented/process/2026-12-30-local-development.md
def check_commit(commit):
    parents = git("show", "-s", "--format=%P", commit).split()
    previous = set().union(*(registered(parent) for parent in parents))
    current = registered(commit)
    # Check manual changes introduced at merge time, not the two branches again.
    mode = "--remerge-diff" if len(parents) == 2 else "-c"
    paths = git("show", "--format=", mode, "--no-renames", "--name-only", "-z", commit)
    files = set(paths.split("\0")) - {""}
    message = git("show", "-s", "--format=%B", commit).strip()
    # scripts/publish writes only version metadata and the changelog.
    release = (
        files <= {"VERSION", "release/version.json", "CHANGELOG.md"}
        and re.fullmatch(r"Release v[0-9]+\.[0-9]+\.[0-9]+(?:-(?:alpha|beta|rc)\.[0-9]+)?", message)
        and message == "Release " + git("show", f"{commit}:VERSION").strip()
    )
    implementation = bool(files - {"issue.md"}) and not release
    references = set(re.findall(r"\bISS-[0-9]+\b", message, re.ASCII)) if implementation else set()
    check(previous, current, implementation, references)


def main():
    base = os.getenv("ISSUE_BASE")
    if not base:
        check_worktree()
        print("ok: issue.md 与本地改动已核对")
        return
    head = os.getenv("ISSUE_HEAD") or "HEAD"
    span = f"{base}..{head}" if base.strip("0") else f"{head}^!"
    commits = git("rev-list", "--reverse", span, "--").splitlines()
    for commit in commits:
        try:
            check_commit(commit)
        except ValueError as error:
            raise ValueError(f"{commit[:10]} {error}") from error
    print(f"ok: 已核对 {len(commits)} 个提交的登记记录")


if __name__ == "__main__":
    try:
        main()
    except (ValueError, FileNotFoundError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
