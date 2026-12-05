package guiapp

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// The team-wide 搜索引擎 setting: one set of paid search-engine API keys
// (Brave / Serper / TinyFish / Tavily / 元宝搜索) every bot of the team
// shares. The keys live on the Hub, so a bot that runs on the cloud and a
// bot that runs on this computer search the same way.
//
// A stored key never travels back to the frontend. The Hub answers with
// has_api_key only, and the view types below have no field a key could
// ride in, so the answer is dropped even if a Hub echoes one.

// BotSearchEngineView is one engine as the settings tab shows it.
type BotSearchEngineView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Priority  int    `json:"priority"`
	Transport string `json:"transport"`
	NeedsKey  bool   `json:"needs_api_key"`
	HasKey    bool   `json:"has_api_key"`
}

// BotSearchEnginesView is the team's whole search-engine setting.
type BotSearchEnginesView struct {
	Preset           string                `json:"preset"`
	Mode             string                `json:"mode"`
	Engines          []BotSearchEngineView `json:"engines"`
	DefaultEngineIDs []string              `json:"default_engine_ids"`
}

// BotSearchEngineSave is one engine on its way to the Hub. An empty
// APIKey keeps the key the Hub already stores for that engine.
type BotSearchEngineSave struct {
	ID       string `json:"id"`
	Enabled  bool   `json:"enabled"`
	Priority int    `json:"priority"`
	APIKey   string `json:"api_key"`
}

// SaveBotSearchEnginesRequest is what the settings tab sends on save.
type SaveBotSearchEnginesRequest struct {
	Engines              []BotSearchEngineSave `json:"engines"`
	ClearAPIKeyEngineIDs []string              `json:"clear_api_key_engine_ids"`
}

// botSearchEnginesPath is the team-wide search-engine route on the Hub.
const botSearchEnginesPath = "/api/v1/bots/search-engines"

// botSearchEnginesTestPath is the route that probes one engine. The Hub
// runs the probe because the Hub is where the key lives.
const botSearchEnginesTestPath = "/api/v1/bots/search-engines/test"

// BotSearchEngineTestRequest asks the Hub to probe one engine. An empty
// APIKey tests the key the Hub already stores for that engine.
type BotSearchEngineTestRequest struct {
	EngineID string `json:"engine_id"`
	APIKey   string `json:"api_key,omitempty"`
	Query    string `json:"query,omitempty"`
}

// BotSearchEngineTestResult is the outcome of one probe. It reports whether
// the key worked; the key itself never appears here.
type BotSearchEngineTestResult struct {
	EngineID       string `json:"engine_id"`
	Name           string `json:"name"`
	Transport      string `json:"transport"`
	OK             bool   `json:"ok"`
	DurationMS     int64  `json:"duration_ms"`
	ResultCount    int    `json:"result_count"`
	RetryCount     int    `json:"retry_count,omitempty"`
	Message        string `json:"message,omitempty"`
	Error          string `json:"error,omitempty"`
	PreviewTitle   string `json:"preview_title,omitempty"`
	PreviewURL     string `json:"preview_url,omitempty"`
	PreviewSnippet string `json:"preview_snippet,omitempty"`
}

// TestBotSearchEngine probes one paid engine on the Hub so the person can
// see that the key works. A typed key is tested before it is saved; an
// empty key tests the one the Hub already stores.
//
// The Hub holds the key, so the probe runs there: the request carries the
// key to the Hub and only the outcome comes back.
func (a *App) TestBotSearchEngine(req BotSearchEngineTestRequest) (BotSearchEngineTestResult, error) {
	if a == nil {
		return BotSearchEngineTestResult{}, errDesktopBotUnavailable
	}
	body := BotSearchEngineTestRequest{
		EngineID: strings.TrimSpace(req.EngineID),
		APIKey:   strings.TrimSpace(req.APIKey),
		Query:    strings.TrimSpace(req.Query),
	}
	if body.EngineID == "" {
		return BotSearchEngineTestResult{}, fmt.Errorf("engine id is required")
	}
	var out BotSearchEngineTestResult
	// The probe itself may take up to thirty seconds, so the call waits
	// longer than an ordinary settings round trip.
	if err := a.desktopBotCall(context.Background(), http.MethodPost, botSearchEnginesTestPath, body, &out, 60*time.Second); err != nil {
		return BotSearchEngineTestResult{}, redactBotSearchEngineKeys(err, []BotSearchEngineSave{{ID: body.EngineID, APIKey: body.APIKey}})
	}
	return out, nil
}

