package guiapp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Milestone 5: 工作线协作线程（类 MBot 房间：署名发言 + 过程折叠 + @任务插话）
// 与一键跨任务转发（确认门 + 去重/限频/防乒乓护栏）。

const (
	bubaoForwardDedupeWindow = 10 * time.Minute
	bubaoForwardHourlyCap    = 15
	bubaoForwardPingPongCap  = 8
)

// BubaoLineFeedItem 是工作线协作线程里的一条动态。
type BubaoLineFeedItem struct {
	ID             string `json:"id"`
	LineID         string `json:"line_id"`
	TaskPath       string `json:"task_path,omitempty"`
	TaskName       string `json:"task_name,omitempty"`
	Speaker        string `json:"speaker"` // "human" 或任务名
	Kind           string `json:"kind"`    // report | process | steer | forward | artifact | system
	Text           string `json:"text"`
	SourceTaskPath string `json:"source_task_path,omitempty"`
	CreatedAt      string `json:"created_at"`
}

// BubaoForwardRequest 是一键跨任务转发的入参。
type BubaoForwardRequest struct {
	LineID         string `json:"line_id,omitempty"`
	SourceTaskPath string `json:"source_task_path"`
	SourceTaskName string `json:"source_task_name,omitempty"`
	TargetTaskPath string `json:"target_task_path"`
	TargetTaskName string `json:"target_task_name,omitempty"`
	Summary        string `json:"summary"`
	SteerKind      string `json:"steer_kind,omitempty"` // append | redirect | next_round
	Confirm        bool   `json:"confirm"`
}

// BubaoForwardResult 是一键跨任务转发的结果。
type BubaoForwardResult struct {
	OK           bool   `json:"ok"`
	NeedsConfirm bool   `json:"needs_confirm,omitempty"`
	Preview      string `json:"preview,omitempty"`
	Delivery     string `json:"delivery,omitempty"` // steer | command | mbot
	SteerID      string `json:"steer_id,omitempty"`
	Note         string `json:"note,omitempty"`
}

var bubaoFeedSeq atomic.Int64

var bubaoForwardGuard = struct {
	mu          sync.Mutex
	dedupe      map[string]time.Time
	hourly      map[string][]time.Time // sourceKey -> timestamps
	pingPong    map[string]int         // unordered pair key -> count
}{
	dedupe:   map[string]time.Time{},
	hourly:   map[string][]time.Time{},
	pingPong: map[string]int{},
}

func bubaoForwardPairKey(a, b string) string {
	ka := strings.ToLower(strings.TrimSpace(a))
	kb := strings.ToLower(strings.TrimSpace(b))
	if ka > kb {
		ka, kb = kb, ka
	}
	return ka + "<->" + kb
}

func bubaoForwardDedupeKey(src, dst, text string) string {
	h := sha256.Sum256([]byte(strings.ToLower(src) + "|" + strings.ToLower(dst) + "|" + strings.TrimSpace(text)))
	return hex.EncodeToString(h[:8])
}

