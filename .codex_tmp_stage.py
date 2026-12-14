import subprocess, sys, os

REPO = r"D:\workprj\aicoder"

def run(args, cwd=REPO):
    return subprocess.run(args, cwd=cwd, capture_output=True, text=True,
                          encoding="utf-8", errors="replace")

def split_hunks(diff_text):
    lines = diff_text.split("\n")
    hdr, hunks, cur = [], [], None
    for ln in lines:
        if ln.startswith("@@"):
            if cur is not None:
                hunks.append(cur)
            cur = [ln]
        elif cur is not None:
            cur.append(ln)
        else:
            hdr.append(ln)
    if cur is not None:
        hunks.append(cur)
    return hdr, hunks

CLEAN = [
    "AGENTS.md",
    "corelib/computeruse/intent.go",
    "corelib/computeruse/policy.go",
    "corelib/computeruse/session.go",
    "corelib/intent/computer_use_definition_test.go",
    "corelib/intent/definitions.go",
    "corelib/intent/tool_affinity.go",
    "corelib/longhorizon/tools.go",
    "docs/computer-use.md",
    "guiapp/app_yolo_model.go",
    "guiapp/computer_use_routing.go",
    "guiapp/computer_use_session.go",
    "guiapp/tools_computer_use.go",
]
NEW = [
    "corelib/accessibility/windows_list.go",
    "corelib/accessibility/windows_list_other.go",
    "corelib/computeruse/consent.go",
    "corelib/computeruse/consent_test.go",
    "corelib/computeruse/lease.go",
    "corelib/computeruse/lease_other.go",
    "corelib/computeruse/lease_test.go",
    "corelib/computeruse/lease_windows.go",
    "corelib/computeruse/script.go",
    "corelib/computeruse/script_test.go",
    "docs/computer-use-dsh-rc2.md",
    "guiapp/computer_use_consent.go",
    "guiapp/computer_use_focus_id.go",
    "guiapp/computer_use_lease.go",
    "guiapp/tools_computer_script.go",
    "guiapp/tools_computer_script_test.go",
    "guiapp/tools_computer_window_list.go",
    "guiapp/tools_computer_window_list_test.go",
]
TARGETS = {
    "guiapp/app.go": [0, 2],
    "corelib/app_config.go": [0],
}

r = run(["git", "add", "--"] + CLEAN + NEW)
print("git add clean/new:", r.returncode, r.stdout.strip(), r.stderr.strip())

patch_path = os.path.join(REPO, ".codex_tmp_patch.diff")
for path, keep in TARGETS.items():
    d = run(["git", "diff", "HEAD", "--", path]).stdout
    hdr, hunks = split_hunks(d)
    print("---", path, "total hunks:", len(hunks), "keeping:", keep)
    for i, h in enumerate(hunks):
        adds = [x for x in h[1:] if x.startswith("+")]
        dels = [x for x in h[1:] if x.startswith("-")]
        first = (adds[0] if adds else (dels[0] if dels else "")).strip()[:80]
        print("    [%d] %s | %s" % (i, h[0], first))
    lines = list(hdr)
    for i in keep:
        lines.extend(hunks[i])
    patch = "\n".join(lines)
    if not patch.endswith("\n"):
        patch += "\n"
    with open(patch_path, "w", encoding="utf-8", newline="\n") as f:
        f.write(patch)
    c = run(["git", "apply", "--cached", "--check", patch_path])
    print("   apply --check:", c.returncode, c.stderr.strip())
    if c.returncode != 0:
        sys.exit(1)
    a = run(["git", "apply", "--cached", patch_path])
    print("   apply:", a.returncode, a.stderr.strip())
    if a.returncode != 0:
        sys.exit(1)

print("--- staged stat ---")
print(run(["git", "diff", "--cached", "--stat"]).stdout)
