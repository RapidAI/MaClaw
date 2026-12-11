package guiapp

// 边界：人层画像上云时不能带本机路径（§2.3 / §4.6 / §6 边界）。
//
// 人层是要上云的（跨端共享），机层是本机的（本机项目、产出、活跃度）。
// 两者混在一起 = 把这台机器上的目录结构发到云上去。

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// driveLetterPattern 是盘符形态的字符串（"C:\..." / "d:/..."）。
var driveLetterPattern = regexp.MustCompile(`(?i)[a-z]:[\\/]`)

// profileDocumentHasPathKey 说这份 JSON 里有没有路径类的键（任何层级）。
func profileDocumentHasPathKey(raw []byte) bool {
	var walk func(node any) bool
	walk = func(node any) bool {
		switch typed := node.(type) {
		case map[string]any:
			for key, value := range typed {
				lower := strings.ToLower(key)
				if lower == "path" || strings.HasSuffix(lower, "path") {
					return true
				}
				if walk(value) {
					return true
				}
			}
		case []any:
			for _, value := range typed {
				if walk(value) {
					return true
				}
			}
		}
		return false
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		// 解析不了就当不合格：这份文档不该有看不懂的结构。
		return true
	}
	return walk(decoded)
}

// 人层文档里只有人层的维度，没有本机路径，也没有机层的项目。
func TestProfileDocumentCarriesNoLocalPath(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	evidence := user.Evidence{Observation: "中文关键词命中: 简短", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionCommunicationStyle, "简短", evidence); err != nil {
		t.Fatal(err)
	}
	if err := model.UpdateDimension(user.DimensionPreferredLanguages, "Go", evidence); err != nil {
		t.Fatal(err)
	}

	document, err := profileSyncDocument(model, user.DesktopOwnerID)
	if err != nil {
		t.Fatal(err)
	}
	if profileDocumentHasPathKey(document) {
		t.Fatalf("the cloud document carries a path field: %s", document)
	}
	if driveLetterPattern.Match(document) {
		t.Fatalf("the cloud document carries a drive-letter path: %s", document)
	}

	// 文档里只能有人层的维度：机层的项目/产出/活跃度不许混进来。
	var decoded struct {
		Dimensions map[string]json.RawMessage `json:"dimensions"`
	}
	if err := json.Unmarshal(document, &decoded); err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, name := range user.DimensionNames {
		known[name] = true
	}
	for name := range decoded.Dimensions {
		if !known[name] {
			t.Fatalf("the cloud document carries an unknown dimension %q", name)
		}
	}
	if len(decoded.Dimensions) == 0 {
		t.Fatal("the cloud document carries no dimension at all")
	}
}
