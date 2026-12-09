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
	if _, ok := bubaoParseBoardIntent("{\"facet\":\"whatever\",\"topic\":\"x\"}"); ok {
		t.Fatal("an unknown facet must be refused")
	}
	if _, ok := bubaoParseBoardIntent("no json here"); ok {
		t.Fatal("a reply without json must be refused")
	}
}

func TestBubaoParseBoardIntentDropsANegationWithoutASide(t *testing.T) {
	parsed, ok := bubaoParseBoardIntent("here you go: {\"facet\":\"total\",\"topic\":\"\",\"negated\":true}")
	if !ok {
		t.Fatal("a reply with prose around the object must still parse")
	}
	if parsed.Negated {
		t.Fatalf("a negated question needs a side: %+v", parsed)
	}
}
