package guiapp

// 批量抽取队列的落盘与读回。
//
// 这批队列以前只活在内存里：进程退出、换数据目录，「用户说过但还没抽出
// 结论」的话就凭空消失了 —— 而批量抽取是画像的主力采集路径（沟通方式、
// 办事偏好这些最该跨端的维度都靠它，§2.5）。用户说过的话不该因为重启
// 就白说，除非他再说一遍。
//
// 落盘归 guiapp 层（corelib/user 不知道数据目录在哪，持久化归 guiapp 层
// —— 与 FlushBatch 里那条注释、shadow 对照记录同一条规矩）。
//
// 队列文件跟着**这个 owner 的画像文件**走：一人一份（A 的待抽队列不会
// 进 B 的档案，§12.1），换数据目录后旧队列留在旧目录里，不会被带进新
// 账号；数据目录整体迁移时它跟着画像数据一起搬过去。

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileBatchQueueSuffix 是队列文件的后缀（跟在画像文件后面）。
const profileBatchQueueSuffix = ".batch-queue.json"

// profileBatchQueueMu 串行化队列文件的读写。
//
// 队列会被好几个 goroutine 碰（对话轮次入队、后台 flush 抽走）：不加锁
// 时两个 goroutine 各写各的，后写的把先写的盖掉 —— 用户的话就少了几条，
// 而且没有任何报错。
var profileBatchQueueMu sync.Mutex

// profileBatchQueueDoc 是队列文件的形状。
type profileBatchQueueDoc struct {
	// OwnerID 是这份队列属于谁（诊断用）。
	OwnerID string `json:"owner_id"`
	// Observations 是排队的观察，从老到新。
	Observations []user.BatchObservation `json:"observations"`
	// SavedAt 是落盘时刻。
	SavedAt time.Time `json:"saved_at"`
}

// profileBatchQueuePathForModel returns the queue file path of one owner's model.
//
// 跟着画像文件走：owner 一人一份（owner id 本身已经哈希过，路径不会被人
// 拼出来），画像文件换了位置，队列也跟着换。
func profileBatchQueuePathForModel(model *user.Model) string {
	if model == nil {
		return ""
	}
	base := strings.TrimSpace(model.FilePath())
	if base == "" {
		return ""
	}
	return base + profileBatchQueueSuffix
}

// profileBatchQueuePath returns the queue file path of one owner.
func profileBatchQueuePath(a *App, ownerID string) string {
	if a == nil {
		return ""
	}
	return profileBatchQueuePathForModel(a.userModelForOwner(ownerID))
}

// saveProfileBatchQueue 把一个 owner 的批量队列写回磁盘。
//
// 队列空了就删文件：留一个空文件，下一次启动会以为「还有队列」，其实
// 一条都没有。
//
// 快照与写盘在**同一把锁**里：快照和写盘分开的话，两个 goroutine 会拿
// 到不同时刻的队列，先后写反了 —— 后写的那个是旧的，用户刚说过的话就没
// 了。
func saveProfileBatchQueue(a *App, ownerID string, collector *user.Collector) {
	if a == nil || collector == nil {
		return
	}
	path := profileBatchQueuePath(a, ownerID)
	if path == "" {
		return
	}
	profileBatchQueueMu.Lock()
	defer profileBatchQueueMu.Unlock()

	observations := collector.BatchQueueSnapshot()
	if len(observations) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			log.Printf("[profile] batch queue remove failed owner=%q: %v", ownerID, err)
		}
		return
	}

	doc := profileBatchQueueDoc{
		OwnerID:      user.NormalizeOwnerID(ownerID),
		Observations: observations,
		SavedAt:      time.Now(),
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		log.Printf("[profile] batch queue marshal failed owner=%q: %v", ownerID, err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Printf("[profile] batch queue mkdir failed owner=%q: %v", ownerID, err)
		return
	}
	// 原子替换：先写临时文件再改名。
	//
	// 直接写是「先截断再写」—— 中途崩了（磁盘满、进程被杀）会留下半截
	// JSON，读回来整批用户的话就都没了，而且一声不响。
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		log.Printf("[profile] batch queue write failed owner=%q: %v", ownerID, err)
		_ = os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Printf("[profile] batch queue rename failed owner=%q: %v", ownerID, err)
		_ = os.Remove(tmp)
	}
}

// restoreProfileBatchQueue 把落盘的队列读回 collector。
//
// 读回来的是**上一个进程**排队的话：它们比内存里新到的那些更老，恢复
// 时排在前面（collector 内部按这个口径排）。
func restoreProfileBatchQueue(model *user.Model, collector *user.Collector) {
	if model == nil || collector == nil {
		return
	}
	path := profileBatchQueuePathForModel(model)
	if path == "" {
		return
	}
	profileBatchQueueMu.Lock()
	observations := readProfileBatchQueue(path)
	profileBatchQueueMu.Unlock()
	if len(observations) == 0 {
		return
	}
	collector.RestoreBatchQueue(observations)
}

// readProfileBatchQueue reads the observations out of one queue file.
func readProfileBatchQueue(path string) []user.BatchObservation {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[profile] batch queue read failed: %v", err)
		}
		return nil
	}
	var doc profileBatchQueueDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		// 坏文件不猜：丢掉它，但别把画像这条路整个堵死。
		log.Printf("[profile] batch queue parse failed: %v", err)
		return nil
	}
	return doc.Observations
}
