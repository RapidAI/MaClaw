# -*- coding: utf-8 -*-
"""Embed a corpus with the production encoder, in parallel shards.

The encoder is the production Go embedder (same GGUF, same pooling, same
prompt recipe, same L2 normalisation as the runtime), so the vectors the
head is trained on are the vectors the runtime will see.

One dumper process is one reader of the model file and one worker. The
model is small (0.6B, Q8_0) and the text is short, so a single process
leaves most of the machine idle. Splitting the corpus and running one
process per shard is the cheapest way to shorten the wall clock - and
the shards do not change the numbers: each text is embedded on its own,
so the result does not depend on which shard it landed in.

WHY THERE IS A MANIFEST AND A RUNNING-INSTANCE GUARD

A stale output file is silent data corruption. The trainer pairs vectors
with texts by id, so an output that belongs to an older corpus trains on
mismatched pairs and nothing complains. That is what happened here: the
corpus was replaced by a longer one, the "output already exists" rule
skipped the re-embed, and 1496 of 23470 rows (6.37%) ended up with an id
that did not match their text - found only after a full training round.

So an existing output is reused only when it PROVES it belongs to the
current input. The sidecar manifest (<out>.meta.json) records the input
path, the input row count, the sha256 of the input bytes, the output row
count, the model, the role and the tool version. On a later run the
output is skipped only when the manifest hash matches the current input
AND the output still verifies against the input ids (same row count,
same id set, no duplicates). A missing manifest, a hash mismatch or a
failed check means recompute, loudly.

Overwriting a script while it is running makes the interpreter resume
reading the file at a stale byte offset, and the script corrupts itself
mid-run. The rule is to never overwrite a running script and always edit
into a fresh filename; the guard below enforces the other half of it - a
second copy of this script refuses to start while one is still running.
"""

import argparse
import hashlib
import json
import os
import subprocess
import sys
import time

TOOL_NAME = "embed_parallel.py"
TOOL_VERSION = "2"
META_SUFFIX = ".meta.json"
GUARD_EXIT = 3

# processes that merely LOOK at the command line (a grep in another
# terminal is not a running copy of this script)
VIEWERS = ("grep", "egrep", "fgrep", "rg", "ripgrep", "awk", "gawk", "mawk",
           "sed", "ps", "tail", "head", "cat", "less", "more", "vim", "vi",
           "nano", "emacs", "jq", "xxd", "od")


def read_lines(path):
    with open(path, "r", encoding="utf-8") as f:
        return [l for l in (x.strip() for x in f) if l]


def sha256_file(path):
    """sha256 of the input bytes, read in chunks so a big corpus is fine."""
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def row_id(line, where):
    try:
        rec = json.loads(line)
    except ValueError as exc:
        raise SystemExit("bad json in %s: %s" % (where, exc))
    rid = rec.get("id")
    if rid is None:
        raise SystemExit("row without an id in %s" % where)
    return rid


def manifest_path(out_path):
    return out_path + META_SUFFIX


def verify_output(out_path, in_ids):
    """Check an output against the input ids.

    Only ids and counts are kept in memory - the vectors stay on disk, so
    this is safe on a corpus of any size. Returns (ok, reason, rows).
    """
    want = set(in_ids)
    if len(want) != len(in_ids):
        return False, "the input has duplicate ids", 0
    seen = set()
    rows = 0
    try:
        with open(out_path, "r", encoding="utf-8") as f:
            for line in f:
                line = line.strip()
                if not line:
                    continue
                try:
                    rec = json.loads(line)
                except ValueError as exc:
                    return False, "output row %d is not json: %s" % (rows + 1, exc), rows
                if "id" not in rec or "vec" not in rec:
                    return False, "output row %d has no id/vec" % (rows + 1), rows
                seen.add(rec["id"])
                rows += 1
    except OSError as exc:
        return False, "cannot read the output: %s" % exc, rows
    if rows != len(seen):
        return False, "the output has duplicate ids", rows
    if rows != len(want):
        return False, "the output has %d rows, the input has %d" % (rows, len(want)), rows
    missing = want - seen
    extra = seen - want
    if missing or extra:
        sample = sorted(missing)[:3] + sorted(extra)[:3]
        return False, "the output ids are not the input ids (e.g. %s)" % ", ".join(str(s) for s in sample), rows
    return True, "", rows


def load_manifest(out_path):
    try:
        with open(manifest_path(out_path), "r", encoding="utf-8") as f:
            meta = json.load(f)
    except (OSError, ValueError):
        return None
    return meta if isinstance(meta, dict) else None


