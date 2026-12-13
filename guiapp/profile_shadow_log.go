package guiapp

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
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
	//
	// 文件名的约定在 corelib/user（doctor 要按同一个名字去找那份文件），
	// 这里是别名：两处各写一份字面量，迟早漂。
	profileShadowLogName = user.ShadowLogFileName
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
//
// **别名**：corelib/user 那边有一份同名的结构（落盘与读回共用一份格式 ——
// doctor 要读这份文件，写与读各写一份格式迟早漂）。
type ProfileShadowRecord = user.ShadowRecord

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
	trimErr := trimProfileShadowLog(path)
	user.UpdateSyncState(func(state *user.SyncState) {
		state.ShadowEvents++
		state.ShadowLastAt = at
		state.ShadowLastKind = event.Kind
		if trimErr == nil {
			state.ShadowLastError = ""
		}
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
func trimProfileShadowLog(path string) error {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= int64(profileShadowLogMaxBytes) {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		if err != nil {
			profileShadowLogFailed("trim", err)
		}
		return err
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
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		profileShadowLogFailed("trim", err)
		_ = os.Remove(tmp)
		return err
	}
	return nil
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
//
// 读法在 corelib/user（user.ReadShadowLog）：doctor 要读同一份文件，
// 写与读共用一份实现。
func readProfileShadowLog(path string, limit int) ([]ProfileShadowRecord, error) {
	profileShadowLogMu.Lock()
	defer profileShadowLogMu.Unlock()
	return user.ReadShadowLog(path, limit)
}
