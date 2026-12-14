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
"""

import argparse
import json
import os
import subprocess
import sys
import time


def read_lines(path):
    with open(path, "r", encoding="utf-8") as f:
        return [l for l in (x.strip() for x in f) if l]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--exe", required=True)
    ap.add_argument("--model", required=True)
    ap.add_argument("--in", dest="inp", required=True)
    ap.add_argument("--out", dest="out", required=True)
    ap.add_argument("--role", default="classification")
    ap.add_argument("--batch", type=int, default=8)
    ap.add_argument("--shards", type=int, default=4)
    ap.add_argument("--tmp", default=None)
    args = ap.parse_args()

    lines = read_lines(args.inp)
    if not lines:
        print("nothing to embed:", args.inp, file=sys.stderr)
        return 1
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
                    total += 1
    print("wrote %d vectors in %.1fs (%.1f/s) -> %s"
          % (total, time.time() - t0, total / max(1e-9, time.time() - t0), args.out),
          file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
