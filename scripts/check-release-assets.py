#!/usr/bin/env python3
"""Check that every repository path the release workflow reads is really in
the tree.

History: b51954d00 ("clean up the build script directory") deleted
build/linux/, build/darwin/ and build/scripts_{x64,arm64,universal}/ in one
sweep. The release workflow kept reading those paths, so the release died
late and in a confusing way:

  * build/linux/AppRun.sh missing -> every AppImage job failed
  * build/darwin/entitlements.plist missing -> codesign failed
  * build/scripts_*/preinstall missing -> "Create PKGs" failed

Restoring the files fixed those three, but nothing stopped the fourth
deletion. This check walks the workflow files, collects every build/ path
literal, and fails when a path is neither in the tree nor produced by the
workflow itself.
"""
import os
import re
import subprocess
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

WORKFLOWS = [
    ".github/workflows/main.yml",
    ".github/workflows/frontend.yml",
    ".github/workflows/mobilebot.yml",
]

# Paths the workflow creates itself while it runs. They are outputs, not
# sources: the checkout never has them and must not be expected to.
GENERATED = [
    re.compile(r"^build/bin(/|$)"),
    re.compile(r"^build/package(/|$)"),
    re.compile(r"^build/pkg_root_"),
    re.compile(r"^build/maclawsrv_pkg_root_"),
    re.compile(r"^build/maclawsrv_pkg_scripts_"),
    re.compile(r"^build/datasrv_pkg_root_"),
    re.compile(r"^build/tp_pkg_root(/|$)"),
    re.compile(r"^build/tp_pkg_scripts(/|$)"),
    re.compile(r"^build/tp_iconset"),
    re.compile(r"^build/linux/AppDir_"),
    re.compile(r"^build/.*\.iconset$"),
    re.compile(r"^build/(AppIcon|iconfile)\.icns$"),
    re.compile(r"^build/appicon\.png$"),          # staged by "Stage app icon"
    re.compile(r"^build/windows/.*\.tmp$"),       # written by the nsis step
]

# Files the release needs, checked by name so a rename cannot slip through.
REQUIRED = [
    "build/linux/README.md",
    "build/linux/package_appimage.sh",
    "build/linux/AppRun.sh",
    "build/linux/smoke_gui.sh",
    "build/darwin/entitlements.plist",
    "build/scripts/install-companion-browser.sh",
    "build/scripts_x64/preinstall",
    "build/scripts_x64/postinstall",
    "build/scripts_x64/install-companion-browser.sh",
    "build/scripts_arm64/preinstall",
    "build/scripts_arm64/postinstall",
    "build/scripts_arm64/install-companion-browser.sh",
    "build/scripts_universal/preinstall",
    "build/scripts_universal/postinstall",
    "build/scripts_universal/install-companion-browser.sh",
    "guiapp/build/appicon.png",
]

PATH_RE = re.compile(r"(?<![\w./-])(build/[A-Za-z0-9_./-]+)")


def git(*args):
    return subprocess.run(
        ["git", "-C", ROOT] + list(args),
        capture_output=True, text=True, encoding="utf-8",
    ).stdout


def tree_paths():
    out = git("ls-tree", "-r", "--name-only", "HEAD")
    return set(out.splitlines())


def is_generated(path):
    return any(rx.search(path) for rx in GENERATED)


def main():
    tree = tree_paths()
    problems = []

    for wf in WORKFLOWS:
        full = os.path.join(ROOT, wf)
        if not os.path.isfile(full):
            continue
        with open(full, encoding="utf-8") as fh:
            lines = fh.read().splitlines()
        for line in lines:
            # A comment mentions paths ("build/scripts_*/") that are not read
            # by the workflow. Only real instructions count.
            if line.lstrip().startswith("#"):
                continue
            for raw in PATH_RE.findall(line):
                path = raw.rstrip("/")
                if path.endswith("*"):
                    continue
                if path in tree:
                    continue
                if any(t.startswith(path + "/") for t in tree):
                    continue
                if is_generated(path):
                    continue
                problems.append((wf, path))

    for path in REQUIRED:
        if path not in tree:
            problems.append(("required", path))

    seen = set()
    for wf, path in problems:
        key = (wf, path)
        if key in seen:
            continue
        seen.add(key)
        print("::error::release asset missing from the checkout: %s (referenced by %s)" % (path, wf))

    if seen:
        print("FAILED: %d release asset(s) are not in the tree" % len(seen))
        return 1
    print("ok: every release asset the workflows read is in the tree")
    return 0


if __name__ == "__main__":
    sys.exit(main())
