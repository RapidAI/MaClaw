import io, sys
p = r"D:\workprj\aicoder\experiments\intent_decision\train_decision_head.py"
s = io.open(p, encoding="utf-8").read()
lines = s.split("\n")
# the module docstring is the first statement; close it before the imports
for i, l in enumerate(lines):
    if l.startswith("import argparse"):
        if lines[i - 1].strip() != chr(34) * 3:
            lines.insert(i, chr(34) * 3)
            lines.insert(i + 1, "")
        break
io.open(p, "w", encoding="utf-8").write("\n".join(lines))
print("docstring closed")
