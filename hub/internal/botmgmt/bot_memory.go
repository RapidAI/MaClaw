package botmgmt

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (s *Service) botMemoryTarget(ctx context.Context, tenantID, userID, botID string) (record, string, string, error) {
	if s == nil {
		return record{}, "", "", ErrSettingsUnavailable
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return record{}, "", "", fmt.Errorf("%w: bot id is required", ErrInvalidInput)
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return record{}, "", "", err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return record{}, "", "", ErrNotFound
	}
	if strings.TrimSpace(rec.Bots[index].InstanceID) == "" {
		return record{}, "", "", ErrNotFound
	}
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, rec.Bots[index].NodeID)
	if err != nil {
		return record{}, "", "", err
	}
	return fresh, token, rec.Bots[index].ID, nil
}

// ListBotMemories lists one bot's scoped long-term memories from MaClawSrv.
func (s *Service) ListBotMemories(ctx context.Context, tenantID, userID, botID, category, query string, limit, offset int) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	fresh, token, canonicalBotID, err := s.botMemoryTarget(ctx, tenantID, userID, botID)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("bot_id", canonicalBotID)
	if category = strings.TrimSpace(category); category != "" {
		q.Set("category", category)
	}
	if query = strings.TrimSpace(query); query != "" {
		q.Set("q", query)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset > 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	var out map[string]any
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, "/api/v1/memory?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateBotMemory creates a manual memory entry scoped to one bot.
func (s *Service) CreateBotMemory(ctx context.Context, tenantID, userID, botID, content, category string) (map[string]any, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, fmt.Errorf("%w: content is required", ErrInvalidInput)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	fresh, token, canonicalBotID, err := s.botMemoryTarget(ctx, tenantID, userID, botID)
	if err != nil {
		return nil, err
	}
	body := map[string]string{
		"content": content,
		"bot_id":  canonicalBotID,
	}
	if category = strings.TrimSpace(category); category != "" {
		body["category"] = category
	}
	var out map[string]any
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodPost, "/api/v1/memory", body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateBotMemory updates one bot-scoped memory entry by id.
func (s *Service) UpdateBotMemory(ctx context.Context, tenantID, userID, botID, memoryID, content, category string) (map[string]any, error) {
	memoryID = strings.TrimSpace(memoryID)
	content = strings.TrimSpace(content)
	if memoryID == "" || content == "" {
		return nil, fmt.Errorf("%w: memory id and content are required", ErrInvalidInput)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	fresh, token, canonicalBotID, err := s.botMemoryTarget(ctx, tenantID, userID, botID)
	if err != nil {
		return nil, err
	}
	body := map[string]string{
		"content": content,
		"bot_id":  canonicalBotID,
	}
	if category = strings.TrimSpace(category); category != "" {
		body["category"] = category
	}
	var out map[string]any
	path := "/api/v1/memory/" + url.PathEscape(memoryID)
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodPut, path, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteBotMemory deletes one bot-scoped memory entry by id.
func (s *Service) DeleteBotMemory(ctx context.Context, tenantID, userID, botID, memoryID string) error {
	memoryID = strings.TrimSpace(memoryID)
	if memoryID == "" {
		return fmt.Errorf("%w: memory id is required", ErrInvalidInput)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	fresh, token, canonicalBotID, err := s.botMemoryTarget(ctx, tenantID, userID, botID)
	if err != nil {
		return err
	}
	path := "/api/v1/memory/" + url.PathEscape(memoryID) + "?bot_id=" + url.QueryEscape(canonicalBotID)
	return s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodDelete, path, nil, nil)
}
