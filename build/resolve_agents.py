import io, re
path = r"F:\workprj\MaClaw\AGENTS.md"
text = io.open(path, encoding="utf-8").read()
head, rest = text.split("<<<<<<< HEAD\n", 1)
mine, rest2 = rest.split("\n=======\n", 1)
theirs, tail = rest2.split("\n>>>>>>> origin/main", 1)
heading = "## MBot 跑在哪台 srv 上：节点归属决定一切 (hub botmgmt + hub httpapi + MaClawSrv)\n\n"
out = head + theirs.strip("\n") + "\n\n" + heading + mine.strip("\n") + "\n" + tail.lstrip("\n")
io.open(path, "w", encoding="utf-8", newline="\n").write(out)
print("resolved", len(text), "->", len(out))
