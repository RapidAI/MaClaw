package guiapp

import (
	"errors"
	"strings"
	"testing"
)

func TestBotNodePromptRegistersToTheConnectedHub(t *testing.T) {
	rec := BotNodeRecord{
		ID:      "bn_prompt",
		Host:    "203.0.113.20",
		Port:    22,
		User:    "ubuntu",
		WithSrv: true,
		HubURL:  "https://hub.example.test",
	}
	code := "AABBCCDDEEFF0011"
	prompt := botNodePrompt(rec, "ssh-secret", desktopNodePrivilege{sudo: true}, code, false)
	for _, phrase := range []string{
		"https://hub.example.test/docs/botnode",
		"HUB_URL=https://hub.example.test",
		"WITH_SRV=1",
		"ENROLL_CODE=" + code,
		"node_id",
		"NODE_ACCESS=private",
		"整文件换掉 desktopd.env",
		"发码的那个租户",
		"不要向 Hub Center 注册",
		"不要写 BOTNODE_ENROLL_CODE",
		"不要把 BOTNODE_SRV_ADDR 写成 off",
		"MACLAW_DESKTOP_API_TOKEN",
		"BOTNODE_INSTALL: OK",
		"ssh-secret",
		"不要调用 /admin/api/setup",
	} {
		if !strings.Contains(prompt, phrase) {
			t.Fatalf("prompt missing %q", phrase)
		}
	}
	if strings.Contains(prompt, "DESKTOPD_ADVERTISE_HOST=") || strings.Contains(prompt, "DESKTOPD_PUBLIC_URL=") || strings.Contains(prompt, "BOTNODE_SRV_ADDR=off") {
		t.Fatal("prompt tells the agent to set a public desktop URL or to turn MaClawSrv off")
	}
	display := botNodeDisplay(rec.User, rec.Host)
	if strings.Contains(display, "ssh-secret") || strings.Contains(display, code) {
		t.Fatal("the visible row contains a secret")
	}
	again := botNodePrompt(rec, "ssh-secret", desktopNodePrivilege{root: true}, "0011223344556677", true)
	if !strings.Contains(again, "不要用旧码重试") || !strings.Contains(again, "不要再注册") || !strings.Contains(again, "ENROLL_CODE=0011223344556677") {
		t.Fatal(again)
	}
}

