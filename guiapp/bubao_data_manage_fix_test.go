package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

// 复审补的几条：修好的地方钉住，别退回去。

// Skill 的类型是从包内容推出来的：带 @ 是 address，其余是 zip。
//
// 装错类型比没装更坏（用户以为装上了，其实在装另一种东西），所以推的
// 口径要窄且可预期。
func TestBubaoSkillTypeForValue(t *testing.T) {
	if got := bubaoSkillTypeForValue("superpowers@superpowers-marketplace"); got != "address" {
		t.Fatalf("address value = %q", got)
	}
	if got := bubaoSkillTypeForValue("C:/tmp/my-skill.zip"); got != "zip" {
		t.Fatalf("zip value = %q", got)
	}
	if got := bubaoSkillTypeForValue("  my-skill.zip  "); got != "zip" {
		t.Fatalf("trimmed zip value = %q", got)
	}
}

// 知识库的资料类型是固定词表：分类不是类型。
//
// 分类当类型塞进去，后端会归成 conversation —— 存出来的东西和用户在面板
// 上存的不是一个类，去重也对不上（内容哈希里带着类型）。
func TestKnowledgeSourceKindForBubao(t *testing.T) {
	if got := knowledgeSourceKindForBubao(map[string]interface{}{"kind": "markdown"}); got != knowledge.SourceKindMarkdown {
		t.Fatalf("kind = %q", got)
	}
	if got := knowledgeSourceKindForBubao(nil); got != knowledge.SourceKindText {
		t.Fatalf("default kind = %q", got)
	}
	req := knowledgeTextSaveRequestForBubao("正文内容", "", "笔记", knowledgeSourceKindForBubao(nil), nil)
	if req.Kind != knowledge.SourceKindText {
		t.Fatalf("kind = %q", req.Kind)
	}
	if req.TopicHint != "笔记" {
		t.Fatalf("topic hint = %q", req.TopicHint)
	}
	if req.Title != "正文内容" {
		t.Fatalf("title = %q", req.Title)
	}
}

// 知识库的读身份由后端统一裁决：空的过滤＝这个人的整个库。
//
// 自己设 IncludeEmptyOwner / OwnerLineage 是白设 —— normalizeKnowledgeListOptions
// 会把它们改成成员制口径。这条钉住「不要自己设」。
func TestKnowledgeListOptionsForBubaoLeavesIdentityToTheBackend(t *testing.T) {
	opts := knowledgeListOptionsForBubao()
	if opts.IncludeEmptyOwner {
		t.Fatalf("IncludeEmptyOwner is set here, but the backend overrides it")
	}
	if opts.OwnerLineage {
		t.Fatalf("OwnerLineage is set here, but the backend overrides it")
	}
	if opts.OwnerID != "" {
		t.Fatalf("OwnerID is set here, but the backend resolves the desktop identity")
	}
}

// 改任务信息：名字不能被丢掉。
//
// 弹窗里有一栏「名字」，用户改了它，后端就得真的改 —— 收了请求却不用，
// 然后回一句「改好了」，那是拿没改当改了。
func TestBubaoTaskEditPlanCarriesTheName(t *testing.T) {
	plan, err := bubaoTaskEditPlan(BubaoDataWriteRequest{Name: "新名字"}, bubaoTaskState{Name: "旧名字"})
	if err != nil {
		t.Fatalf("plan error: %v", err)
	}
	if plan.Rename != "新名字" {
		t.Fatalf("rename = %q", plan.Rename)
	}
}

// 模型那对是一对：只给一头就说清楚还差一个。
//
// 补齐另一半更坏：模型是配着服务商走的，拿上一个服务商的模型配上新的
// 服务商，钉出来的是个不搭的组合。而空的那半直接送过去，后端会当成
// 「清掉」这个任务钉的模型 —— 那是把用户没打算改的东西抹了。
func TestBubaoTaskEditPlanKeepsTheModelPairTogether(t *testing.T) {
	cur := bubaoTaskState{Provider: "官方", Model: "auto"}
	if _, err := bubaoTaskEditPlan(BubaoDataWriteRequest{Model: "别的模型"}, cur); err == nil {
		t.Fatalf("a model without its provider was accepted")
	}
	if _, err := bubaoTaskEditPlan(BubaoDataWriteRequest{Provider: "别的服务商"}, cur); err == nil {
		t.Fatalf("a provider without its model was accepted")
	}
	plan, err := bubaoTaskEditPlan(BubaoDataWriteRequest{Provider: "官方", Model: "别的模型"}, cur)
	if err != nil {
		t.Fatalf("plan error: %v", err)
	}
	if plan.Provider != "官方" || plan.Model != "别的模型" {
		t.Fatalf("pair = %q/%q", plan.Provider, plan.Model)
	}
}

// 远端目标那组：缺的从现状补齐。
//
// 只改端口就只送端口 —— 后端把主机、用户名、远程目录从现状补上，改的
// 是那一件活现在就在的那台机器，不是别的。
func TestBubaoTaskEditPlanFillsTheRemoteTargetFromNow(t *testing.T) {
	cur := bubaoTaskState{
		SSHHost:    "192.168.1.201",
		SSHUser:    "root",
		SSHPort:    22,
		SSHWorkDir: "/srv/data",
	}
	plan, err := bubaoTaskEditPlan(BubaoDataWriteRequest{SSHPort: 2222}, cur)
	if err != nil {
		t.Fatalf("plan error: %v", err)
	}
	if plan.SSHHost != "192.168.1.201" || plan.SSHUser != "root" || plan.SSHWorkDir != "/srv/data" {
		t.Fatalf("remote target = %q/%q/%q", plan.SSHHost, plan.SSHUser, plan.SSHWorkDir)
	}
	if plan.SSHPort != 2222 {
		t.Fatalf("port = %d", plan.SSHPort)
	}
}

// 远端目标缺一不可：补不齐就说清楚，不猜。
func TestBubaoTaskEditPlanRejectsAnIncompleteRemoteTarget(t *testing.T) {
	if _, err := bubaoTaskEditPlan(BubaoDataWriteRequest{SSHHost: "192.168.1.202"}, bubaoTaskState{}); err == nil {
		t.Fatalf("a remote target without user and directory was accepted")
	}
}

// 和现在一模一样的远端目标不改：用户把某一栏清空，说的多半是
// 「那一栏别动」，不是「把它删掉」。
func TestBubaoTaskEditPlanSkipsAnUnchangedRemoteTarget(t *testing.T) {
	cur := bubaoTaskState{SSHHost: "192.168.1.201", SSHUser: "root", SSHPort: 22, SSHWorkDir: "/srv/data"}
	plan, err := bubaoTaskEditPlan(BubaoDataWriteRequest{SSHHost: "", SSHUser: "root", SSHPort: 22, SSHWorkDir: "/srv/data"}, cur)
	if err != nil {
		t.Fatalf("plan error: %v", err)
	}
	if !plan.Empty() {
		t.Fatalf("an unchanged remote target was planned as a change: %+v", plan)
	}
}

// 什么都没送就说没什么要改的。
func TestBubaoTaskEditPlanIsEmptyWithoutAChange(t *testing.T) {
	plan, err := bubaoTaskEditPlan(BubaoDataWriteRequest{}, bubaoTaskState{Provider: "官方", Model: "auto"})
	if err != nil {
		t.Fatalf("plan error: %v", err)
	}
	if !plan.Empty() {
		t.Fatalf("an empty request planned a change: %+v", plan)
	}
}
