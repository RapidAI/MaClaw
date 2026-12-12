package guiapp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestDesktopNodeUpgradePromptRebuildsLatestAndKeepsToken(t *testing.T) {
	rec := DesktopNodeRecord{
		Host: "10.0.0.8", Port: 22, User: "deploy",
		HubURL:    "https://hub.example.test",
		DeployDir: "/data/soft/maclaw_desktopd", DesktopdPort: 18081,
	}
	stamp := "abc123stamp"
	doc := "https://hub.example.test/docs/self-desktopd"
	prompt := desktopNodeUpgradePrompt(rec, "secret-password", desktopNodePrivilege{sudo: true}, stamp)

	for _, want := range []string{
		"地址：10.0.0.8",
		"端口：22",
		"用户：deploy",
		"密码：secret-password",
		"同一条密码",
		"要更新的组件：desktopd",
		doc,
		"更新步骤按文档第 4 节",
		"不要改 .env",
		"DESKTOPD_TOKEN",
		"rm -f /data/soft/maclaw_desktopd/.upgrade-stamp",
		"printf '%s\\n' " + stamp,
		"DESKTOPD_DEPLOY: OK",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
	if strings.Contains(prompt, "要更新的组件：desktopd 和 MaClawSrv") || strings.Contains(prompt, "password=") || strings.Contains(prompt, "hub.mypapers.top") || strings.Contains(prompt, "tools_search") || strings.Contains(prompt, "action=connect") {
		t.Fatal("upgrade prompt must name the password as a login field and leave tool calls to the agent")
	}
	if strings.Contains(prompt, "DESKTOPD_ADVERTISE_HOST="+rec.Host) {
		t.Fatal("an intranet desktop must not be advertised at its own address")
	}
	deploy := desktopNodeDeployPrompt(rec, "secret-password", desktopNodePrivilege{sudo: true})
	if !strings.Contains(deploy, doc) || !strings.Contains(deploy, "要安装的组件：desktopd") || strings.Contains(deploy, "要安装的组件：desktopd 和 MaClawSrv") || !strings.Contains(deploy, "密码：secret-password") {
		t.Fatal("deploy prompt must point at the self-desktopd runbook and name the desktop-only choice")
	}
	if strings.Contains(deploy, "DESKTOPD_ADVERTISE_HOST="+rec.Host) || strings.Contains(deploy, "hub.mypapers.top") {
		t.Fatal("deploy prompt must stay on the logged-in hub and must not advertise this machine")
	}
	if strings.Contains(prompt, "sed -i") || strings.Contains(deploy, "sed -i") {
		t.Fatal("the agent must not edit .env; the client removes the public name")
	}
	if strings.Contains(deploy, "maclawsrv") {
		t.Fatal("desktop-only deploy must not install MaClawSrv")
	}
	rec.WithSrv = true
	withSrv := desktopNodeDeployPrompt(rec, "secret-password", desktopNodePrivilege{sudo: true})
	if !strings.Contains(withSrv, "要安装的组件：desktopd 和 MaClawSrv") || !strings.Contains(withSrv, "不要创建 .env") {
		t.Fatal("srv install must leave secrets to the desktop page")
	}
	upgraded := desktopNodeUpgradePrompt(rec, "secret-password", desktopNodePrivilege{sudo: true}, stamp)
	if !strings.Contains(upgraded, "要更新的组件：desktopd 和 MaClawSrv") || !strings.Contains(upgraded, "把已经在运行的 desktopd 和 MaClawSrv") {
		t.Fatal("an upgrade that includes MaClawSrv must name both components")
	}
	cmd := srvHubTokenWriteCommand("/data/soft/maclaw_srv", "hub-token-secret-value")
	if strings.Contains(cmd, "hub-token-secret-value") || !strings.Contains(cmd, "MACLAW_DESKTOP_API_TOKEN") || strings.Contains(cmd, "python3") {
		t.Fatal("the token write must not carry the raw hub token or call host python")
	}
	envCmd := srvEnvWriteCommand("/data/soft/maclaw_srv", "admin-secret-value", "token-secret-value", "https://hub.example")
	if strings.Contains(envCmd, "admin-secret-value") || strings.Contains(envCmd, "token-secret-value") || strings.Contains(envCmd, "python3") {
		t.Fatal("the admin secret must not appear in the remote command")
	}
}

func TestPrepareDesktopNodeJobFillsPortAndRequiresHub(t *testing.T) {
	rec := DesktopNodeRecord{Host: "10.0.0.8", User: "deploy"}
	got, err := prepareDesktopNodeJob(rec, "https://hub.example.test/")
	if err != nil || got.Port != 22 || got.HubURL != "https://hub.example.test" {
		t.Fatalf("got %+v err=%v", got, err)
	}
	kept, err := prepareDesktopNodeJob(DesktopNodeRecord{Port: 2222, HubURL: "https://hub.example.test"}, "")
	if err != nil || kept.Port != 2222 || kept.HubURL != "https://hub.example.test" {
		t.Fatalf("kept %+v err=%v", kept, err)
	}
	if _, err := prepareDesktopNodeJob(rec, "  "); err == nil || err.Error() != "还没有连接 Hub" {
		t.Fatalf("err = %v", err)
	}
}

func TestDesktopNodeIntranetEnvFixLeavesTheTokenAlone(t *testing.T) {
	if desktopNodeIntranetReady(map[string]string{"DESKTOPD_INTRANET": "true"}) != true {
		t.Fatal("true is intranet")
	}
	if desktopNodeIntranetReady(map[string]string{"DESKTOPD_INTRANET": "1", "DESKTOPD_ADVERTISE_HOST": "127.0.0.1"}) {
		t.Fatal("a leftover public name still has to be removed")
	}
	if desktopNodeIntranetReady(map[string]string{"DESKTOPD_INTRANET": "0"}) {
		t.Fatal("0 is not intranet")
	}
	cmd := intranetDesktopEnvCommand("/data/soft/maclaw_desktopd")
	if strings.Contains(cmd, "DESKTOPD_TOKEN") || !strings.Contains(cmd, "systemctl restart maclaw-desktopd") {
		t.Fatalf("command = %s", cmd)
	}
	if desktopNodeFatal(fmt.Errorf("desktopd 正在重启为内网桌面")) {
		t.Fatal("restart is retried by the next probe")
	}
	if desktopNodeFatal(fmt.Errorf("还没有 /data/soft/maclaw_desktopd/.env")) {
		t.Fatal("the env file appears only after the install script creates it")
	}
	if !desktopNodeFatal(fmt.Errorf("还没有连接 Hub")) {
		t.Fatal("a missing hub login is not cured by probing again")
	}
	if desktopNodeFatal(fmt.Errorf("desktopd 正在安装")) || desktopNodeFatal(fmt.Errorf("升级还未完成")) || desktopNodeFatal(fmt.Errorf("升级还未完成: 标记还不是这次升级")) {
		t.Fatal("a probe while the install is still running must not stop the job")
	}
	if desktopNodeFatal(fmt.Errorf("还没有 /data/soft/maclaw_desktopd/.env: /data/soft/maclaw_desktopd/.env: 文件是空的")) {
		t.Fatal("an empty env file is still the install catching up")
	}
	if desktopNodeFatal(fmt.Errorf("maclawsrv 正在安装: exit status 1")) {
		t.Fatal("a missing maclawsrv binary is still the install catching up")
	}
	cmdRestart := intranetDesktopEnvCommand("/data/soft/maclaw_desktopd")
	if !strings.HasPrefix(cmdRestart, "(") || !strings.Contains(cmdRestart, ") && chmod 600 ") {
		t.Fatalf("restart must wait until the env edit succeeds: %s", cmdRestart)
	}
}

func TestLocalDesktopJobsStayOnTheMonitorUntilFinished(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	if !claimDesktopNodeJob("dn_lab") {
		t.Fatal("could not claim the live install")
	}
	defer releaseDesktopNodeJob("dn_lab")
	_, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_lab", Name: "lab", Mode: "ssh", Host: "192.168.1.49", User: "znsoft",
		Status: desktopNodeStatusDeploying, WithSrv: true, Token: "super-secret-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_idle", Name: "idle", Mode: "ssh", Status: desktopNodeStatusReady, Token: "other-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_orphan", Name: "orphan", Mode: "ssh", Host: "10.0.0.9", User: "old",
		Status: desktopNodeStatusDeploying,
	})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := a.ListLocalDesktopJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].ID != "dn_lab" || jobs[0].Status != desktopNodeStatusDeploying {
		t.Fatalf("jobs = %+v", jobs)
	}
	orphan, err := a.findDesktopNode("dn_orphan")
	if err != nil {
		t.Fatal(err)
	}
	if orphan.Status != desktopNodeStatusFailed || orphan.JobStartedAt != "" || !strings.Contains(orphan.Message, "已中断") {
		t.Fatalf("orphan = %+v", orphan)
	}
	if jobs[0].Title != "部署 desktopd 和 MaClawSrv · znsoft@192.168.1.49" || jobs[0].StartedAt == "" {
		t.Fatalf("title = %+v", jobs[0])
	}
	raw, err := json.Marshal(jobs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret") {
		t.Fatalf("job list leaked a token: %s", raw)
	}
	a.setDesktopNodeStatus("dn_lab", desktopNodeStatusUpgrading, "agent 正在用最新代码升级 desktopd")
	jobs, err = a.ListLocalDesktopJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Title != "更新 desktopd 和 MaClawSrv · znsoft@192.168.1.49" {
		t.Fatalf("upgrade job = %+v", jobs)
	}
	a.setDesktopNodeStatus("dn_lab", desktopNodeStatusReady, "")
	jobs, err = a.ListLocalDesktopJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 0 {
		t.Fatalf("finished job stayed listed: %+v", jobs)
	}
}

