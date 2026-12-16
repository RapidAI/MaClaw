package guiapp

// M8 的结论往上沉淀进人层（§9.3 路径一 / §9.6 验收）。
//
// 这一条以前只有正文、没有代码：M8 算出来的「产出清一色是文档」只留在当天
// 那张卡上，换个机器就没了 —— 而它说的正是「这个人怎么干活」（§2.3）。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 造一个「产出清一色是文档」的机层：两个写代码的项目，交出来的全是文档。
func sedimentTestProfile() BubaoUserProfile {
	return bubaoProfileBuild([]BubaoProfileProject{
		{
			Name:      "报表工具",
			Path:      "d:/work/报表工具",
			Kind:      "coding_dev",
			Artifacts: []string{"a.pdf", "b.md"},
			HasOutput: true,
		},
		{
			Name:      "论文初稿",
			Path:      "d:/work/论文初稿",
			Kind:      "coding_dev",
			Artifacts: []string{"c.md"},
			HasOutput: true,
		},
	}, "")
}

// M8 算出的产出形态要成为人层交付偏好的一条证据（§9.6 验收第一条）。
func TestBubaoProfileSedimentWritesTheArtifactShapeIntoDeliveryPreferences(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	profile := sedimentTestProfile()
	if written := app.bubaoProfileSedimentHumanLayer(profile); written == 0 {
		t.Fatal("nothing was sedimented into the human layer")
	}

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	dim, ok := user.ProfileDimension(model.GetProfile(), user.DimensionDeliveryPreferences)
	if !ok {
		t.Fatal("delivery preferences missing")
	}
	if got := dim.DisplayValue(); !strings.Contains(got, "产出清一色是文档") {
		t.Fatalf("delivery preferences = %q, want the artifact shape in there", got)
	}
	// 证据要带出处（§2.4 规矩一）：Source = pattern —— 机器算出来的模式，
	// 不是用户说的，也不是模型猜的。
	pattern := 0
	for _, ev := range dim.Evidence {
		if ev.Source == "pattern" {
			pattern++
		}
	}
	if pattern == 0 {
		t.Fatalf("no pattern evidence: %+v", dim.Evidence)
	}
}

// 沉淀进去的东西不许带项目名、目录（§4.6 隐私红线 / §9.6 验收第二条）。
//
// 这一条要有牙齿：主线本身可能就带着项目名（用户自己写的标签可以是任何
// 东西），那种主线整条不进人层。
func TestBubaoProfileSedimentKeepsProjectNamesOutOfTheHumanLayer(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	// 两个项目都带着用户自己写的标签「报表工具」—— 那一行正是项目名。
	profile := sedimentTestProfile()
	profile.Projects[0].Tags = []string{"报表工具"}
	profile.Projects[1].Tags = []string{"报表工具"}
	profile.Focus = "报表工具"
	if !bubaoProfileFocusCarriesProjectName(profile.Focus, profile.Projects) {
		t.Fatal("the focus carries a project name but the guard did not catch it")
	}
	app.bubaoProfileSedimentHumanLayer(profile)

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	for _, name := range user.DimensionNames {
		dim, ok := user.ProfileDimension(model.GetProfile(), name)
		if !ok {
			continue
		}
		for _, value := range append(append([]string{}, dim.Values...), dim.Value) {
			if value == "" {
				continue
			}
			if strings.Contains(value, "报表工具") || strings.Contains(value, "论文初稿") {
				t.Fatalf("dimension %s carries a project name: %q", name, value)
			}
			if user.ContainsLocalPath(value) {
				t.Fatalf("dimension %s carries a local path: %q", name, value)
			}
		}
		for _, ev := range dim.Evidence {
			if strings.Contains(ev.Observation, "报表工具") || strings.Contains(ev.Observation, "论文初稿") {
				t.Fatalf("dimension %s carries a project name in its evidence: %q", name, ev.Observation)
			}
			if user.ContainsLocalPath(ev.Observation) {
				t.Fatalf("dimension %s carries a local path in its evidence: %q", name, ev.Observation)
			}
		}
	}
	// 带项目名的主线整条不进人层（当前主线与目标这一维里不许有它）。
	goals, ok := user.ProfileDimension(model.GetProfile(), user.DimensionCurrentGoals)
	if ok {
		if got := goals.DisplayValue(); strings.Contains(got, "报表工具") {
			t.Fatalf("the focus carrying a project name went into the human layer: %q", got)
		}
	}
}

