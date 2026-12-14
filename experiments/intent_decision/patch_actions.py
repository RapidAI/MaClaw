import io
p = r"D:\workprj\aicoder\experiments\intent_decision\train_decision_head.py"
s = io.open(p, encoding="utf-8").read()
a = 'ACTIONS = ["chat", "new", "status", "supplement", "change", "control"]'
b = 'ACTIONS = ["chat", "new", "status", "supplement", "change", "control", "undecided"]'
assert a in s
s = s.replace(a, b)
c = '    ABL = [(a, "") for a in ACTIONS] + [(ABSTAIN, "")]'
d = '    ABL = [(a, "") for a in ACTIONS]'
assert c in s
s = s.replace(c, d)
io.open(p, "w", encoding="utf-8").write(s)
print("patched actions")