func TestLocalDesktopJobListReusesTheFileUntilTheJobEnds(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	if !claimDesktopNodeJob("dn_live") {
		t.Fatal("could not claim the live install")
	}
	defer releaseDesktopNodeJob("dn_live")
	if _, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_live", Name: "lab", Mode: "ssh", Host: "10.0.0.8", User: "zn",
		Status: desktopNodeStatusDeploying,
	}); err != nil {
		t.Fatal(err)
	}
	first, err := a.ListLocalDesktopJobs()
	if err != nil || len(first) != 1 || first[0].ID != "dn_live" {
		t.Fatalf("first list = %+v err=%v", first, err)
	}
	first[0].Title = "mutated"
	second, err := a.ListLocalDesktopJobs()
	if err != nil || len(second) != 1 || second[0].Title == "mutated" || !strings.Contains(second[0].Title, "10.0.0.8") {
		t.Fatalf("cached list = %+v err=%v", second, err)
	}
	releaseDesktopNodeJob("dn_live")
	third, err := a.ListLocalDesktopJobs()
	if err != nil || len(third) != 0 {
		t.Fatalf("ended job stayed listed: %+v err=%v", third, err)
	}
	rec, err := a.findDesktopNode("dn_live")
	if err != nil || rec.Status != desktopNodeStatusFailed {
		t.Fatalf("ended record = %+v err=%v", rec, err)
	}
	body := []byte(`{"nodes":[{"id":"dn_ext","name":"ext","mode":"ssh","host":"10.1.1.1","user":"a","status":"deploying"}]}`)
	if err := os.WriteFile(a.desktopNodesPath(), body, 0o600); err != nil {
		t.Fatal(err)
	}
	fourth, err := a.ListLocalDesktopJobs()
	if err != nil || len(fourth) != 0 {
		t.Fatalf("external busy row stayed listed: %+v err=%v", fourth, err)
	}
	ext, err := a.findDesktopNode("dn_ext")
	if err != nil || ext.Status != desktopNodeStatusFailed {
		t.Fatalf("external record = %+v err=%v", ext, err)
	}
}