def write_manifest(out_path, inp_path, in_rows, in_hash, out_rows, model, role, shards, batch):
    meta = {
        "tool": TOOL_NAME,
        "tool_version": TOOL_VERSION,
        "input": os.path.abspath(inp_path),
        "input_rows": in_rows,
        "input_sha256": in_hash,
        "output": os.path.abspath(out_path),
        "output_rows": out_rows,
        "model": os.path.abspath(model),
        "role": role,
        "shards": shards,
        "batch": batch,
        "created_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
    }
    try:
        st = os.stat(model)
        meta["model_size"] = st.st_size
        meta["model_mtime"] = st.st_mtime
    except OSError:
        pass
    with open(manifest_path(out_path), "w", encoding="utf-8") as f:
        json.dump(meta, f, ensure_ascii=False, indent=2, sort_keys=True)
        f.write("\n")
    return meta


def reuse_blocker(meta, in_hash, in_rows, model, role):
    """Why the existing output may NOT be reused ("" = it may be reused)."""
    if meta is None:
        return "there is no manifest next to the output"
    if meta.get("input_sha256") != in_hash:
        return ("the manifest input hash %s does not match the current input %s"
                % (meta.get("input_sha256"), in_hash))
    if meta.get("input_rows") != in_rows:
        return ("the manifest row count %s does not match the current input (%d)"
                % (meta.get("input_rows"), in_rows))
    if meta.get("role") != role:
        return "the manifest role %r does not match %r" % (meta.get("role"), role)
    if os.path.normcase(str(meta.get("model") or "")) != os.path.normcase(os.path.abspath(model)):
        return "the manifest model %r does not match %r" % (meta.get("model"), model)
    try:
        st = os.stat(model)
    except OSError:
        return ""
    if meta.get("model_size") is not None and meta.get("model_size") != st.st_size:
        return "the model file changed since the manifest was written"
    if meta.get("model_mtime") is not None and abs(float(meta["model_mtime"]) - st.st_mtime) > 1e-6:
        return "the model file changed since the manifest was written"
    return ""


def _windows_processes():
    """(pid, ppid, name, command line) of every process, via CIM."""
    script = ("[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; "
              "Get-CimInstance Win32_Process | "
              "Select-Object ProcessId,ParentProcessId,Name,CommandLine | "
              "ConvertTo-Json -Compress")
    for exe in ("powershell", "pwsh"):
        try:
            proc = subprocess.run([exe, "-NoProfile", "-NonInteractive", "-Command", script],
                                  capture_output=True, encoding="utf-8", errors="replace",
                                  timeout=180)
        except (OSError, subprocess.SubprocessError):
            continue
        if proc.returncode != 0 or not proc.stdout or not proc.stdout.strip():
            continue
        try:
            data = json.loads(proc.stdout)
        except ValueError:
            continue
        if isinstance(data, dict):
            data = [data]
        rows = []
        for rec in data:
            try:
                pid = int(rec.get("ProcessId"))
                ppid = int(rec.get("ParentProcessId"))
            except (TypeError, ValueError):
                continue
            rows.append((pid, ppid, str(rec.get("Name") or ""), str(rec.get("CommandLine") or "")))
        if rows:
            return rows
    return None


def _posix_processes():
    """(pid, ppid, name, command line) of every process, via ps."""
    try:
        proc = subprocess.run(["ps", "-eo", "pid=,ppid=,args="],
                              capture_output=True, encoding="utf-8", errors="replace",
                              timeout=60)
    except (OSError, subprocess.SubprocessError):
        return None
    if proc.returncode != 0:
        return None
    rows = []
    for line in proc.stdout.splitlines():
        parts = line.strip().split(None, 2)
        if len(parts) < 3:
            continue
        try:
            pid = int(parts[0])
            ppid = int(parts[1])
        except ValueError:
            continue
        rows.append((pid, ppid, "", parts[2]))
    return rows


def _cmd_name(cmdline):
    token = cmdline.strip().split(" ", 1)[0]
    return os.path.basename(token).lower()


def concurrent_instances(script_path):
    """Pids of other copies of THIS script that are running right now.

    Returns None when the process list cannot be read - the caller then
    runs without the guard rather than refusing to work at all.
    """
    rows = _windows_processes() if os.name == "nt" else _posix_processes()
    if not rows:
        return None
    me = os.getpid()
    pmap = dict((r[0], r[1]) for r in rows)
    ancestors = set()
    p = pmap.get(me, 0)
    while p and p not in ancestors:
        ancestors.add(p)
        p = pmap.get(p, 0)
    descendants = set()
    changed = True
    while changed:
        changed = False
        for pid, ppid, _, _ in rows:
            if pid not in descendants and (ppid == me or ppid in descendants):
                descendants.add(pid)
                changed = True
    target = os.path.basename(script_path).lower()
    full = os.path.normcase(os.path.abspath(script_path)).lower()
    hits = []
    for pid, ppid, name, cmdline in rows:
        if pid == me or not cmdline:
            continue
        if pid in ancestors or pid in descendants:
            continue
        if os.name == "nt" and not name.lower().startswith("python"):
            continue
        low = cmdline.lower()
        if target not in low and full not in low:
            continue
        if _cmd_name(cmdline) in VIEWERS:
            continue
        hits.append(pid)
    return hits


