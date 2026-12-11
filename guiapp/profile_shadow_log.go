package guiapp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// shadow 对照记录的落盘与读回。
//
// 进程内的环形缓冲只有 50 条，重启就没了 —— 「跑够时间再逐条核对」
// （文档 §17.1 的切 on 判据）要跨会话看，记录必须落到文件里。
//
// 这份记录只写「本该发生但没发生」的事：shadow 模式下画像会注入什么、
// 会改哪条建议。切 on 之前逐条看过，没有离谱项，才能切。

const (
	// profileShadowLogName 是对照记录的文件名（数据目录里）。
	profileShadowLogName = "profile_shadow.jsonl"
	// profileShadowLogDefaultLimit 是读回时默认给的条数。
	profileShadowLogDefaultLimit = 50
	// profileShadowLogMaxLimit 是读回时最多给的条数。
	profileShadowLogMaxLimit = 200
)

// profileShadowLogMaxBytes 是文件上限：超了就留后一半。
//
// 它是 var 而不是 const：测试要能把它缩小。
var profileShadowLogMaxBytes = 1 << 20

// profileShadowLogMu 串行化落盘。
//
// 记录来自好几个 goroutine（对话轮次、开机那张卡、欢迎页）：不加锁时，
// 一个 goroutine 正在裁剪文件，另一个刚追加进去的那条就被抹掉了 ——
// 而这份记录正是切 on 之前核对用的（§17.1），丢一条都不行。
var profileShadowLogMu sync.Mutex

// ProfileShadowRecord 是一条对照记录。
type ProfileShadowRecord struct {
	// Kind 是「本该发生但没发生」的那一类（见 user.ShadowKind*）。
	Kind string `json:"kind"`
	// OwnerID 是这条记录属于哪个助手。
	OwnerID string `json:"owner_id,omitempty"`
	// At 是记录时刻（RFC3339）。
	At string `json:"at"`
	// Payload 是「本该注入 / 本该改」的内容。
	Payload string `json:"payload"`
	// Count 是同一条内容一共出现过多少次。
	//
	// 注入类记录是**每轮**都写一条的：同一份画像，每轮注入的内容一模一样
	// （布宝通道与 MBot 通道还交替着写）。不合并的话，核对面板上 50 条
	// 里 48 条是同一句话，真正要看的「本该改哪条建议」反而被挤出去 ——
	// §17.1 的「逐条看过」就做不下去。
	Count int `json:"count,omitempty"`
	// FirstAt 是这一条**第一次**出现的时刻（At 是最后一次）。
	FirstAt string `json:"first_at,omitempty"`
}

// profileShadowLogPath 是对照记录的文件位置。
func profileShadowLogPath(a *App) string {
	if a == nil {
		return ""
	}
	dir := strings.TrimSpace(a.GetDataDir())
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, profileShadowLogName)
}

// startProfileShadowLog 把 shadow 事件落到数据目录。
//
// 路径每次现取：数据目录是可以改的（SetDataDir），钉死启动时的路径会把
// 记录写到旧目录里去。
func (a *App) startProfileShadowLog() {
	if a == nil {
		return
	}
	user.SetShadowSink(func(event user.ShadowEvent) {
		appendProfileShadowLog(profileShadowLogPath(a), event)
	})
}