// GetBotSearchEngines reads the team's search-engine setting: which
// engines exist, which of them need a key, and which already have one.
func (a *App) GetBotSearchEngines() (BotSearchEnginesView, error) {
	if a == nil {
		return BotSearchEnginesView{}, errDesktopBotUnavailable
	}
	var out BotSearchEnginesView
	if err := a.desktopBotCall(context.Background(), http.MethodGet, botSearchEnginesPath, nil, &out, 15*time.Second); err != nil {
		return BotSearchEnginesView{}, err
	}
	return botSearchEnginesView(out), nil
}

// SetBotSearchEngines saves the team's search-engine setting on the Hub.
// An engine whose api_key is empty keeps the key the Hub already stores;
// only the ids in ClearAPIKeyEngineIDs lose theirs.
func (a *App) SetBotSearchEngines(req SaveBotSearchEnginesRequest) (BotSearchEnginesView, error) {
	if a == nil {
		return BotSearchEnginesView{}, errDesktopBotUnavailable
	}
	body := SaveBotSearchEnginesRequest{
		Engines:              make([]BotSearchEngineSave, 0, len(req.Engines)),
		ClearAPIKeyEngineIDs: make([]string, 0, len(req.ClearAPIKeyEngineIDs)),
	}
	for _, engine := range req.Engines {
		body.Engines = append(body.Engines, BotSearchEngineSave{
			ID:       strings.TrimSpace(engine.ID),
			Enabled:  engine.Enabled,
			Priority: engine.Priority,
			APIKey:   strings.TrimSpace(engine.APIKey),
		})
	}
	for _, id := range req.ClearAPIKeyEngineIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			body.ClearAPIKeyEngineIDs = append(body.ClearAPIKeyEngineIDs, trimmed)
		}
	}
	var out BotSearchEnginesView
	if err := a.desktopBotCall(context.Background(), http.MethodPut, botSearchEnginesPath, body, &out, 15*time.Second); err != nil {
		return BotSearchEnginesView{}, redactBotSearchEngineKeys(err, body.Engines)
	}
	return botSearchEnginesView(out), nil
}

// botSearchEnginesView names every engine. webSearchEngineName is the same
// name table the local 搜索设置 dialog shows, so an engine reads the same
// in both places; the Hub's own name answers for an engine id the table
// does not know yet.
func botSearchEnginesView(view BotSearchEnginesView) BotSearchEnginesView {
	if view.Engines == nil {
		view.Engines = []BotSearchEngineView{}
	}
	for i := range view.Engines {
		id := strings.TrimSpace(view.Engines[i].ID)
		if name := webSearchEngineName(id); name != id {
			view.Engines[i].Name = name
			continue
		}
		if strings.TrimSpace(view.Engines[i].Name) == "" {
			view.Engines[i].Name = id
		}
	}
	return view
}

// botSearchEngineError keeps the Hub error's identity (errors.As still
// finds a *desktopCodedError) while hiding a key the Hub echoed back.
type botSearchEngineError struct {
	err error
	msg string
}

func (e *botSearchEngineError) Error() string { return e.msg }

func (e *botSearchEngineError) Unwrap() error { return e.err }

// redactBotSearchEngineKeys removes a submitted API key from the error
// text. A key must not travel back into a toast or a chat log.
func redactBotSearchEngineKeys(err error, engines []BotSearchEngineSave) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	redacted := text
	for _, engine := range engines {
		if engine.APIKey == "" {
			continue
		}
		redacted = localrelay.RedactSecret(redacted, engine.APIKey)
	}
	if redacted == text {
		return err
	}
	return &botSearchEngineError{err: err, msg: redacted}
}