def main():
    ap = argparse.ArgumentParser(
        description="Embed a JSONL corpus with the production encoder, in parallel shards.")
    ap.add_argument("--exe", required=True)
    ap.add_argument("--model", required=True)
    ap.add_argument("--in", dest="inp", required=True)
    ap.add_argument("--out", dest="out", required=True)
    ap.add_argument("--role", default="classification")
    ap.add_argument("--batch", type=int, default=8)
    ap.add_argument("--shards", type=int, default=4)
    ap.add_argument("--tmp", default=None)
    ap.add_argument("--force", action="store_true",
                    help="recompute even when the existing output verifies")
    args = ap.parse_args()

    # never run next to another copy of this script: a half rewritten file
    # must not be executed twice at once
    script = os.path.abspath(__file__)
    others = concurrent_instances(script)
    if others:
        print("refusing to run: %s is already running (pid %s)"
              % (script, ", ".join(str(p) for p in others)), file=sys.stderr)
        print("wait for that instance to finish; never overwrite a running script - "
              "edit into a fresh filename", file=sys.stderr)
        return GUARD_EXIT

    lines = read_lines(args.inp)
    if not lines:
        print("nothing to embed:", args.inp, file=sys.stderr)
        return 1
    in_ids = [row_id(l, args.inp) for l in lines]
    in_rows = len(in_ids)
    in_hash = sha256_file(args.inp)

    if os.path.exists(args.out):
        if args.force:
            print("recomputing (--force): %s" % args.out, file=sys.stderr)
        else:
            meta = load_manifest(args.out)
            why = reuse_blocker(meta, in_hash, in_rows, args.model, args.role)
            if not why:
                ok, reason, _ = verify_output(args.out, in_ids)
                if ok:
                    print("output verified against the current input, skipping: %s"
                          % args.out, file=sys.stderr)
                    return 0
                why = reason
            print("stale output, recomputing: %s (%s)" % (args.out, why), file=sys.stderr)

    tmp = args.tmp or (args.out + ".shards")
    os.makedirs(tmp, exist_ok=True)
    n = args.shards
    size = (len(lines) + n - 1) // n
    procs = []
    shard_files = []
    t0 = time.time()
    for i in range(n):
        part = lines[i * size:(i + 1) * size]
        if not part:
            continue
        sf = os.path.join(tmp, "in_%d.jsonl" % i)
        of = os.path.join(tmp, "out_%d.jsonl" % i)
        shard_files.append(of)
        with open(sf, "w", encoding="utf-8") as f:
            f.write("\n".join(part) + "\n")
        cmd = [args.exe, "-model", args.model, "-in", sf, "-out", of,
               "-role", args.role, "-batch", str(args.batch)]
        log = open(os.path.join(tmp, "log_%d.txt" % i), "w", encoding="utf-8")
        procs.append((subprocess.Popen(cmd, stdout=log, stderr=subprocess.STDOUT), log))
    done = 0
    for p, log in procs:
        rc = p.wait()
        log.close()
        if rc != 0:
            print("shard failed:", rc, file=sys.stderr)
            return 1
        done += 1
        print("shard %d/%d done (%.1fs)" % (done, n, time.time() - t0), file=sys.stderr)

    total = 0
    merged_ids = []
    with open(args.out, "w", encoding="utf-8") as out:
        for of in shard_files:
            if not os.path.exists(of):
                continue
            with open(of, "r", encoding="utf-8") as f:
                for line in f:
                    line = line.strip()
                    if not line:
                        continue
                    rec = json.loads(line)
                    out.write(json.dumps({"id": rec["id"], "vec": rec["vec"]},
                                         ensure_ascii=False) + "\n")
                    merged_ids.append(rec["id"])
                    total += 1
    ok, reason, total = verify_output(args.out, in_ids)
    if not ok:
        print("the fresh output does not verify against the input: %s" % reason, file=sys.stderr)
        return 1
    if merged_ids != in_ids:
        print("warning: the merged output is not in input order "
              "(the trainer pairs by id)", file=sys.stderr)
    write_manifest(args.out, args.inp, in_rows, in_hash, total, args.model, args.role,
                   len(shard_files), args.batch)
    print("wrote %d vectors in %.1fs (%.1f/s) -> %s"
          % (total, time.time() - t0, total / max(1e-9, time.time() - t0), args.out),
          file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