// appendProfileShadowLog 追加一条对照记录。
func appendProfileShadowLog(path string, event user.ShadowEvent) {
	if strings.TrimSpace(path) == "" {
		return
	}
	profileShadowLogMu.Lock()
	defer profileShadowLogMu.Unlock()
	at := event.At
	if at.IsZero() {
		at = time.Now()
	}
	line, err := json.Marshal(ProfileShadowRecord{
		Kind:    event.Kind,
		OwnerID: event.OwnerID,
		At:      at.UTC().Format(time.RFC3339),
		Payload: event.Payload,
	})
	if err != nil {
		profileShadowLogFailed("marshal", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		profileShadowLogFailed("mkdir", err)
		return
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		profileShadowLogFailed("open", err)
		return
	}
	_, writeErr := file.Write(append(line, '\n'))
	closeErr := file.Close()
	if writeErr != nil {
		profileShadowLogFailed("write", writeErr)
		return
	}
	if closeErr != nil {
		// 关文件时的错误才是「写成功但没真正落盘」的那一种。
		profileShadowLogFailed("close", closeErr)
		return
	}
	trimProfileShadowLog(path)
	user.UpdateSyncState(func(state *user.SyncState) {
		state.ShadowEvents++
		state.ShadowLastAt = at
		state.ShadowLastKind = event.Kind
		state.ShadowLastError = ""
	})
}

// profileShadowLogFailed 记下一次落盘失败。
//
// 静默失败最坏：doctor 的计数停在 0，运维分不清「shadow 没跑过」与
// 「日志写不进去」—— 而切 on 的判据正是这个计数（§17.1）。
func profileShadowLogFailed(stage string, err error) {
	log.Printf("[profile-shadow] %s failed: %v", stage, err)
	user.UpdateSyncState(func(state *user.SyncState) {
		state.ShadowLastError = fmt.Sprintf("%s: %v", stage, err)
	})
}

// trimProfileShadowLog keeps the file bounded: past the cap, the older half
// goes away and the newer half stays.
func trimProfileShadowLog(path string) {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= int64(profileShadowLogMaxBytes) {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return
	}
	keep := raw[len(raw)/2:]
	// 半截行不是一条记录：从下一行开始。
	if idx := strings.IndexByte(string(keep), '\n'); idx >= 0 {
		keep = keep[idx+1:]
	}
	// 原子替换：先写临时文件再改名。
	//
	// 直接 os.WriteFile 是「先截断再写」—— 写失败（磁盘满、权限）的话整份
	// 台账当场没了，而且一声不响。而这份台账正是切 on 之前逐条核对的依据
	// （§17.1）：它没了，doctor 那个「本次进程 N 条」还在涨，运维以为 shadow
	// 跑得好好的。
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, keep, 0o600); err != nil {
		profileShadowLogFailed("trim", err)
		_ = os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		profileShadowLogFailed("trim", err)
		_ = os.Remove(tmp)
		return
	}
}

// ProfileShadowLog 返回最近的对照记录（最新的在后）。
//
// 切 on 之前逐条核对用：shadow 期记录的「本该注入什么」与「本该改哪条
// 建议」都在这里。
//
// **同一条内容的多条记录收成一条**（带出现次数与时间范围）—— 注入类记录
// 每轮一条，不收的话一屏全是同一句话，真正要看的会被挤出去（§17.1）。
func (a *App) ProfileShadowLog(limit int) ([]ProfileShadowRecord, error) {
	path := profileShadowLogPath(a)
	if path == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = profileShadowLogDefaultLimit
	}
	if limit > profileShadowLogMaxLimit {
		limit = profileShadowLogMaxLimit
	}
	return readProfileShadowLog(path, limit)
}

// readProfileShadowLog reads the last records out of the log file.
func readProfileShadowLog(path string, limit int) ([]ProfileShadowRecord, error) {
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer file.Close()
	var records []ProfileShadowRecord
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var record ProfileShadowRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			// 坏行跳过：文件被截断过（trim）时最后一行可能是半截。
			continue
		}
		records = append(records, record)
	}
	if err := scanner.Err(); err != nil {
		return records, err
	}
	// 同一条内容的多条记录收成一条（带次数与时间范围）。
	records = collapseProfileShadowRecords(records)
	if limit > 0 && len(records) > limit {
		records = records[len(records)-limit:]
	}
	return records, nil
}

// collapseProfileShadowRecords 把同一条内容的多条记录收成一条。
//
// 收的是**核对面板上的读法**，不是文件：文件里一条不少（那是「shadow 跑了
// 多久」的证据 —— doctor 的 `shadow_events` 照旧数全部）。收完的每一条带着
// 出现次数与第一次/最后一次的时刻，operator 看到的是「这一路一直在注入
// 同一段东西」，而不是五十遍同一句话。
//
// 按**最后一次**出现的时刻排：核对面板要看的是最近还在发生的那几条。
func collapseProfileShadowRecords(records []ProfileShadowRecord) []ProfileShadowRecord {
	type entry struct {
		record ProfileShadowRecord
		count  int
		first  string
	}
	byKey := make(map[string]*entry, len(records))
	keys := make([]string, 0, len(records))
	for _, record := range records {
		key := record.Kind + "\x00" + record.Payload
		if existing, ok := byKey[key]; ok {
			existing.count++
			existing.record.At = record.At
			continue
		}
		byKey[key] = &entry{record: record, count: 1, first: record.At}
		keys = append(keys, key)
	}
	out := make([]ProfileShadowRecord, 0, len(keys))
	for _, key := range keys {
		item := byKey[key]
		item.record.Count = item.count
		item.record.FirstAt = item.first
		out = append(out, item.record)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}