func TestSrvTokenWriteOnAnUpgradeStaysAnUpgrade(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	_, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_up", Name: "lab", Mode: "ssh", Host: "10.0.0.8", User: "deploy",
		Status: desktopNodeStatusUpgrading, WithSrv: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.updateDesktopNode("dn_up", func(r *DesktopNodeRecord) {
		kind := desktopNodeOutcomeKind(r.Status)
		r.SrvTokenSet = true
		r.Status = desktopNodeStatusReady
		r.Message = ""
		recordDesktopNodeResult(r, kind, "")
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.findDesktopNode("dn_up")
	if err != nil {
		t.Fatal(err)
	}
	if got.LastKind != "upgrade" || !strings.Contains(got.LastResult, "更新完成") {
		t.Fatalf("result = %+v", got)
	}
	if desktopNodeOutcomeKind(desktopNodeStatusRegistering) != "deploy" {
		t.Fatal("a first registration is a deploy")
	}
}

func TestDesktopNodeResultStaysUntilCleared(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	rec, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_lab", Name: "lab", Mode: "ssh", Host: "10.0.0.8", User: "deploy", Status: desktopNodeStatusDeploying,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.setDesktopNodeStatus(rec.ID, desktopNodeStatusReady, "")
	got, err := a.findDesktopNode(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != desktopNodeStatusReady || got.LastKind != "deploy" || got.LastResult == "" || got.Message != "" {
		t.Fatalf("result = %+v", got)
	}
	if strings.Contains(got.LastResult, "token") {
		t.Fatalf("result leaked a token word: %s", got.LastResult)
	}
	if err := a.ClearDesktopNodeResult(rec.ID); err != nil {
		t.Fatal(err)
	}
	got, err = a.findDesktopNode(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastResult != "" || got.LastKind != "" || got.Status != desktopNodeStatusReady {
		t.Fatalf("cleared = %+v", got)
	}
}

func TestDesktopNodeJobDoesNotRecreateOrDoubleBook(t *testing.T) {
	a := &App{testHomeDir: t.TempDir()}
	if _, err := a.updateDesktopNode("gone", func(rec *DesktopNodeRecord) { rec.Status = desktopNodeStatusReady }); err == nil {
		t.Fatal("update recreated a deleted desktop")
	}
	rec, err := a.insertDesktopNode(DesktopNodeRecord{
		ID: "dn_lab", Name: "lab", Mode: "ssh", Host: "10.0.0.8", User: "deploy", Status: desktopNodeStatusReady,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteDesktopNode(rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.updateDesktopNode(rec.ID, func(r *DesktopNodeRecord) {
		r.Status = desktopNodeStatusUpgrading
		r.Message = "agent 正在用最新代码升级 desktopd"
	}); err == nil {
		t.Fatal("a finished job wrote the deleted desktop back")
	}
	if !claimDesktopNodeJob("dn_live") {
		t.Fatal("first claim should succeed")
	}
	defer releaseDesktopNodeJob("dn_live")
	if claimDesktopNodeJob("dn_live") {
		t.Fatal("second claim should fail while the job is running")
	}
	releaseDesktopNodeJob("dn_live")
	if !claimDesktopNodeJob("dn_live") {
		t.Fatal("claim should succeed after release")
	}
	releaseDesktopNodeJob("dn_live")
}

func TestSettleDesktopNodeJobKeepsALiveUpgrade(t *testing.T) {
	records := []DesktopNodeRecord{
		{ID: "dn_dead", Status: desktopNodeStatusUpgrading, Host: "10.0.0.8"},
		{ID: "dn_live", Status: desktopNodeStatusUpgrading, Host: "10.0.0.9"},
		{ID: "dn_ok", Status: desktopNodeStatusReady, Host: "10.0.0.10"},
	}
	if !claimDesktopNodeJob("dn_live") {
		t.Fatal("claim")
	}
	defer releaseDesktopNodeJob("dn_live")
	settled, changed := settleDesktopNodeJobs(records)
	if !changed {
		t.Fatal("expected the dead job to be settled")
	}
	if settled[0].Status != desktopNodeStatusFailed || settled[0].Message == "" {
		t.Fatalf("dead job: %+v", settled[0])
	}
	if settled[1].Status != desktopNodeStatusUpgrading {
		t.Fatalf("live job was settled: %+v", settled[1])
	}
	if settled[2].Status != desktopNodeStatusReady {
		t.Fatalf("ready desktop changed: %+v", settled[2])
	}
}

func TestDesktopNodeFatalLeavesABlipRetryable(t *testing.T) {
	if desktopNodeFatal(fmt.Errorf("desktopd 不可达")) {
		t.Fatal("a dropped connection should be tried again")
	}
	if desktopNodeFatal(fmt.Errorf("desktopd 已升级，正在重新连接 Hub")) {
		t.Fatal("a reconnecting hub link should be tried again")
	}
	if desktopNodeFatal(fmt.Errorf("desktopd 已注册，正在重新连接 Hub")) {
		t.Fatal("a registered node still connecting should be tried again")
	}
	if !desktopNodeCapFull(fmt.Errorf("Hub 拒绝了桌面注册: 这个租户的节点数已到上限")) {
		t.Fatal("a full node cap should be recognized before another code is issued")
	}
	if desktopNodeCapFull(fmt.Errorf("Hub 没有这个接口")) {
		t.Fatal("a missing route is not a node cap")
	}
	if !desktopNodeFatal(fmt.Errorf("Hub 拒绝了桌面注册")) {
		t.Fatal("a hub rejection should stop the job")
	}
	if desktopNodeFatal(fmt.Errorf("Hub 拒绝了桌面注册: MaClawSrv 不可达")) {
		t.Fatal("the old unreachable wording kept retrying a missing route")
	}
	if !desktopNodeFatal(desktopNodeRegisterError{msg: desktopNodeHubRouteMessage}) {
		t.Fatal("a missing hub route should stop the job")
	}
	if got := desktopNodeHubCallError(desktopHubMissingRouteError{}); got != desktopNodeHubRouteMessage {
		t.Fatalf("list error = %q", got)
	}
	if err := desktopHubStatusError(http.StatusNotFound, []byte("404 page not found\n")); err == nil || err.Error() != "Hub 没有这个接口" {
		t.Fatalf("plain 404 = %v", err)
	}
	if err := desktopHubStatusError(http.StatusNotFound, []byte(`{}`)); err == nil || err.Error() != "Hub 没有这个接口" {
		t.Fatalf("empty json 404 = %v", err)
	}
	if err := desktopHubStatusError(http.StatusNotFound, []byte(`{"message":"bot not found"}`)); err == nil || err.Error() != "bot not found" {
		t.Fatalf("json 404 = %v", err)
	}
	if err := desktopHubStatusError(http.StatusBadGateway, []byte("<html>bad gateway</html>")); !desktopBotNotReached(err) {
		t.Fatalf("gateway page = %v", err)
	}
	if !desktopNodeFatal(desktopNodeRegisterError{msg: "desktopd 拒绝了访问令牌"}) {
		t.Fatal("a rejected token should stop the job")
	}
}