func TestBotNodeProbeWaitsForHubRegistration(t *testing.T) {
	healthy := `{"desktopd":true,"node_id":"","botnode":false,"enroll_left":false,"srv":false,"srv_token":false}`
	if _, _, err := botNodeProbeDecision(healthy, false, "https://hub.example.test", false, "", false); err == nil || !strings.Contains(err.Error(), "正在注册") {
		t.Fatal(err)
	}
	if _, _, err := botNodeProbeDecision(healthy, false, "https://hub.example.test", false, "", true); err == nil || !strings.Contains(err.Error(), "注册失败") || strings.Contains(err.Error(), "正在") {
		t.Fatal(err)
	}
	privateEnv := `"intranet":true,"public_url":"","advertise_host":"","hub_link_off":true`
	registered := `{"desktopd":true,"node_id":"node-1","hub_url":"https://hub.example.test","botnode":true,"enroll_left":true,"srv":false,"srv_token":false,` + privateEnv + `}`
	if _, _, err := botNodeProbeDecision(registered, false, "https://hub.example.test", false, "", false); err == nil || !strings.Contains(err.Error(), "正在注册") {
		t.Fatal(err)
	}
	id, left, err := botNodeProbeDecision(registered, false, "https://hub.example.test", false, "", true)
	if err != nil || id != "node-1" || !left {
		t.Fatalf("id=%s left=%v err=%v", id, left, err)
	}
	done := `{"desktopd":true,"node_id":"node-1","hub_url":"https://hub.example.test/","botnode":true,"enroll_left":false,"srv":true,"srv_token":true,` + privateEnv + `}`
	if _, _, err := botNodeProbeDecision(done, true, "https://hub.example.test", false, "", false); err == nil || !strings.Contains(err.Error(), "正在收尾") {
		t.Fatal(err)
	}
	id, left, err = botNodeProbeDecision(done, true, "https://hub.example.test", false, "", true)
	if err != nil || id != "node-1" || left {
		t.Fatalf("srv id=%s left=%v err=%v", id, left, err)
	}
	if _, _, err := botNodeProbeDecision(registered, true, "https://hub.example.test", false, "", true); err == nil || !strings.Contains(err.Error(), "正在收尾") {
		t.Fatal(err)
	}
	restarting := `{"desktopd":true,"node_id":"node-1","hub_url":"https://hub.example.test","botnode":false,"enroll_left":false,` + privateEnv + `}`
	if _, _, err := botNodeProbeDecision(restarting, false, "https://hub.example.test", false, "", true); err == nil || !strings.Contains(err.Error(), "正在") {
		t.Fatal(err)
	}
	wrong := `{"desktopd":true,"node_id":"node-1","hub_url":"https://other.example","botnode":true,"enroll_left":false,` + privateEnv + `}`
	if _, _, err := botNodeProbeDecision(wrong, false, "https://hub.example.test", false, "", true); err == nil || !strings.Contains(err.Error(), "不是指定的 Hub") {
		t.Fatal(err)
	}
	defaultPort := `{"desktopd":true,"node_id":"node-1","hub_url":"https://hub.example.test:443","botnode":true,"enroll_left":false,"srv":false,"srv_token":false,` + privateEnv + `}`
	if id, _, err := botNodeProbeDecision(defaultPort, false, "https://hub.example.test", false, "", true); err != nil || id != "node-1" {
		t.Fatalf("default port id=%s err=%v", id, err)
	}
	if _, _, err := botNodeProbeDecision(`{"desktopd":false}`, false, "https://hub.example.test", false, "", true); err == nil || !strings.Contains(err.Error(), "正在安装") {
		t.Fatal(err)
	}
	publicReady := `{"desktopd":true,"node_id":"node-1","hub_url":"https://hub.example.test","botnode":true,"enroll_left":false,"srv":false,"srv_token":false,"intranet":false,"public_url":"https://desktop.example.test/desk","advertise_host":"desktop.example.test","hub_link_off":true}`
	id, left, err = botNodeProbeDecision(publicReady, false, "https://hub.example.test", true, "https://desktop.example.test/desk/", true)
	if err != nil || id != "node-1" || left {
		t.Fatalf("public id=%s left=%v err=%v", id, left, err)
	}
	publicPort := `{"desktopd":true,"node_id":"node-1","hub_url":"https://hub.example.test","botnode":true,"enroll_left":false,"srv":false,"srv_token":false,"intranet":false,"public_url":"https://desktop.example.test:443/desk","advertise_host":"desktop.example.test","hub_link_off":true}`
	if id, _, err := botNodeProbeDecision(publicPort, false, "https://hub.example.test", true, "https://desktop.example.test/desk", true); err != nil || id != "node-1" {
		t.Fatalf("public default port id=%s err=%v", id, err)
	}
	otherPath := `{"desktopd":true,"node_id":"node-1","hub_url":"https://hub.example.test","botnode":true,"enroll_left":false,"srv":false,"srv_token":false,"intranet":false,"public_url":"https://desktop.example.test/other","advertise_host":"desktop.example.test"}`
	if _, _, err := botNodeProbeDecision(otherPath, false, "https://hub.example.test", true, "https://desktop.example.test/desk", true); err == nil || !strings.Contains(err.Error(), "注册失败") {
		t.Fatal(err)
	}
	stillPrivate := `{"desktopd":true,"node_id":"node-1","hub_url":"https://hub.example.test","botnode":true,"enroll_left":false,` + privateEnv + `}`
	if _, _, err := botNodeProbeDecision(stillPrivate, false, "https://hub.example.test", true, "https://desktop.example.test/desk", true); err == nil || !strings.Contains(err.Error(), "注册失败") || strings.Contains(err.Error(), "正在") {
		t.Fatal(err)
	}
	if _, _, err := botNodeProbeDecision(publicReady, false, "https://hub.example.test", false, "", false); err == nil || !strings.Contains(err.Error(), "正在按接入方式改配置") {
		t.Fatal(err)
	}
	hubLinkOn := `{"desktopd":true,"node_id":"node-1","hub_url":"https://hub.example.test","botnode":true,"enroll_left":false,"srv":false,"srv_token":false,"intranet":true,"public_url":"","advertise_host":"","hub_link_off":false}`
	if _, _, err := botNodeProbeDecision(hubLinkOn, false, "https://hub.example.test", false, "", true); err == nil || !strings.Contains(err.Error(), "DESKTOPD_HUB_LINK=off") || strings.Contains(err.Error(), "正在") {
		t.Fatal(err)
	}
	if _, _, err := botNodeProbeDecision(hubLinkOn, false, "https://hub.example.test", false, "", false); err == nil || !strings.Contains(err.Error(), "正在按接入方式改配置") {
		t.Fatal(err)
	}
}

