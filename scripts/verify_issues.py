"""Check open issues and their archive against HEAD or each incoming commit."""

from functools import lru_cache
import os
from pathlib import Path
import re
import subprocess
import sys


OPEN = "issue.md"
ARCHIVE = "docs/issues.md"
REGISTRIES = {OPEN, ARCHIVE}


def git(*args):
    return subprocess.check_output(["git", *args], text=True)


def entries(path, text, split):
    ids = set()
    for section in re.split(r"^### ", text, flags=re.M)[1:]:
        title, _, body = section.partition("\n")
        match = re.fullmatch(r"(ISS-(?:[0-9]{3}|[1-9][0-9]{3,}))[ \t]+\S.*", title)
        if not match or match[1] == "ISS-000":
            raise ValueError(f"{path} 三级标题须为「### ISS-001 标题」格式")
        number = match[1]
        if number in ids:
            raise ValueError(f"{path} 编号重复 {number}")
        criteria = body.partition("**验收条件**")[2]
        marks = re.findall(r"^[ \t]*- \[([ xX])\] \S", criteria, re.M)
        if not marks:
            raise ValueError(f"{number} 缺少可勾选的验收条件")
        closed = re.match(r"\*\*(?:已完成|待发布|已发布)(?: [^*\n]+)?\*\*", body.lstrip())
        if path == ARCHIVE and (not closed or " " in marks):
            raise ValueError(f"{number} 归档前须标明完成状态并通过全部验收条件")
        if split and path == OPEN and (closed or " " not in marks):
            raise ValueError(f"{number} 已解决的事项请移至 {ARCHIVE}")
        ids.add(number)
    return ids


def registry(files):
    if OPEN not in files or "## 下一版本" not in files[OPEN].splitlines():
        raise ValueError("请保留 issue.md 的「下一版本」章节")
    # Earlier revisions kept open and resolved issues in the same file.
    result = {path: entries(path, text, ARCHIVE in files) for path, text in files.items()}
    duplicates = result[OPEN] & result.get(ARCHIVE, set())
    if duplicates:
        raise ValueError("清单与归档编号重复 " + ", ".join(sorted(duplicates)))
    return result


@lru_cache(maxsize=128)
def registered(ref):
    # The parent of the initial registry commit has no issue.md.
    paths = git("ls-tree", "--name-only", ref, "--", *REGISTRIES).splitlines()
    return registry({p: git("show", f"{ref}:{p}") for p in paths}) if paths else {}


def check(parents, current, implementation, references):
    if not current:
        raise ValueError("缺少 issue.md")
    if ARCHIVE not in current and any(ARCHIVE in parent for parent in parents):
        raise ValueError(f"请保留 {ARCHIVE}")
    previous = set().union(*(ids for parent in parents for ids in parent.values()))
    missing = previous - set().union(*current.values())
    if missing:
        raise ValueError("请保留登记编号 " + ", ".join(sorted(missing)))
    unregistered = current.get(ARCHIVE, set()) - previous
    if unregistered:
        raise ValueError("新编号须先在 issue.md 登记 " + ", ".join(sorted(unregistered)))
    if implementation and not references:
        raise ValueError("请在实施提交中注明 ISS 编号，本地用 make verify-issues ISSUES='ISS-001'")
    if references - previous:
        raise ValueError("请先单独登记 " + ", ".join(sorted(references - previous)))


def check_worktree():
    paths = git("diff", "--no-renames", "--name-only", "-z", "HEAD", "--")
    paths += git("ls-files", "--others", "--exclude-standard", "-z")
    work = set(paths.split("\0")) - {""} - REGISTRIES
    current = registry({p: Path(p).read_text(encoding="utf-8") for p in REGISTRIES if Path(p).exists()})
    check([registered("HEAD")], current, bool(work), set(os.getenv("ISSUES", "").split()))


# Note: 实施提交的编号须先登记 — 见 .agents/notes/implemented/process/2026-12-30-local-development.md
def check_commit(commit):
    parents = git("show", "-s", "--format=%P", commit).split()
    previous = [registered(parent) for parent in parents]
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
    implementation = bool(files - REGISTRIES) and not release
    references = set(re.findall(r"\bISS-[0-9]+\b", message, re.ASCII)) if implementation else set()
    check(previous, current, implementation, references)


def main():
    base = os.getenv("ISSUE_BASE")
    if not base:
        check_worktree()
        print("ok: 已核对问题清单、归档和本地改动")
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
