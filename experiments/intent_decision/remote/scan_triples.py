import io
p = r"D:\workprj\aicoder\experiments\intent_decision\train_decision_head.py"
s = io.open(p, encoding="utf-8").read()
lines = s.split("\n")
for i, l in enumerate(lines):
    if chr(34) * 3 in l:
        print(i + 1, l.count(chr(34) * 3), repr(l[:80]))
