import json

j = json.load(open(r"F:\workprj\MaClaw\build\pr\3b4b02e16.json", encoding="utf-8"))
for f in j["files"]:
    if f["filename"] in ("corelib/agentservice/bot_intake.go", "corelib/agentservice/bot_intake_undecided_test.go"):
        print("=" * 90)
        print("FILE:", f["filename"])
        print(f.get("patch") or "(no patch)")
