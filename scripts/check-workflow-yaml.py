#!/usr/bin/env python3
"""Validate the repository GitHub Actions workflow files.

Why this exists (2026-12-11): a hand-written edit inserted a new step between
an existing step's `shell:` and `run:` keys. PyYAML still parsed the file (the
misplaced block silently became part of the previous step's script), but
GitHub's schema validation rejected it. Every tag pushed in that window died
in ~90 seconds with "Invalid workflow file", and because one file drives every
build, that took the whole release down - including runs pushed by other
people. This check is the gate that catches that class of mistake locally,
before a tag ever points at it.

Checks:
  * duplicate mapping keys (PyYAML silently keeps the last one)
  * every step has exactly one of `uses` / `run`
  * `needs` only references jobs that exist in the same workflow
  * job names are unique

Usage: python3 scripts/check-workflow-yaml.py [file.yml ...]
Exit code 0 = all good, 1 = problems found.
"""

import os
import re
import sys

try:
    import yaml
except ImportError:
    print("PyYAML is required: pip install pyyaml", file=sys.stderr)
    sys.exit(2)


class DupCheckLoader(yaml.SafeLoader):
    """SafeLoader that refuses duplicate mapping keys."""


def _no_duplicates(loader, node, deep=False):
    mapping = {}
    for key_node, value_node in node.value:
        key = loader.construct_object(key_node, deep=deep)
        if key in mapping:
            mark = key_node.start_mark
            raise yaml.constructor.ConstructorError(
                "while constructing a mapping", node.start_mark,
                "found duplicate key %r (line %d, column %d)"
                % (key, mark.line + 1, mark.column + 1),
                key_node.start_mark)
        mapping[key] = loader.construct_object(value_node, deep=deep)
    return mapping


DupCheckLoader.add_constructor(
    yaml.resolver.BaseResolver.DEFAULT_MAPPING_TAG, _no_duplicates)


STEP_KEYS = {
    "name", "uses", "run", "shell", "with", "env", "if", "id",
    "working-directory", "continue-on-error", "timeout-minutes",
}


def check_file(path):
    problems = []
    with open(path, encoding="utf-8") as fh:
        raw = fh.read()
    try:
        doc = yaml.load(raw, Loader=DupCheckLoader)
    except yaml.YAMLError as exc:
        return ["YAML parse error: %s" % exc]
    if not isinstance(doc, dict):
        return ["workflow root is not a mapping"]

    # PyYAML parses the bare `on:` key as the boolean True.
    jobs = doc.get("jobs")
    if not isinstance(jobs, dict):
        return ["no `jobs:` mapping found"]

    job_names = list(jobs.keys())
    seen = set()
    for name in job_names:
        if name in seen:
            problems.append("duplicate job id %r" % name)
        seen.add(name)

    for name, job in jobs.items():
        if not isinstance(job, dict):
            problems.append("job %r is not a mapping" % name)
            continue
        needs = job.get("needs")
        if isinstance(needs, str):
            needs = [needs]
        if isinstance(needs, list):
            for dep in needs:
                if dep not in jobs:
                    problems.append("job %r needs unknown job %r" % (name, dep))
        steps = job.get("steps")
        if steps is None:
            continue
        if not isinstance(steps, list):
            problems.append("job %r: `steps` is not a list" % name)
            continue
        for idx, step in enumerate(steps, start=1):
            if not isinstance(step, dict):
                problems.append("job %r step %d is not a mapping" % (name, idx))
                continue
            unknown = set(step.keys()) - STEP_KEYS
            if unknown:
                problems.append(
                    "job %r step %d (%s) has unexpected keys: %s"
                    % (name, idx, step.get("name", "<unnamed>"),
                       ", ".join(sorted(unknown))))
            has_uses = "uses" in step
            has_run = "run" in step
            if has_uses and has_run:
                problems.append(
                    "job %r step %d (%s) has BOTH `uses` and `run`"
                    % (name, idx, step.get("name", "<unnamed>")))
            elif not has_uses and not has_run:
                problems.append(
                    "job %r step %d (%s) has NEITHER `uses` NOR `run`"
                    % (name, idx, step.get("name", "<unnamed>")))

    # A `run:` block must actually have a body: `run: |` with nothing after it
    # is the shape a botched insert leaves behind.
    for m in re.finditer(r"^\s*run:\s*\|\s*$", raw, re.M):
        tail = raw[m.end():].split("\n")[1:]
        if not any(line.strip() for line in tail):
            problems.append("empty `run: |` block at line %d" % (m.start() and raw[:m.start()].count("\n") + 1))
    return problems


def main(argv):
    paths = argv[1:]
    if not paths:
        root = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), ".github", "workflows")
        paths = [os.path.join(root, n) for n in sorted(os.listdir(root)) if n.endswith((".yml", ".yaml"))]
    failed = False
    for path in paths:
        problems = check_file(path)
        try:
            rel = os.path.relpath(path)
        except ValueError:
            rel = path
        if problems:
            failed = True
            print("FAIL %s" % rel)
            for p in problems:
                print("  - %s" % p)
        else:
            print("ok   %s" % rel)
    if failed:
        print("\nworkflow validation failed")
        return 1
    print("\nall workflow files valid")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))