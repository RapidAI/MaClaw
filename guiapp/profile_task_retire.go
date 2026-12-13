package guiapp

// 任务级画像的退休：结论汇总进桌面主档案 + 本体回收（§19.120）。
//
// 两条是配对的：
//
//   - **只汇总不回收**：任务级画像一份份躺在数据目录里 —— 画像库是「被
//     打开就创建」的副产物（§19.114），而画像侧零回收，孤儿随任务 churn
//     累积；
//   - **只回收不汇总**：任务里学到的经验随文件一起没了 —— 任务级身份的
//     结论**回不到主档案**（§19.113），助手跨任务用不上这条经验。
//
// 合并用 §4.5 那把尺子（与跨端合并同一套）：用户亲口说的胜出、多值维度
// 取并集、互斥取值取新的并降置信度、删过的那条跟着走。
//
// **口径差**：§12.1 写的是「A 的偏好不能进 B 的档案」。这里汇总的是**同一个
// 人的另一个身份**（任务级身份 = owner id 是任务的工作目录），不是别人的
// 档案 —— 「不跨人」那条没有被动。台账记在 §19.120。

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

// retireTaskUserModelSweepMu/Done 让启动时的扫描在同一个数据目录里只跑一次，
// 切数据目录后可复位重扫。
var (
	retireTaskUserModelSweepMu   sync.Mutex
	retireTaskUserModelSweepDone bool
)

func runRetireTaskUserModelSweepOnce(fn func()) {
	retireTaskUserModelSweepMu.Lock()
	if retireTaskUserModelSweepDone {
		retireTaskUserModelSweepMu.Unlock()
		return
	}
	retireTaskUserModelSweepDone = true
	retireTaskUserModelSweepMu.Unlock()
	fn()
}

func resetRetireTaskUserModelSweep() {
	retireTaskUserModelSweepMu.Lock()
	retireTaskUserModelSweepDone = false
	retireTaskUserModelSweepMu.Unlock()
}