func bubaoValidateForwardGuards(src, dst, text string, now time.Time) error {
	bubaoForwardGuard.mu.Lock()
	defer bubaoForwardGuard.mu.Unlock()

	// 顺便清理过期的去重条目，避免长时间运行泄漏。
	for k, ts := range bubaoForwardGuard.dedupe {
		if now.Sub(ts) >= bubaoForwardDedupeWindow {
			delete(bubaoForwardGuard.dedupe, k)
		}
	}

	dKey := bubaoForwardDedupeKey(src, dst, text)
	if last, ok := bubaoForwardGuard.dedupe[dKey]; ok && now.Sub(last) < bubaoForwardDedupeWindow {
		return errors.New("10 分钟内已向该任务转发过相同内容（已去重）")
	}

	sKey := strings.ToLower(strings.TrimSpace(src))
	cutoff := now.Add(-time.Hour)
	var kept []time.Time
	for _, ts := range bubaoForwardGuard.hourly[sKey] {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	bubaoForwardGuard.hourly[sKey] = kept
	if len(kept) >= bubaoForwardHourlyCap {
		return fmt.Errorf("已达到单任务每小时跨任务转发上限（%d 次）", bubaoForwardHourlyCap)
	}

	pKey := bubaoForwardPairKey(src, dst)
	if bubaoForwardGuard.pingPong[pKey] >= bubaoForwardPingPongCap {
		return fmt.Errorf("这两个任务之间连续互转已达上限（%d 次），请由你直接介入决策", bubaoForwardPingPongCap)
	}
	return nil
}

func bubaoRecordForwardGuards(src, dst, text string, now time.Time) {
	bubaoForwardGuard.mu.Lock()
	defer bubaoForwardGuard.mu.Unlock()
	dKey := bubaoForwardDedupeKey(src, dst, text)
	sKey := strings.ToLower(strings.TrimSpace(src))
	pKey := bubaoForwardPairKey(src, dst)
	bubaoForwardGuard.dedupe[dKey] = now
	bubaoForwardGuard.hourly[sKey] = append(bubaoForwardGuard.hourly[sKey], now)
	bubaoForwardGuard.pingPong[pKey]++
}

// BubaoLineAppendFeed 向工作线协作线程追加一条署名动态。
func (a *App) BubaoLineAppendFeed(item BubaoLineFeedItem) (BubaoLineFeedItem, error) {
	item.LineID = strings.TrimSpace(item.LineID)
	item.Text = strings.TrimSpace(item.Text)
	if a == nil || item.LineID == "" || item.Text == "" {
		return BubaoLineFeedItem{}, errors.New("缺少工作线 ID 或消息正文")
	}
	if strings.TrimSpace(item.ID) == "" {
		item.ID = fmt.Sprintf("feed-%d-%d", time.Now().UnixMilli(), bubaoFeedSeq.Add(1))
	}
	if strings.TrimSpace(item.Speaker) == "" {
		if strings.TrimSpace(item.TaskName) != "" {
			item.Speaker = item.TaskName
		} else {
			item.Speaker = "system"
		}
	}
	if strings.TrimSpace(item.Kind) == "" {
		item.Kind = "report"
	}
	if strings.TrimSpace(item.CreatedAt) == "" {
		item.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	item.TaskPath = bubaoNormalizeDepKey(item.TaskPath)
	item.SourceTaskPath = bubaoNormalizeDepKey(item.SourceTaskPath)

	bubaoLineMu.Lock()
	defer bubaoLineMu.Unlock()
	db, err := a.bubaoLineDBLocked()
	if err != nil {
		return BubaoLineFeedItem{}, err
	}
	_, err = db.Exec(
		`INSERT INTO bubao_line_feed(id, line_id, task_path, task_name, speaker, kind, text, source_task_path, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		item.ID, item.LineID, item.TaskPath, item.TaskName, item.Speaker, item.Kind, item.Text, item.SourceTaskPath, item.CreatedAt,
	)
	if err != nil {
		return BubaoLineFeedItem{}, err
	}
	return item, nil
}

// BubaoLineFeed 查询工作线协作线程动态（默认折叠 process 过程消息，includeProcess=true 时展开）。
func (a *App) BubaoLineFeed(lineID string, limit int, includeProcess bool) ([]BubaoLineFeedItem, error) {
	lineID = strings.TrimSpace(lineID)
	if a == nil || lineID == "" {
		return nil, errors.New("缺少工作线 ID")
	}
	if limit <= 0 || limit > 200 {
		limit = 80
	}
	bubaoLineMu.Lock()
	defer bubaoLineMu.Unlock()
	db, err := a.bubaoLineDBLocked()
	if err != nil {
		return nil, err
	}
	query := `SELECT id, line_id, task_path, task_name, speaker, kind, text, source_task_path, created_at FROM bubao_line_feed WHERE line_id = ?`
	if !includeProcess {
		query += ` AND kind != 'process'`
	}
	query += ` ORDER BY created_at ASC LIMIT ?`

	rows, err := db.Query(query, lineID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BubaoLineFeedItem
	for rows.Next() {
		var it BubaoLineFeedItem
		if rows.Scan(&it.ID, &it.LineID, &it.TaskPath, &it.TaskName, &it.Speaker, &it.Kind, &it.Text, &it.SourceTaskPath, &it.CreatedAt) == nil {
			out = append(out, it)
		}
	}
	return out, nil
}

// BubaoLineMentionCommand 在工作线协作线程里 @指定任务 直接插话或下发指令。
func (a *App) BubaoLineMentionCommand(lineID, targetTaskPath, targetTaskName, text, steerKind string) (BubaoSteerResult, error) {
	if a == nil || strings.TrimSpace(targetTaskPath) == "" || strings.TrimSpace(text) == "" {
		return BubaoSteerResult{}, errors.New("请指定要 @ 的任务和指令内容")
	}
	// 运行中或 MBot 优先走分级插话，空闲则退回普通命令。
	res, err := a.BubaoSteerTaskWithMode(targetTaskPath, text, steerKind)
	if err != nil && errors.Is(err, errBubaoSteerNotRunning) {
		if bubaoSendCommandFn != nil {
			if _, sendErr := bubaoSendCommandFn(a, targetTaskPath, text); sendErr != nil {
				return BubaoSteerResult{}, sendErr
			}
		}
		res = BubaoSteerResult{
			ProjectPath: targetTaskPath,
			Kind:        normalizeBubaoSteerKind(steerKind),
			Status:      BubaoSteerStatusSentNextRound,
			Accepted:    true,
			Running:     false,
			Note:        "任务当前空闲，已直接发起新一轮指令",
		}
		err = nil
	}
	if err != nil {
		return BubaoSteerResult{}, err
	}
	if strings.TrimSpace(lineID) != "" {
		_, _ = a.BubaoLineAppendFeed(BubaoLineFeedItem{
			LineID:   lineID,
			TaskPath: targetTaskPath,
			TaskName: targetTaskName,
			Speaker:  "human",
			Kind:     "steer",
			Text:     fmt.Sprintf("@%s %s", firstNonEmpty(targetTaskName, targetTaskPath), strings.TrimSpace(text)),
		})
	}
	return res, nil
}

// BubaoForwardTaskResult 把源任务的结论转发给目标任务（必须经过用户确认门）。
func (a *App) BubaoForwardTaskResult(req BubaoForwardRequest) (BubaoForwardResult, error) {
	if a == nil {
		return BubaoForwardResult{}, errors.New("助手还没准备好")
	}
	src := strings.TrimSpace(req.SourceTaskPath)
	dst := strings.TrimSpace(req.TargetTaskPath)
	summary := strings.TrimSpace(req.Summary)
	if src == "" || dst == "" || summary == "" {
		return BubaoForwardResult{}, errors.New("缺少源任务、目标任务或转发内容")
	}
	if strings.EqualFold(bubaoNormalizeDepKey(src), bubaoNormalizeDepKey(dst)) {
		return BubaoForwardResult{}, errors.New("源任务与目标任务不能是同一件任务")
	}

	srcLabel := firstNonEmpty(req.SourceTaskName, src)
	dstLabel := firstNonEmpty(req.TargetTaskName, dst)
	framed := fmt.Sprintf("[来自协作任务「%s」的结论]\n%s", srcLabel, summary)

	// 确认门红线：未经用户确认只返回预览，不执行写入。
	if !req.Confirm {
		return BubaoForwardResult{
			OK:           false,
			NeedsConfirm: true,
			Preview:      fmt.Sprintf("确认把「%s」的结论转发给「%s」？\n%s", srcLabel, dstLabel, summary),
			Note:         "跨任务转发需要你确认后再发出",
		}, nil
	}

	now := time.Now()
	if err := bubaoValidateForwardGuards(src, dst, summary, now); err != nil {
		return BubaoForwardResult{}, err
	}

	steerKind := normalizeBubaoSteerKind(req.SteerKind)
	res, err := a.BubaoSteerTaskWithMode(dst, framed, steerKind)
	delivery := "steer"
	if err != nil && errors.Is(err, errBubaoSteerNotRunning) {
		if bubaoSendCommandFn != nil {
			if _, sendErr := bubaoSendCommandFn(a, dst, framed); sendErr != nil {
				return BubaoForwardResult{}, sendErr
			}
		}
		delivery = "command"
		res = BubaoSteerResult{
			Accepted: true,
			Note:     "目标任务当前空闲，已作为新一轮指令发送",
		}
		err = nil
	}
	if err != nil {
		return BubaoForwardResult{}, err
	}
	// 确认送达成功后才消耗去重/频次配额，避免发送失败锁死重试。
	bubaoRecordForwardGuards(src, dst, summary, now)
	if _, _, isMbot := parseBubaoMbotPath(dst); isMbot {
		delivery = "mbot"
	}

	if strings.TrimSpace(req.LineID) != "" {
		_, _ = a.BubaoLineAppendFeed(BubaoLineFeedItem{
			LineID:         req.LineID,
			TaskPath:       dst,
			TaskName:       dstLabel,
			Speaker:        srcLabel,
			Kind:           "forward",
			Text:           fmt.Sprintf("转发结论给「%s」：%s", dstLabel, summary),
			SourceTaskPath: src,
		})
	}

	return BubaoForwardResult{
		OK:       true,
		Delivery: delivery,
		SteerID:  res.SteerID,
		Note:     res.Note,
	}, nil
}

func bubaoResetForwardGuardForTest() {
	bubaoForwardGuard.mu.Lock()
	bubaoForwardGuard.dedupe = map[string]time.Time{}
	bubaoForwardGuard.hourly = map[string][]time.Time{}
	bubaoForwardGuard.pingPong = map[string]int{}
	bubaoForwardGuard.mu.Unlock()
}