// 用户明说的话压过机器推断：用户确认过的那一维，沉淀整条跳过（§9.6 验收第三条）。
func TestBubaoProfileSedimentDoesNotTouchAUserConfirmedDimension(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.CorrectDimension(user.DimensionDeliveryPreferences, "给我 PDF"); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}
	before, _ := user.ProfileDimension(model.GetProfile(), user.DimensionDeliveryPreferences)
	evidenceBefore := len(before.Evidence)

	app.bubaoProfileSedimentHumanLayer(sedimentTestProfile())

	dim, ok := user.ProfileDimension(model.GetProfile(), user.DimensionDeliveryPreferences)
	if !ok {
		t.Fatal("delivery preferences missing")
	}
	if got := dim.DisplayValue(); strings.Contains(got, "产出清一色是文档") {
		t.Fatalf("the machine inference overwrote what the user said: %q", got)
	}
	// 机器推断整条不进用户确认过的那一维 —— 连证据都不补。
	if len(dim.Evidence) != evidenceBefore {
		t.Fatalf("evidence = %d, want %d —— 机器推断不该往用户确认过的那一维补证据", len(dim.Evidence), evidenceBefore)
	}
}

// off 模式：画像完全不参与，沉淀一个字都不许写（§18.1）。
func TestBubaoProfileSedimentIsRefusedWhenTheProfileIsOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "off")

	if written := app.bubaoProfileSedimentHumanLayer(sedimentTestProfile()); written != 0 {
		t.Fatalf("off mode sedimented %d values", written)
	}

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	dim, ok := user.ProfileDimension(model.GetProfile(), user.DimensionDeliveryPreferences)
	if !ok {
		t.Fatal("delivery preferences missing")
	}
	if got := dim.DisplayValue(); got != "" {
		t.Fatalf("off mode wrote a profile value: %q", got)
	}
}

// 幂等：同一条结论沉淀两次，值不会翻倍、置信度也不会被机器推断抬满。
func TestBubaoProfileSedimentIsIdempotent(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	profile := sedimentTestProfile()
	app.bubaoProfileSedimentHumanLayer(profile)

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	dim, _ := user.ProfileDimension(model.GetProfile(), user.DimensionDeliveryPreferences)
	first := dim.Confidence
	values := len(dim.Values)

	if written := app.bubaoProfileSedimentHumanLayer(profile); written != 0 {
		t.Fatalf("the second sedimentation wrote %d values", written)
	}

	dim, _ = user.ProfileDimension(model.GetProfile(), user.DimensionDeliveryPreferences)
	if len(dim.Values) != values {
		t.Fatalf("values = %v, want %d (the same conclusion was written twice)", dim.Values, values)
	}
	if dim.Confidence != first {
		t.Fatalf("confidence = %f, want %f (the machine inference kept reinforcing it)", dim.Confidence, first)
	}
}

// 过期的那一维要能被重新点亮。
//
// 过期不是删除（§15.3）：值还在、置信度归零、不进提示词。只看「值在不在」
// 的话，这一维就永远过期下去 —— 机器算出来的结论再也点不亮它。
func TestBubaoProfileSedimentRevivesAnExpiredDimension(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	// 这一维早过了 180 天的时效（交付偏好）。
	updated := time.Now().Add(-300 * 24 * time.Hour)
	deadline := updated.Add(180 * 24 * time.Hour)
	if err := model.SetDimension(user.DimensionDeliveryPreferences, user.Dimension{
		Values:     []string{"产出清一色是文档"},
		Value:      "产出清一色是文档",
		Confidence: 0.5,
		UpdatedAt:  updated,
		ExpiredAt:  &deadline,
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := model.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	if written := app.bubaoProfileSedimentHumanLayer(sedimentTestProfile()); written == 0 {
		t.Fatal("the expired dimension was not revived")
	}

	dim, _ := user.ProfileDimension(model.GetProfile(), user.DimensionDeliveryPreferences)
	if dim.IsExpired(time.Now(), user.DimensionTTL(user.DimensionDeliveryPreferences)) {
		t.Fatal("the dimension is still expired —— the machine conclusion never came back")
	}
}
