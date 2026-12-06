package botmgmt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

// The search engines a bot may use are a team-wide setting of the MBot team,
// not a per-bot one: the owner stores the paid API keys once in the MBot
// settings and every bot of that team searches with them (2026-12-05,
// user-decided). The Hub owns the engine catalog, so transport and base URL
// always come from the catalog and never from the request: a crafted request
// must not be able to point a paid key at another endpoint.

// WebSearchEngineView is one search engine as the MBot settings show it. The
// stored API key never appears here; an engine only reports whether it has one.
type WebSearchEngineView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Enabled     bool   `json:"enabled"`
	Priority    int    `json:"priority"`
	Transport   string `json:"transport"`
	NeedsAPIKey bool   `json:"needs_api_key"`
	HasAPIKey   bool   `json:"has_api_key"`
}

// WebSearchSettingsView is the team-wide search-engine setting of one owner.
type WebSearchSettingsView struct {
	Preset           string                `json:"preset"`
	Mode             string                `json:"mode"`
	Engines          []WebSearchEngineView `json:"engines"`
	DefaultEngineIDs []string              `json:"default_engine_ids"`
}

// OwnerWebSearchStrategy returns the owner's stored team-wide strategy, or
// websearch.DefaultMBotSearchStrategy() when nothing is stored yet.
func (s *Service) OwnerWebSearchStrategy(ctx context.Context, tenantID, ownerUserID string) (corelib.WebSearchStrategy, error) {
	if s == nil {
		return corelib.WebSearchStrategy{}, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return corelib.WebSearchStrategy{}, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	rec, err := s.loadForUser(ctx, tenantID, ownerUserID)
	if err != nil {
		return corelib.WebSearchStrategy{}, err
	}
	return storedOwnerWebSearchStrategy(rec, ownerUserID), nil
}

// OwnerWebSearchSettings returns the team-wide search-engine setting as the
// MBot settings show it. The stored API keys never leave the Hub this way.
func (s *Service) OwnerWebSearchSettings(ctx context.Context, tenantID, ownerUserID string) (WebSearchSettingsView, error) {
	if s == nil {
		return WebSearchSettingsView{}, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return WebSearchSettingsView{}, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	rec, err := s.loadForUser(ctx, tenantID, ownerUserID)
	if err != nil {
		return WebSearchSettingsView{}, err
	}
	return webSearchSettingsView(storedOwnerWebSearchStrategy(rec, ownerUserID)), nil
}

// SetOwnerWebSearchStrategy validates, stores and pushes the owner's strategy.
// It returns the stored strategy.
//
// An engine's API key is optional: an empty key keeps the stored one, a
// present key replaces it, and clearAPIKeyEngineIDs removes it. Engines the
// client omits keep their stored key and are disabled. The result is
// normalized with websearch.NormalizeWebSearchStrategy before it is stored.
func (s *Service) SetOwnerWebSearchStrategy(ctx context.Context, tenantID, ownerUserID string, strategy corelib.WebSearchStrategy, clearAPIKeyEngineIDs []string) (corelib.WebSearchStrategy, error) {
	if s == nil || s.System == nil {
		return corelib.WebSearchStrategy{}, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return corelib.WebSearchStrategy{}, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		s.mu.Unlock()
		return corelib.WebSearchStrategy{}, err
	}
	stored := storedOwnerWebSearchStrategy(rec, ownerUserID)
	merged, err := mergeOwnerWebSearchStrategy(stored, strategy, clearAPIKeyEngineIDs)
	if err != nil {
		s.mu.Unlock()
		return corelib.WebSearchStrategy{}, err
	}
	normalized, err := websearch.NormalizeWebSearchStrategy(merged)
	if err != nil {
		s.mu.Unlock()
		return corelib.WebSearchStrategy{}, fmt.Errorf("%w: %s", ErrInvalidInput, err.Error())
	}
	if rec.OwnerWebSearchStrategy == nil {
		rec.OwnerWebSearchStrategy = map[string]corelib.WebSearchStrategy{}
	}
	rec.OwnerWebSearchStrategy[ownerUserID] = normalized
	if err := s.save(ctx, tenantID, rec); err != nil {
		s.mu.Unlock()
		return corelib.WebSearchStrategy{}, err
	}
	s.mu.Unlock()
	// The bot runtime may be offline. The setting is durable in the Hub
	// record, and the next bot turn pushes it again.
	if pushErr := s.pushOwnerWebSearchStrategy(ctx, tenantID, ownerUserID, ""); pushErr != nil {
		log.Printf("[hub-bot] web search strategy push failed tenant=%q user=%q err=%v", tenantID, ownerUserID, pushErr)
	}
	return normalized, nil
}

// EnsureOwnerWebSearchStrategy pushes the owner's stored strategy into the bot
// runtime when it changed since the last push. The dispatch path calls it so
// a runtime that was offline when the setting was saved catches up.
func (s *Service) EnsureOwnerWebSearchStrategy(ctx context.Context, tenantID, ownerUserID string) error {
	return s.EnsureOwnerWebSearchStrategyForNode(ctx, tenantID, ownerUserID, "")
}

// EnsureOwnerWebSearchStrategyForNode is EnsureOwnerWebSearchStrategy for one
// node srv. An empty nodeID means the tenant's public MaClawSrv.
func (s *Service) EnsureOwnerWebSearchStrategyForNode(ctx context.Context, tenantID, ownerUserID, nodeID string) error {
	if s == nil || s.System == nil {
		return nil
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return nil
	}
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	strategy, ok := rec.OwnerWebSearchStrategy[ownerUserID]
	if !ok || len(strategy.Engines) == 0 {
		return nil
	}
	stamp := ownerWebSearchFingerprint(strategy)
	if strings.TrimSpace(rec.OwnerWebSearchPushed[ownerUserID]) == stamp {
		return nil
	}
	return s.pushOwnerWebSearchStrategy(ctx, tenantID, ownerUserID, nodeID)
}

// pushOwnerWebSearchStrategy writes the owner's strategy into the bot runtime's
// app_config, exactly like the owner LLM push does. A failure is reported to
// the caller; the settings request itself still succeeds.
func (s *Service) pushOwnerWebSearchStrategy(ctx context.Context, tenantID, ownerUserID, nodeID string) error {
	if s == nil || s.System == nil {
		return ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	strategy, ok := rec.OwnerWebSearchStrategy[ownerUserID]
	if !ok || len(strategy.Engines) == 0 {
		return nil
	}
	dest := rec
	if node := strings.TrimSpace(nodeID); node != "" {
		view, ok := nodeView(rec, node)
		if !ok {
			return fmt.Errorf("%w: this node has no srv", ErrSrv)
		}
		dest = view
	}
	principal := findPrincipal(dest.Principals, ownerUserID)
	if principal == nil || strings.TrimSpace(principal.UserID) == "" || strings.TrimSpace(principal.TenantID) == "" {
		return fmt.Errorf("%w: MBot account is not provisioned yet", ErrSrv)
	}
	path := "/api/v1/admin/tenants/" + url.PathEscape(principal.TenantID) + "/users/" + url.PathEscape(principal.UserID) + "/config"
	var current struct {
		AppConfig map[string]any `json:"app_config"`
	}
	if err := s.doAdmin(ctx, dest, http.MethodGet, path, nil, &current); err != nil {
		return fmt.Errorf("%w: read bot web search config: %s", ErrSrv, err.Error())
	}
	if current.AppConfig == nil {
		current.AppConfig = map[string]any{}
	}
	// Only this one key is written. Every other app_config key stays as the
	// runtime had it.
	current.AppConfig["web_search_strategy"] = strategy
	if err := s.doAdmin(ctx, dest, http.MethodPut, path, map[string]any{"app_config": current.AppConfig}, nil); err != nil {
		return fmt.Errorf("%w: write bot web search config: %s", ErrSrv, err.Error())
	}
	return s.markOwnerWebSearchPushed(ctx, tenantID, ownerUserID, ownerWebSearchFingerprint(strategy))
}

// markOwnerWebSearchPushed records the fingerprint of the strategy that the
// runtime now has. A strategy stored while this push was in flight keeps its
// own fingerprint, so the next turn pushes it again.
func (s *Service) markOwnerWebSearchPushed(ctx context.Context, tenantID, ownerUserID, stamp string) error {
	if strings.TrimSpace(stamp) == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return err
	}
	strategy, ok := rec.OwnerWebSearchStrategy[strings.TrimSpace(ownerUserID)]
	if !ok || ownerWebSearchFingerprint(strategy) != stamp {
		return nil
	}
	if rec.OwnerWebSearchPushed == nil {
		rec.OwnerWebSearchPushed = map[string]string{}
	}
	rec.OwnerWebSearchPushed[strings.TrimSpace(ownerUserID)] = stamp
	return s.save(ctx, tenantID, rec)
}

// storedOwnerWebSearchStrategy is the owner's stored strategy, or the MBot
// default when that owner never saved one.
func storedOwnerWebSearchStrategy(rec record, ownerUserID string) corelib.WebSearchStrategy {
	ownerUserID = strings.TrimSpace(ownerUserID)
	if strategy, ok := rec.OwnerWebSearchStrategy[ownerUserID]; ok && len(strategy.Engines) > 0 {
		return strategy
	}
	return websearch.DefaultMBotSearchStrategy()
}

// mergeOwnerWebSearchStrategy folds one request into the stored strategy.
// The stored strategy owns the fallback settings (preset, mode, browser
// fallback); the request owns the engine list, the enabled flags and the keys.
func mergeOwnerWebSearchStrategy(stored, requested corelib.WebSearchStrategy, clearAPIKeyEngineIDs []string) (corelib.WebSearchStrategy, error) {
	out := stored
	if preset := strings.TrimSpace(requested.Preset); preset != "" {
		out.Preset = preset
	}
	if mode := strings.TrimSpace(requested.Mode); mode != "" {
		out.Mode = mode
	}
	clear := map[string]bool{}
	for _, raw := range clearAPIKeyEngineIDs {
		id := strings.ToLower(strings.TrimSpace(raw))
		if id == "" {
			continue
		}
		if !webSearchEngineMayClearKey(id) {
			return corelib.WebSearchStrategy{}, fmt.Errorf("%w: cannot clear API key for web search engine %q", ErrInvalidInput, id)
		}
		clear[id] = true
	}
	storedKeys := map[string]string{}
	for _, engine := range stored.Engines {
		storedKeys[strings.ToLower(strings.TrimSpace(engine.ID))] = strings.TrimSpace(engine.APIKey)
	}
	seen := map[string]bool{}
	engines := make([]corelib.WebSearchEngineConfig, 0, len(requested.Engines))
	for _, engine := range requested.Engines {
		id := strings.ToLower(strings.TrimSpace(engine.ID))
		if id == "" {
			continue
		}
		if seen[id] {
			return corelib.WebSearchStrategy{}, fmt.Errorf("%w: duplicate web search engine %q", ErrInvalidInput, id)
		}
		seen[id] = true
		info, ok := websearch.EngineInfoFor(id)
		if !ok {
			return corelib.WebSearchStrategy{}, fmt.Errorf("%w: unknown web search engine %q", ErrInvalidInput, id)
		}
		key := strings.TrimSpace(engine.APIKey)
		if key == "" {
			// An empty key keeps the stored one: a client that only flips a
			// switch must not erase a secret it cannot read.
			key = storedKeys[id]
		}
		if clear[id] {
			key = ""
		}
		engines = append(engines, corelib.WebSearchEngineConfig{
			ID:       id,
			Enabled:  engine.Enabled,
			Priority: engine.Priority,
			// Transport and base URL are server-owned. The base URL stays
			// empty here so the catalog value is restored by the
			// normalization.
			Transport: info.Transport,
			APIKey:    key,
		})
	}
	// An engine the client omitted keeps its stored key and is disabled.
	for _, engine := range stored.Engines {
		id := strings.ToLower(strings.TrimSpace(engine.ID))
		if id == "" || seen[id] {
			continue
		}
		transport := engine.Transport
		if info, ok := websearch.EngineInfoFor(id); ok {
			transport = info.Transport
		}
		key := storedKeys[id]
		if clear[id] {
			key = ""
		}
		engines = append(engines, corelib.WebSearchEngineConfig{
			ID:        id,
			Enabled:   false,
			Priority:  1000 + len(engines),
			Transport: transport,
			APIKey:    key,
		})
	}
	out.Engines = engines
	return out, nil
}

// webSearchEngineMayClearKey reports whether one engine may lose its stored
// key. Only a paid engine of the MBot catalog has a key to clear.
func webSearchEngineMayClearKey(id string) bool {
	if !websearch.EngineNeedsAPIKey(id) {
		return false
	}
	for _, allowed := range websearch.MBotSearchEngineIDs() {
		if strings.ToLower(strings.TrimSpace(allowed)) == id {
			return true
		}
	}
	return false
}

// WebSearchEngineTestResult is the outcome of one engine probe. It reports
// whether the key worked and shows a sample result; it never carries the
// key itself.
type WebSearchEngineTestResult struct {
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

// ownerWebSearchProbe probes one engine. It is a variable so a test can
// answer without reaching a provider.
var ownerWebSearchProbe = websearch.ProbeWebSearchEngineCtx

// SetOwnerWebSearchProbeForTest replaces the engine probe so a test in
// another package can answer without reaching a provider. It returns the
// function that restores the previous probe. Production code never calls
// it.
func SetOwnerWebSearchProbeForTest(probe func(ctx context.Context, query string, maxResults int, engine corelib.WebSearchEngineConfig, humanAssist bool) (websearch.SearchResponse, error)) func() {
	previous := ownerWebSearchProbe
	if probe != nil {
		ownerWebSearchProbe = probe
	}
	return func() { ownerWebSearchProbe = previous }
}

// TestOwnerWebSearchEngine probes one paid engine with the owner's key so
// the settings can prove the key works before a bot relies on it.
//
// The probe runs on the Hub because the Hub is where the key lives: the
// frontend only ever learns whether a key exists, so it cannot test a
// saved key by itself. A typed key wins over the stored one, so a key can
// be tested before it is saved.
//
// A free engine is refused: it searches through the bot desktop network, so
// a probe from the Hub would test the Hub's network instead of the bot's.
//
// A rejected key is data, not a failed request: the result carries ok
// false and the redacted reason, and the error stays nil.
func (s *Service) TestOwnerWebSearchEngine(ctx context.Context, tenantID, ownerUserID, engineID, apiKey, query string) (WebSearchEngineTestResult, error) {
	if s == nil || s.System == nil {
		return WebSearchEngineTestResult{}, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return WebSearchEngineTestResult{}, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	engineID = strings.ToLower(strings.TrimSpace(engineID))
	info, ok := websearch.EngineInfoFor(engineID)
	if !ok {
		return WebSearchEngineTestResult{}, fmt.Errorf("%w: unknown web search engine %q", ErrInvalidInput, engineID)
	}
	// Only a paid engine of the MBot catalog runs with an API key. A free
	// one has no key to prove, and the Hub cannot reach the bot network.
	if !webSearchEngineMayClearKey(engineID) {
		return WebSearchEngineTestResult{}, fmt.Errorf("%w: %s does not use an API key", ErrInvalidInput, info.Name)
	}
	key := strings.TrimSpace(apiKey)
	if key == "" {
		key = s.storedOwnerWebSearchEngineKey(ctx, tenantID, ownerUserID, engineID)
	}
	if key == "" {
		return WebSearchEngineTestResult{}, fmt.Errorf("%w: %s has no API key yet", ErrInvalidInput, info.Name)
	}
	engine := corelib.WebSearchEngineConfig{
		ID:        engineID,
		Enabled:   true,
		Priority:  1,
		Transport: info.Transport,
		APIKey:    key,
		// The base URL stays empty: the catalog owns it, so a crafted
		// request cannot point the probe at another endpoint.
	}
	probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	started := time.Now()
	response, probeErr := ownerWebSearchProbe(probeCtx, ownerWebSearchTestQuery(engineID, query), 3, engine, false)
	result := WebSearchEngineTestResult{
		EngineID:    engineID,
		Name:        info.Name,
		Transport:   info.Transport,
		DurationMS:  time.Since(started).Milliseconds(),
		ResultCount: len(response.Results),
	}
	if len(response.Results) > 0 {
		result.PreviewTitle = strings.TrimSpace(response.Results[0].Title)
		result.PreviewURL = strings.TrimSpace(response.Results[0].URL)
		result.PreviewSnippet = strings.TrimSpace(response.Results[0].Snippet)
	}
	if len(response.Diagnostics) > 0 {
		result.RetryCount = response.Diagnostics[0].RetryCount
	}
	if probeErr != nil {
		// A provider error body can echo the request, so only the
		// redacted diagnostic leaves this function.
		detail := websearch.SafeSearchErrorDetail(probeErr)
		if len(response.Diagnostics) > 0 {
			if response.Diagnostics[0].Outcome == "no_results" {
				// The key worked: the provider answered with nothing
				// for this query. Saying "request failed" would send
				// the person hunting for a broken key.
				detail = "the provider returned no results for the test query"
			} else if response.Diagnostics[0].Detail != "" {
				detail = response.Diagnostics[0].Detail
			}
		}
		result.Error = detail
		result.Message = fmt.Sprintf("%s test failed: %s", info.Name, detail)
		return result, nil
	}
	result.OK = true
	result.Message = fmt.Sprintf("%s test passed with %d results", info.Name, result.ResultCount)
	return result, nil
}

// storedOwnerWebSearchEngineKey returns the key the Hub stores for one
// engine of the owner. It never leaves the Hub.
func (s *Service) storedOwnerWebSearchEngineKey(ctx context.Context, tenantID, ownerUserID, engineID string) string {
	rec, err := s.loadForUser(ctx, tenantID, ownerUserID)
	if err != nil {
		return ""
	}
	for _, engine := range storedOwnerWebSearchStrategy(rec, ownerUserID).Engines {
		if strings.ToLower(strings.TrimSpace(engine.ID)) == engineID {
			return strings.TrimSpace(engine.APIKey)
		}
	}
	return ""
}

// ownerWebSearchTestQuery is the probe query. It mirrors the desktop
// settings panel: SearchPro's documented example, because the English
// product sentence can return no pages for a working mainland key.
func ownerWebSearchTestQuery(engineID, query string) string {
	query = strings.TrimSpace(query)
	if query != "" {
		return query
	}
	if engineID == "yuanbao" {
		return "北京天气"
	}
	return "MaClaw web search configuration test"
}

// ownerWebSearchFingerprint is the stamp of one stored strategy. It changes
// whenever the strategy changes, so a later push can skip an unchanged one.
func ownerWebSearchFingerprint(strategy corelib.WebSearchStrategy) string {
	raw, err := json.Marshal(strategy)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// webSearchSettingsView is the redacted settings view of one stored strategy.
func webSearchSettingsView(strategy corelib.WebSearchStrategy) WebSearchSettingsView {
	view := WebSearchSettingsView{
		Preset: strings.TrimSpace(strategy.Preset),
		Mode:   strings.TrimSpace(strategy.Mode),
	}
	if view.Preset == "" {
		view.Preset = corelib.WebSearchPresetMainland
	}
	if view.Mode == "" {
		view.Mode = corelib.WebSearchModePriority
	}
	allowed := map[string]bool{}
	for _, id := range websearch.MBotSearchEngineIDs() {
		allowed[strings.ToLower(strings.TrimSpace(id))] = true
	}
	engines := map[string]corelib.WebSearchEngineConfig{}
	for _, engine := range strategy.Engines {
		engines[strings.ToLower(strings.TrimSpace(engine.ID))] = engine
	}
	// The engines are listed in the order they are tried, so the priority a
	// client sees matches the row it sees.
	ordered := make([]corelib.WebSearchEngineConfig, 0, len(strategy.Engines))
	for _, engine := range strategy.Engines {
		ordered = append(ordered, engine)
	}
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Priority < ordered[j].Priority })
	view.Engines = make([]WebSearchEngineView, 0, len(allowed))
	seen := map[string]bool{}
	for _, engine := range ordered {
		id := strings.ToLower(strings.TrimSpace(engine.ID))
		if id == "" || !allowed[id] || seen[id] {
			continue
		}
		seen[id] = true
		info, ok := websearch.EngineInfoFor(id)
		if !ok {
			continue
		}
		view.Engines = append(view.Engines, WebSearchEngineView{
			ID:          id,
			Name:        info.Name,
			Enabled:     engine.Enabled,
			Priority:    engine.Priority,
			Transport:   info.Transport,
			NeedsAPIKey: info.NeedsKey,
			HasAPIKey:   strings.TrimSpace(engine.APIKey) != "",
		})
	}
	for _, id := range websearch.MBotSearchEngineIDs() {
		id = strings.ToLower(strings.TrimSpace(id))
		if id == "" || seen[id] {
			continue
		}
		info, ok := websearch.EngineInfoFor(id)
		if !ok {
			continue
		}
		seen[id] = true
		engine := engines[id]
		view.Engines = append(view.Engines, WebSearchEngineView{
			ID:          id,
			Name:        info.Name,
			Enabled:     engine.Enabled,
			Priority:    engine.Priority,
			Transport:   info.Transport,
			NeedsAPIKey: info.NeedsKey,
			HasAPIKey:   strings.TrimSpace(engine.APIKey) != "",
		})
	}
	defaults := websearch.DefaultMBotSearchStrategy()
	view.DefaultEngineIDs = []string{}
	for _, engine := range defaults.Engines {
		if engine.Enabled {
			view.DefaultEngineIDs = append(view.DefaultEngineIDs, engine.ID)
		}
	}
	return view
}