// retireTaskUserModel 退休一个助手身份（任务级）的画像。
//
// 做三件事：结论汇总进桌面主档案、还没被抽取的话搬进主档案的队列、
// 然后把那份存储删掉。
//
// **off 档不做**：off 是「画像一个字都不写」的回滚开关（§18.1），退休是
// 写（汇总 + 删文件），off 下连存储都不该开（§19.61）。
func (a *App) retireTaskUserModel(ownerID string) error {
	if a == nil {
		return nil
	}
	if !user.ProfileModeCollects() {
		return nil
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	if ownerID == user.DesktopOwnerID {
		// 桌面主档案不是「别人的」画像 —— 它就是汇总的目标。
		return nil
	}
	storePath := user.OwnerStorePath(a.userModelPath(), ownerID)
	if storePath == "" {
		return nil
	}
	// 0. 内存里那份**先落盘**：任务里刚采到、还没保存的证据不能丢 ——
	//    下面读的是**磁盘上**那份（只读打开），不先存就少了一段。
	//    顺序反了的话，「刚说的一句话」正好卡在这个缝里（采集完、任务删了、
	//    还没 Save），它就跟着存储一起被回收掉。
	a.flushUserModel(ownerID)
	// 1. 读那份画像（**只读**打开 —— 退休不该顺手把一份没用的存储创建出来）。
	profile, ok, err := user.LoadProfileForOwner(a.userModelPath(), ownerID)
	if err != nil {
		return fmt.Errorf("read retired owner profile: %w", err)
	}
	// 2. 汇总：并进桌面主档案。
	mergedDesktop := false
	if ok {
		base := a.userModelForOwner(user.DesktopOwnerID)
		if base != nil {
			n, err := base.MergeProfileInto(profile)
			if err != nil {
				return fmt.Errorf("merge retired owner profile: %w", err)
			}
			if err := base.Save(); err != nil {
				return fmt.Errorf("save desktop profile after merge: %w", err)
			}
			mergedDesktop = n > 0
		}
	}
	// 3. 队列搬家：先把内存 collector 里尚未落盘的待抽观察写盘，再把用户说过但
	//    还没被抽取的话搬进桌面主档案的队列（同时同步进已驻留内存的 desktop-user
	//    collector，避免下一次主对话落盘把它盖掉）。
	a.evidenceCollectorsMu.Lock()
	taskCollector := a.evidenceCollectors[ownerID]
	a.evidenceCollectorsMu.Unlock()
	if taskCollector != nil {
		saveProfileBatchQueue(a, ownerID, taskCollector)
	}
	movedObs, err := mergeRetiredBatchQueue(storePath+profileBatchQueueSuffix, a.userModelPath()+profileBatchQueueSuffix)
	if err != nil {
		log.Printf("[profile] retire batch queue move failed owner=%q: %v", ownerID, err)
	} else if len(movedObs) > 0 {
		a.evidenceCollectorsMu.Lock()
		desktopCollector := a.evidenceCollectors[user.DesktopOwnerID]
		a.evidenceCollectorsMu.Unlock()
		if desktopCollector != nil {
			desktopCollector.RestoreBatchQueue(movedObs)
		}
	}
	// 4. 停止并移除该退休身份的同步防抖定时器与轮次计数，防止 2 分钟后尾随定时器
	//    触发 ProfileSyncPush → userModelForOwner 把已删除的任务库重新建回磁盘。
	a.dropRetiredOwnerSyncState(ownerID)
	// 5. 内存里那份先关掉：文件开着的话在 Windows 上删不掉（而且关之前
	//    的保存会把刚删掉的东西写回来）。
	a.closeUserModel(ownerID)
	// 6. 回收本体。
	if err := user.DeleteOwnerStore(storePath); err != nil {
		return fmt.Errorf("delete retired owner store: %w", err)
	}
	if mergedDesktop {
		a.syncProfileState(user.DesktopOwnerID)
		a.ScheduleProfileSync(user.DesktopOwnerID)
	}
	return nil
}

// sweepRetiredTaskUserModels 回收「任务已经没了、画像还在」的那些存储。
//
// 判据是**任务目录已经不在了**，不是「这个身份看起来像任务」：
//
//   - 任务还在 → 画像留着（同一个工作目录的任务是同一个身份）；
//   - 认不出主人（老存储没登记过）→ 不动（宁可留着也不误删）。
//
// 这条补的是 §19.114 记的那个机制：画像库「被打开就创建」、而画像侧零
// 回收 —— 于是任务删了、进程崩了，画像都躺着。
func (a *App) sweepRetiredTaskUserModels() {
	if a == nil || !user.ProfileModeCollects() {
		return
	}
	paths, err := user.OwnerStorePaths(a.userModelPath())
	if err != nil {
		log.Printf("[profile] list owner stores failed: %v", err)
		return
	}
	live := a.liveTaskOwnerStorePaths()
	loaded := a.loadedUserModelPaths()
	for _, path := range paths {
		if live[path] {
			// 任务还在 → 画像留着（同一个工作目录的任务是同一个身份）。
			continue
		}
		ownerID, err := user.OwnerIDOfStore(path)
		if err != nil {
			log.Printf("[profile] read owner id failed store=%q: %v", path, err)
			continue
		}
		if ownerID == "" {
			// 内存里开着的那份不碰：删了它下次保存又写回来。
			if loaded[path] {
				continue
			}
			// **老存储没登记主人**（本轮之前建的）：认不出主人就不敢汇总，
			// 但**空的那份可以当垃圾清掉** —— 里面 0 维度 0 证据，汇总不了
			// 任何东西，删了也不丢东西（活着的任务下次打开会自己重建一份）。
			if a.ownerStoreIsEmpty(path) {
				if err := user.DeleteOwnerStore(path); err != nil {
					log.Printf("[profile] delete empty legacy store failed store=%q: %v", path, err)
				}
			}
			continue
		}
		taskPath := taskPathOfOwnerID(ownerID)
		if taskPath == "" {
			continue
		}
		if _, err := os.Stat(taskPath); err == nil {
			continue
		}
		if err := a.retireTaskUserModel(ownerID); err != nil {
			log.Printf("[profile] retire orphan store failed owner=%q: %v", ownerID, err)
		}
	}
}

// liveTaskOwnerStorePaths 是「任务还活着」的那些身份对应的存储路径。
//
// 用**存储路径**比而不是 owner id 比：路径是同一把尺子算出来的（owner id
// 哈希过，路径拼不出来），比对的就是「这个身份还在不在」。
func (a *App) liveTaskOwnerStorePaths() map[string]bool {
	out := map[string]bool{}
	if a == nil {
		return out
	}
	tasksRoot := filepath.Join(a.GetDataDir(), "tasks")
	entries, err := os.ReadDir(tasksRoot)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(tasksRoot, entry.Name())
		out[user.OwnerStorePath(a.userModelPath(), "desktop-user:"+dir)] = true
	}
	return out
}

// loadedUserModelPaths 是内存里开着的那几份画像对应的存储路径。
func (a *App) loadedUserModelPaths() map[string]bool {
	out := map[string]bool{}
	if a == nil {
		return out
	}
	a.userModelsMu.Lock()
	defer a.userModelsMu.Unlock()
	for _, model := range a.userModels {
		if model == nil {
			continue
		}
		if path := model.FilePath(); path != "" {
			out[path] = true
		}
	}
	return out
}

// ownerStoreIsEmpty 说这份存储里有没有任何结论。
//
// 读不动算「不空」—— 读不动的那一份可能装满了东西，删不得。
func (a *App) ownerStoreIsEmpty(storePath string) bool {
	// 空 owner id = 「就用这个路径」—— 这里传的是**别人的**存储路径，
	// 不是桌面主档案的基座文件。
	profile, ok, err := user.LoadProfileForOwner(storePath, "")
	if err != nil || !ok {
		return false
	}
	for _, name := range user.DimensionNames {
		if dim, ok := user.ProfileDimension(profile, name); ok && strings.TrimSpace(dim.DisplayValue()) != "" {
			return false
		}
	}
	return true
}