func TestBotNodeProbeDoesNotNeedHostPython(t *testing.T) {
	if strings.Contains(botNodeProbeScript, "python3") || strings.Contains(botNodeProbeCommand(), "python3") {
		t.Fatal("probe still calls python on the host")
	}
	for _, phrase := range []string{`"desktopd"`, `"node_id"`, `"hub_url"`, `"srv_token"`, `"intranet"`, `"advertise_host"`, `"hub_link_off"`, `DESKTOPD_INTRANET=//p' /etc/maclaw/desktopd.env 2>/dev/null | tail -n 1`, `DESKTOPD_HUB_LINK=//p' /etc/maclaw/desktopd.env 2>/dev/null | tail -n 1`} {
		if !strings.Contains(botNodeProbeScript, phrase) {
			t.Fatalf("probe script missing %s", phrase)
		}
	}
}

func TestBotNodeRejectsABadCode(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	if _, err := a.DeployBotNode(BotNodeDeployRequest{Host: "203.0.113.20", User: "root", Password: "pw", EnrollCode: "short"}); err == nil || !strings.Contains(err.Error(), "注册码无效") {
		t.Fatal(err)
	}
	code, err := botNodeEnrollCode("  aabbccddeeff0011 ")
	if err != nil || code != "AABBCCDDEEFF0011" {
		t.Fatalf("code=%s err=%v", code, err)
	}
}

