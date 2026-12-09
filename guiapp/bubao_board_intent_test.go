package guiapp

import (
	"context"
	"net/http"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func withStubbedBoardIntentModel(t *testing.T, reply string, err error) {
	t.Helper()
	origAsk := bubaoBoardIntentAskLLM
	origConfig := bubaoBoardIntentConfig
	t.Cleanup(func() {
		bubaoBoardIntentAskLLM = origAsk
		bubaoBoardIntentConfig = origConfig
	})
	bubaoBoardIntentConfig = func(a *App) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{}, true
	}
	bubaoBoardIntentAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client) (string, error) {
		return reply, err
	}
}

func TestBubaoAnalyzeBoardIntentReadsTheModel(t *testing.T) {
	withStubbedBoardIntentModel(t, "{\"facet\":\"done\",\"topic\":\"天气\",\"negated\":true}", nil)
	result := (&App{}).BubaoAnalyzeBoardIntent(BubaoBoardIntentRequest{Text: "还有几个天气相关的没做完?"})
	if !result.Used {
		t.Fatalf("model reading was not used: %+v", result)
	}
	if result.Facet != "done" || result.Topic != "天气" || !result.Negated {
		t.Fatalf("unexpected reading: %+v", result)
	}
}

func TestBubaoAnalyzeBoardIntentKeepsTheHostWhenTheModelIsSilent(t *testing.T) {
	withStubbedBoardIntentModel(t, "", nil)
	result := (&App{}).BubaoAnalyzeBoardIntent(BubaoBoardIntentRequest{Text: "有几个任务?"})
	if result.Used {
		t.Fatalf("an empty reply must not be used: %+v", result)
	}
	if result.Facet != "total" {
		t.Fatalf("unexpected facet: %+v", result)
	}
}

func TestBubaoAnalyzeBoardIntentKeepsTheHostWithoutAModel(t *testing.T) {
	orig := bubaoBoardIntentConfig
	t.Cleanup(func() { bubaoBoardIntentConfig = orig })
	bubaoBoardIntentConfig = func(a *App) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{}, false
	}
	result := (&App{}).BubaoAnalyzeBoardIntent(BubaoBoardIntentRequest{Text: "有几个任务?"})
	if result.Used {
		t.Fatalf("without a model the host reading stands: %+v", result)
	}
	if result.Reason == "" {
		t.Fatalf("a missing model must be explained: %+v", result)
	}
}

func TestBubaoParseBoardIntentRefusesAnUnknownFacet(t *testing.T) {
	if _, ok := bubaoParseBoardIntent("{\"facet\":\"whatever\",\"topic\":\"x\"}", nil); ok {
		t.Fatal("an unknown facet must be refused")
	}
	if _, ok := bubaoParseBoardIntent("no json here", nil); ok {
		t.Fatal("a reply without json must be refused")
	}
}

func TestBubaoParseBoardIntentDropsANegationWithoutASide(t *testing.T) {
	parsed, ok := bubaoParseBoardIntent("here you go: {\"facet\":\"total\",\"topic\":\"\",\"negated\":true}", nil)
	if !ok {
		t.Fatal("a reply with prose around the object must still parse")
	}
	if parsed.Negated {
		t.Fatalf("a negated question needs a side: %+v", parsed)
	}
}

// The model picks rows, but it does not get to invent them: a name that is
// not on the board is dropped, and the survivors come back in the board's
// own spelling so the host counts exactly those rows.
func TestBubaoParseBoardIntentKeepsOnlyRowsThatAreOnTheBoard(t *testing.T) {
	allowed := []string{"开发一个贪吃蛇游戏，c++", "北京天气", "北京天气，生成pdf"}
	parsed, ok := bubaoParseBoardIntent(
		`{"facet":"total","topic":"编程","negated":false,"matched":["开发一个贪吃蛇游戏，c++","没听过的任务"]}`,
		allowed)
	if !ok {
		t.Fatal("a reply with a row list must still parse")
	}
	if len(parsed.Matched) != 1 || parsed.Matched[0] != "开发一个贪吃蛇游戏，c++" {
		t.Fatalf("matched = %#v, want only the row that is really on the board", parsed.Matched)
	}
}

// The model may answer in a different case or with stray spaces: the row it
// meant still has to be counted.
func TestBubaoParseBoardIntentMatchesRowsLooselyButCountsThemExactly(t *testing.T) {
	allowed := []string{"北京天气，生成pdf"}
	parsed, ok := bubaoParseBoardIntent(
		`{"facet":"total","topic":"北京天气","negated":false,"matched":["  北京天气，生成pdf  "]}`,
		allowed)
	if !ok {
		t.Fatal("a reply with a row list must still parse")
	}
	if len(parsed.Matched) != 1 || parsed.Matched[0] != "北京天气，生成pdf" {
		t.Fatalf("matched = %#v, want the board's own spelling", parsed.Matched)
	}
}