// taskPathOfOwnerID 取任务级身份里的那个任务目录；不是任务级身份就返回空。
//
// 任务级身份 = `desktop-user:<任务的工作目录>`（projectSessionOwnerID）。
// 专家身份（`desktop-user:expert:<id>`）、ACP 身份（`desktop-user:acp:…`）
// 与后台轮次身份（`…:task:<id>`）**不是**任务目录 —— 它们的画像跟着身份
// 活着，不该被任务目录的生死带走。
func taskPathOfOwnerID(ownerID string) string {
	ownerID = strings.TrimSpace(ownerID)
	rest, ok := strings.CutPrefix(ownerID, user.DesktopOwnerID+":")
	if !ok || rest == "" {
		return ""
	}
	for _, prefix := range []string{"expert:", "acp:", "task:"} {
		if strings.HasPrefix(rest, prefix) {
			return ""
		}
	}
	if strings.Contains(rest, ":task:") {
		// 后台轮次身份（<目录>:task:<id>）—— 不是任务目录本身。
		return ""
	}
	// 显式校验绝对路径：非路径形态的身份（如未来的辅助会话身份）绝不能因
	// os.Stat 失败被误判成「已删除的任务目录」。
	if !filepath.IsAbs(rest) {
		return ""
	}
	return rest
}

// mergeRetiredBatchQueue 把一个身份的「还没被抽取的话」搬进另一个身份的队列，
// 并返回本次搬出的观察切片，供调用方同步回填已驻留内存的 collector。
func mergeRetiredBatchQueue(src string, dst string) ([]user.BatchObservation, error) {
	if src == "" || dst == "" {
		return nil, nil
	}
	profileBatchQueueMu.Lock()
	defer profileBatchQueueMu.Unlock()
	observations := readProfileBatchQueue(src)
	if len(observations) == 0 {
		// 队列是空的 → 源文件可以删（里面没有用户的话）。
		if err := os.Remove(src); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		return nil, nil
	}
	existing := readProfileBatchQueue(dst)
	combined := make([]user.BatchObservation, 0, len(existing)+len(observations))
	combined = append(combined, existing...)
	combined = append(combined, observations...)
	const maxRetiredCombinedQueue = 50
	if len(combined) > maxRetiredCombinedQueue {
		combined = combined[len(combined)-maxRetiredCombinedQueue:]
	}
	doc := profileBatchQueueDoc{
		OwnerID:      user.DesktopOwnerID,
		Observations: combined,
		SavedAt:      time.Now(),
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	// 源文件已经搬空了 → 删掉（否则它会一直躺着，下一轮又搬一次）。
	if err := os.Remove(src); err != nil && !os.IsNotExist(err) {
		return observations, err
	}
	return observations, nil
}

// dropRetiredOwnerSyncState 停止并清理已退休任务身份的同步防抖状态与轮次计数，
// 防止尾随定时器在删除存储后反向触发 ProfileSyncPush 重新建库。
func (a *App) dropRetiredOwnerSyncState(ownerID string) {
	if a == nil {
		return
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	evidenceTurnCounters.Delete(ownerID)
	a.profileSyncMu.Lock()
	if st, ok := a.profileSyncOwners[ownerID]; ok {
		if st != nil {
			if st.trailing != nil {
				st.trailing.Stop()
				st.trailing = nil
			}
			st.dirty = false
		}
		delete(a.profileSyncOwners, ownerID)
	}
	a.profileSyncMu.Unlock()
	a.publishProfilePendingPush()
}

// closeUserModel 关闭并忘掉内存里那份画像（同时清理已缓存的 collector，
// 防止其继续持有指向已关闭模型的指针）。
//
// 回收文件前必须先关：文件开着的话在 Windows 上删不掉。
func (a *App) closeUserModel(ownerID string) {
	if a == nil {
		return
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	a.evidenceCollectorsMu.Lock()
	delete(a.evidenceCollectors, ownerID)
	a.evidenceCollectorsMu.Unlock()
	a.userModelsMu.Lock()
	model := a.userModels[ownerID]
	delete(a.userModels, ownerID)
	a.userModelsMu.Unlock()
	if model == nil {
		return
	}
	if err := model.Save(); err != nil {
		log.Printf("[profile] retire model save failed owner=%q: %v", ownerID, err)
	}
	if err := model.Close(); err != nil {
		log.Printf("[profile] retire model close failed owner=%q: %v", ownerID, err)
	}
}

// flushUserModel 把内存里那份画像落盘（**不关**）。
//
// 退休前要用：读出来的那份是**磁盘上**的，内存里刚采到还没存的东西不在
// 里面 —— 不先落盘，合并进主档案的就少了一段。
func (a *App) flushUserModel(ownerID string) {
	if a == nil {
		return
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	a.userModelsMu.Lock()
	model := a.userModels[ownerID]
	a.userModelsMu.Unlock()
	if model == nil {
		return
	}
	if err := model.Save(); err != nil {
		log.Printf("[profile] flush model save failed owner=%q: %v", ownerID, err)
	}
}