func TestBotNodeOrphanJobIsClosed(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	if !claimBotNodeJob("bn_live") {
		t.Fatal("could not claim the live install")
	}
	defer releaseBotNodeJob("bn_live")
	if err := a.saveBotNodes([]BotNodeRecord{
		{ID: "bn_live", Host: "10.0.0.1", Port: 22, User: "root", Status: botNodeStatusDeploying, JobStartedAt: "2026-11-16T00:00:00Z"},
		{ID: "bn_orphan", Host: "10.0.0.2", Port: 22, User: "root", Status: botNodeStatusRegistering, JobStartedAt: "2026-11-16T00:00:00Z"},
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := a.ListBotNodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	for _, row := range rows {
		switch row.ID {
		case "bn_live":
			if row.Status != botNodeStatusDeploying || row.JobStartedAt == "" {
				t.Fatalf("live = %+v", row)
			}
		case "bn_orphan":
			if row.Status != botNodeStatusFailed || row.JobStartedAt != "" || !strings.Contains(row.Message, "已中断") {
				t.Fatalf("orphan = %+v", row)
			}
		default:
			t.Fatalf("unexpected row %s", row.ID)
		}
	}
	jobs := a.listLocalBotNodeJobs()
	if len(jobs) != 1 || jobs[0].ID != "bn_live" || !strings.Contains(jobs[0].Title, "10.0.0.1") {
		t.Fatalf("jobs = %+v", jobs)
	}
}

func TestBotNodeHostBusyIgnoresItsOwnRecord(t *testing.T) {
	records := []BotNodeRecord{
		{ID: "bn_a", Host: "10.0.0.1", Port: 22, Status: botNodeStatusDeploying},
		{ID: "bn_b", Host: "10.0.0.1", Port: 22, Status: botNodeStatusFailed},
	}
	if botNodeHostBusy(records, "bn_a", "10.0.0.1", 22) {
		t.Fatal("the running install blocked itself")
	}
	if !botNodeHostBusy(records, "bn_b", "10.0.0.1", 22) {
		t.Fatal("a second install was allowed onto a live host")
	}
}

func TestBotNodePromptForAPublicNodeNamesTheBrowserURL(t *testing.T) {
	rec := BotNodeRecord{
		Host: "203.0.113.20", Port: 22, User: "root", WithSrv: true,
		HubURL: "https://hub.example.test", Public: true, PublicURL: "https://desktop.example.test/desk",
	}
	prompt := botNodePrompt(rec, "pw", desktopNodePrivilege{root: true}, "AABBCCDDEEFF0011", false)
	for _, phrase := range []string{
		"NODE_ACCESS=public",
		"PUBLIC_URL=https://desktop.example.test/desk",
		"PUBLIC_HOST=desktop.example.test",
		"不要写 DESKTOPD_INTRANET",
	} {
		if !strings.Contains(prompt, phrase) {
			t.Fatalf("prompt missing %q", phrase)
		}
	}
	if strings.Contains(prompt, "NODE_ACCESS=private") || strings.Contains(prompt, "私有节点不要设置") {
		t.Fatal(prompt)
	}
}

func TestBotNodeHubAddressIsTheTypedHub(t *testing.T) {
	if _, err := botNodeHubAddress("hub.example"); err == nil {
		t.Fatal("a bare host was accepted")
	}
	if _, err := botNodeHubAddress("https://hub.example.test/docs/botnode"); err == nil {
		t.Fatal("a path was accepted")
	}
	got, err := botNodeHubAddress(" https://hub.example.test/ ")
	if err != nil || got != "https://hub.example.test" {
		t.Fatalf("got %q %v", got, err)
	}
	if !botNodeSameHub("https://hub.example.test:443", "https://hub.example.test/") || !botNodeSameHub("http://hub.example.test:80", "http://hub.example.test") {
		t.Fatal("the default port is still the same Hub")
	}
	if botNodeSameHub("https://hub.example.test:8443", "https://hub.example.test") || botNodeSameHub("http://hub.example.test", "https://hub.example.test") || botNodeSameHub("https://hub.example.test/edge", "https://hub.example.test") {
		t.Fatal("a different port, scheme, or path was treated as the same Hub")
	}
	public, raw, err := botNodeAccess("public", "https://desktop.example.test/desk/")
	if err != nil || !public || raw != "https://desktop.example.test/desk" {
		t.Fatalf("public %v %q %v", public, raw, err)
	}
	if _, _, err := botNodeAccess("public", ""); err == nil {
		t.Fatal("public without a url")
	}
	if public, _, err := botNodeAccess("", ""); err != nil || public {
		t.Fatalf("empty access public=%v err=%v", public, err)
	}
	a := &App{testHomeDir: t.TempDir()}
	if _, err := a.DeployBotNode(BotNodeDeployRequest{
		Host: "203.0.113.20", User: "root", Password: "pw",
		EnrollCode: "AABBCCDDEEFF0011", HubURL: "not-a-hub",
	}); err == nil || !strings.Contains(err.Error(), "Hub 地址") {
		t.Fatal(err)
	}
	if _, err := a.DeployBotNode(BotNodeDeployRequest{
		Host: "203.0.113.20", User: "root", Password: "pw",
		EnrollCode: "AABBCCDDEEFF0011", HubURL: "https://hub.example.test", Access: "public",
	}); err == nil || !strings.Contains(err.Error(), "对外地址") {
		t.Fatal(err)
	}
}

func TestBotNodePromptOmitsTheSrvSectionsWhenDesktopOnly(t *testing.T) {
	rec := BotNodeRecord{Host: "203.0.113.20", Port: 22, User: "root", HubURL: "https://hub.example.test"}
	prompt := botNodePrompt(rec, "pw", desktopNodePrivilege{root: true}, "AABBCCDDEEFF0011", false)
	if !strings.Contains(prompt, "WITH_SRV=0") || !strings.Contains(prompt, "跳过第 7 节和第 9 节") {
		t.Fatal(prompt)
	}
}

func TestBotNodeUpgradePromptPreservesConfigAndUpdatesInstalledSoftware(t *testing.T) {
	rec := BotNodeRecord{
		ID:      "bn_upg",
		Host:    "203.0.113.20",
		Port:    22,
		User:    "ubuntu",
		WithSrv: true,
		HubURL:  "https://hub.example.test",
		NodeID:  "091b87794ad36187a8f1fe5cf35b1a13",
	}
	prompt := botNodeUpgradePrompt(rec, "ssh-secret", desktopNodePrivilege{sudo: true})
	for _, phrase := range []string{
		"这是更新，不是新安装，不要重新注册",
		"https://hub.example.test/docs/botnode",
		"HUB_URL=https://hub.example.test",
		"NODE_ID=091b87794ad36187a8f1fe5cf35b1a13",
		"WITH_SRV=1",
		"NODE_ACCESS=private",
		"./desktopd/cmd/desktopd",
		"./cmd/botnode",
		"./MaClawSrv",
		"保留 /var/lib/maclaw/botnode.json",
		"不要 docker rm",
		"不要写入 BOTNODE_ENROLL_CODE",
		"BOTNODE_UPGRADE: OK",
		"ssh-secret",
	} {
		if !strings.Contains(prompt, phrase) {
			t.Fatalf("upgrade prompt missing %q", phrase)
		}
	}
	display := botNodeUpgradeDisplay(rec.User, rec.Host)
	if strings.Contains(display, "ssh-secret") {
		t.Fatal("upgrade display leaks secret")
	}

	desktopOnly := BotNodeRecord{
		ID:      "bn_upg_nosrv",
		Host:    "203.0.113.21",
		Port:    22,
		User:    "root",
		WithSrv: false,
		HubURL:  "https://hub.example.test",
		NodeID:  "node-2",
	}
	noSrvPrompt := botNodeUpgradePrompt(desktopOnly, "pw", desktopNodePrivilege{root: true})
	if !strings.Contains(noSrvPrompt, "WITH_SRV=0") || !strings.Contains(noSrvPrompt, "不要编译、不要安装、不要启动 MaClawSrv") {
		t.Fatal(noSrvPrompt)
	}
	if strings.Contains(noSrvPrompt, "systemctl restart maclaw-srv") {
		t.Fatal("desktop-only upgrade prompt should not restart maclaw-srv")
	}
}

func TestBotNodeUpgradeValidationAndOrphanHandling(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	if err := a.saveBotNodes([]BotNodeRecord{
		{ID: "bn_unreg", Host: "10.0.0.1", Port: 22, User: "root", HubURL: "https://hub.example.test", Status: botNodeStatusFailed},
		{ID: "bn_ready", Host: "10.0.0.2", Port: 22, User: "root", HubURL: "https://hub.example.test", NodeID: "node-2", Status: botNodeStatusReady},
		{ID: "bn_upg_orphan", Host: "10.0.0.3", Port: 22, User: "root", HubURL: "https://hub.example.test", NodeID: "node-3", Status: botNodeStatusUpgrading, JobStartedAt: "2026-12-29T00:00:00Z"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.UpgradeBotNode(BotNodeUpgradeRequest{ID: "bn_ready", Password: ""}); err == nil || !strings.Contains(err.Error(), "SSH 密码") {
		t.Fatalf("expected password error, got %v", err)
	}
	if _, err := a.UpgradeBotNode(BotNodeUpgradeRequest{ID: "bn_unreg", Password: "pw"}); err == nil || !strings.Contains(err.Error(), "还没有注册") {
		t.Fatalf("expected unregistered error, got %v", err)
	}
	if _, err := a.UpgradeBotNode(BotNodeUpgradeRequest{ID: "bn_missing", Password: "pw"}); err == nil || !strings.Contains(err.Error(), "找不到") {
		t.Fatalf("expected not-found error, got %v", err)
	}

	if !botNodeBusy(botNodeStatusUpgrading) {
		t.Fatal("upgrading status must be busy")
	}
	jobs, _ := botNodeJobsFrom([]BotNodeRecord{
		{ID: "bn_live_upg", Host: "10.0.0.9", Port: 22, User: "ops", Status: botNodeStatusUpgrading, JobStartedAt: "2026-12-29T00:00:00Z"},
	})
	if len(jobs) != 1 || !strings.HasPrefix(jobs[0].Title, "更新 MBot 节点") {
		t.Fatalf("unexpected upgrade job: %+v", jobs)
	}

	rows, err := a.ListBotNodes()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == "bn_upg_orphan" {
			if row.Status != botNodeStatusFailed || !strings.Contains(row.Message, "上次更新已中断") {
				t.Fatalf("unexpected settled orphan upgrade row: %+v", row)
			}
		}
	}

	if err := botNodeUpgradeVerifyNodeID("node-1", "node-1"); err != nil {
		t.Fatalf("same node id rejected: %v", err)
	}
	if err := botNodeUpgradeVerifyNodeID("node-1", "node-2"); err == nil || !strings.Contains(err.Error(), "节点 ID") {
		t.Fatalf("expected node id drift error, got %v", err)
	}
	if err := botNodeUpgradeVerdictError("OK"); err != nil {
		t.Fatalf("OK verdict rejected: %v", err)
	}
	for _, okVerdict := range []string{"ok", "OK.", "OK。", "OK，已完成", "OK: updated"} {
		if err := botNodeUpgradeVerdictError(okVerdict); err != nil {
			t.Fatalf("valid OK verdict %q rejected: %v", okVerdict, err)
		}
	}
	if err := botNodeUpgradeVerdictError("OKAY_NOT_OK"); err == nil {
		t.Fatal("non-delimiter OK prefix should fail")
	}
	if err := botNodeUpgradeVerdictError(""); err == nil || !strings.Contains(err.Error(), "BOTNODE_UPGRADE: OK") {
		t.Fatalf("empty verdict should fail, got %v", err)
	}
	if err := botNodeUpgradeVerdictError("FAILED build error"); err == nil || !strings.Contains(err.Error(), "FAILED build error") {
		t.Fatalf("failed verdict should fail, got %v", err)
	}
	if err := botNodeUpgradeVerdictError("正在重试但已超时"); err == nil || !strings.Contains(err.Error(), "更新未完成") {
		t.Fatalf("non-OK error verdict should fail, got %v", err)
	}
	if got := botNodeUpgradeProbeError(errors.New("Bot 节点正在安装，SSH 暂不可用")).Error(); !strings.Contains(got, "正在重启验证") {
		t.Fatalf("unexpected upgrade probe error: %s", got)
	}
	if got := botNodeUpgradeProbeError(errors.New("注册失败: 节点连的不是指定的 Hub")).Error(); !strings.Contains(got, "更新后验证失败:") {
		t.Fatalf("unexpected upgrade probe error: %s", got)
	}
	if !botNodeHostBusy([]BotNodeRecord{{ID: "bn_a", Host: "10.0.0.1", Port: 0, Status: botNodeStatusUpgrading}}, "bn_b", "10.0.0.1", 22) {
		t.Fatal("default port 0 and explicit port 22 on same host should collide")
	}
}
