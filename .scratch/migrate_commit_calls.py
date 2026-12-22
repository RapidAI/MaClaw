import glob, re, sys

subs = [
    (r'if _, ok := skydiveCommitAction\(', r'if _, ok, _ := skydiveCommitAction('),
    (r'if _, committed := skydiveCommitAction\(', r'if _, committed, _ := skydiveCommitAction('),
    (r'out, ok := skydiveCommitAction\(', r'out, ok, _ := skydiveCommitAction('),
    (r'out, _ := skydiveCommitAction\(', r'out, _, _ := skydiveCommitAction('),
    (r'n, firstOK := skydiveCommitBatch\(', r'n, firstOK, _ := skydiveCommitBatch('),
    (r'n, _ := skydiveCommitBatch\(', r'n, _, _ := skydiveCommitBatch('),
    (r'if _, committed := skydiveCommitBatch\(', r'if _, committed, _ := skydiveCommitBatch('),
]
changed = 0
for path in glob.glob('guiapp/*_test.go'):
    with open(path, encoding='utf-8') as f:
        text = f.read()
    orig = text
    for pat, repl in subs:
        text = re.sub(pat, repl, text)
    if text != orig:
        with open(path, 'w', encoding='utf-8', newline='') as f:
            f.write(text)
        changed += 1
        print('updated', path)
print('files changed:', changed)
