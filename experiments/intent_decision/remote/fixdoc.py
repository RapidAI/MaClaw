import io, sys, py_compile

def repair(path):
    s = io.open(path, encoding="utf-8").read()
    lines = s.split("\n")
    # 1. a stray docstring close right after another one
    for i, l in enumerate(lines):
        if l.strip() == chr(34) * 3 and i > 0:
            j = i - 1
            while j >= 0 and lines[j].strip() == "":
                j -= 1
            if j >= 0 and lines[j].strip() == chr(34) * 3:
                del lines[i]
                break
    # 2. a module docstring that was never closed
    start = None
    for i, l in enumerate(lines):
        if l.startswith(chr(34) * 3):
            start = i
            break
    if start is not None:
        cnt = 0
        for i in range(start, min(len(lines), start + 100)):
            cnt += lines[i].count(chr(34) * 3)
            if cnt >= 2:
                break
        else:
            for i in range(start + 1, len(lines)):
                if lines[i].startswith("import ") or lines[i].startswith("from "):
                    lines.insert(i, chr(34) * 3)
                    lines.insert(i + 1, "")
                    break
    io.open(path, "w", encoding="utf-8").write("\n".join(lines))

for p in sys.argv[1:]:
    try:
        repair(p)
        py_compile.compile(p, doraise=True)
        print("OK  ", p)
    except Exception as e:
        print("FAIL", p, e)
