package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

// 布宝的板面摘要 —— 手机上看的那一份。
//
// 桌面端把布宝在盯的那几件活推过来（machine.bubao_status），Hub 存一份，
// 手机来读。它是只读的：手机上看得到进度，不能在这里插需求、不能停任务
// —— 那是桌面端的活。
//
// 这一份走的是已有的 realtime 广播通道（mobileRealtimeBroadcast）：没有新
// 通道、没有新鉴权方式。拉的那一份（GET /api/mobile/bubao/status）与推的那
// 一份同源：推来的就是存的。

const (
	// mobileBubaoStatusMaxTasks 存几件活。
	mobileBubaoStatusMaxTasks = 50
	// mobileBubaoStatusMaxNameRunes 活的名字的长度上限。
	mobileBubaoStatusMaxNameRunes = 120
	// mobileBubaoStatusMaxStageRunes 阶段的长度上限。
	mobileBubaoStatusMaxStageRunes = 64
	// mobileBubaoStatusMaxKeyRunes 键的长度上限。
	//
	// 键是这台机器给的活的身份，手机上不显示它，但它是存下来的东西：
	// 一台机器发来一把很长的键，不该原样进库。
	mobileBubaoStatusMaxKeyRunes = 512
	// mobileBubaoStatusMaxRefRunes 云端会话键（实例 / 任务）的长度上限。
	//
	// 这两个值会进手机的深链（/cloud/task?i=…&t=…），越长越不靠谱。
	mobileBubaoStatusMaxRefRunes = 128
	// mobileBubaoStatusMaxCount 件数的上限。
	mobileBubaoStatusMaxCount = 100000
)

// mobileBubaoTask 是一件活。
type mobileBubaoTask struct {
	Key           string `json:"key"`
	Name          string `json:"name"`
	Bucket        string `json:"bucket"`
	Status        string `json:"status"`
	Stage         string `json:"stage,omitempty"`
	Location      string `json:"location,omitempty"`
	CloudInstance string `json:"cloud_instance,omitempty"`
	CloudTask     string `json:"cloud_task,omitempty"`
	UpdatedAt     string `json:"updated_at,omitempty"`
}

// mobileBubaoStatus 是存下来的那一份摘要。
type mobileBubaoStatus struct {
	Running    int              `json:"running"`
	Waiting    int              `json:"waiting"`
	Settled    int              `json:"settled"`
	Tasks      []mobileBubaoTask `json:"tasks"`
	UpdatedAt  string           `json:"updated_at"`
	MachineID  string           `json:"machine_id,omitempty"`
	ReceivedAt string           `json:"received_at,omitempty"`
}

// mobileBubaoStatuses 存每个账号最新的一份板面摘要。
var mobileBubaoStatuses = struct {
	sync.RWMutex
	items map[string]mobileBubaoStatus
}{
	items: make(map[string]mobileBubaoStatus),
}

// mobileBubaoStatusKey 是一个账号的摘要放在哪。
func mobileBubaoStatusKey(tenantID, userID string) string {
	return strings.TrimSpace(tenantID) + "\x00" + strings.TrimSpace(userID)
}

// mobileBubaoStatusStore 存下最新的一份。
func mobileBubaoStatusStore(tenantID, userID string, snapshot mobileBubaoStatus) {
	mobileBubaoStatuses.Lock()
	mobileBubaoStatuses.items[mobileBubaoStatusKey(tenantID, userID)] = snapshot
	mobileBubaoStatuses.Unlock()
}

// mobileBubaoStatusFor 读一个账号最新的一份。
func mobileBubaoStatusFor(tenantID, userID string) (mobileBubaoStatus, bool) {
	mobileBubaoStatuses.RLock()
	defer mobileBubaoStatuses.RUnlock()
	snapshot, ok := mobileBubaoStatuses.items[mobileBubaoStatusKey(tenantID, userID)]
	return snapshot, ok
}

// MobileBubaoStatusPublisher 把桌面端推来的板面摘要收下、存下、广播出去。
//
// 它实现 ws.BubaoStatusPublisher：WebSocket 那层只知道「有一台机器报了一份
// 板面」，手机那边的事在这里办。
type MobileBubaoStatusPublisher struct{}

// NewMobileBubaoStatusPublisher 建一个收板面摘要的接收端。
func NewMobileBubaoStatusPublisher() *MobileBubaoStatusPublisher {
	return &MobileBubaoStatusPublisher{}
}

// PublishBubaoStatus 收一份板面摘要。
//
// 存下来的和广播出去的是同一份：手机拉到的和推到的不会打架。
func (p *MobileBubaoStatusPublisher) PublishBubaoStatus(ctx context.Context, tenantID, userID, machineID string, payload json.RawMessage) error {
	snapshot, err := parseMobileBubaoStatus(payload)
	if err != nil {
		return err
	}
	snapshot.MachineID = strings.TrimSpace(machineID)
	snapshot.ReceivedAt = time.Now().UTC().Format(time.RFC3339)
	mobileBubaoStatusStore(tenantID, userID, snapshot)
	mobileRealtimeBroadcast(tenantID, userID, map[string]any{
		"type": "bubao_status",
		"task": mobileBubaoStatusPayload(snapshot, true),
	})
	return nil
}

// mobileBubaoStatusPayload 摘要对外的样子。
//
// 拉的那一份和推的那一份同源：手机拉到的和收到的不会打架。
func mobileBubaoStatusPayload(snapshot mobileBubaoStatus, available bool) map[string]any {
	payload := map[string]any{
		"available": available,
		"running":   snapshot.Running,
		"waiting":   snapshot.Waiting,
		"settled":   snapshot.Settled,
		"tasks":     snapshot.Tasks,
	}
	if available {
		payload["updated_at"] = snapshot.UpdatedAt
		payload["machine_id"] = snapshot.MachineID
		payload["received_at"] = snapshot.ReceivedAt
	}
	return payload
}

// parseMobileBubaoStatus 读桌面端推来的那份摘要。
//
// 它是外部进来的数据：长度、件数、段名都要收口，不能让一台机器把手机那边
// 的列表撑爆，也不能让它塞一段不是段名的段。
func parseMobileBubaoStatus(payload json.RawMessage) (mobileBubaoStatus, error) {
	if len(payload) == 0 {
		return mobileBubaoStatus{}, errors.New("empty bubao status payload")
	}
	var incoming struct {
		Running   int               `json:"running"`
		Waiting   int               `json:"waiting"`
		Settled   int               `json:"settled"`
		Tasks     []mobileBubaoTask `json:"tasks"`
		UpdatedAt string            `json:"updated_at"`
	}
	if err := json.Unmarshal(payload, &incoming); err != nil {
		return mobileBubaoStatus{}, fmt.Errorf("invalid bubao status payload: %w", err)
	}
	snapshot := mobileBubaoStatus{
		Running:   clampMobileBubaoCount(incoming.Running),
		Waiting:   clampMobileBubaoCount(incoming.Waiting),
		Settled:   clampMobileBubaoCount(incoming.Settled),
		Tasks:     make([]mobileBubaoTask, 0, len(incoming.Tasks)),
		UpdatedAt: strings.TrimSpace(incoming.UpdatedAt),
	}
	if len(incoming.Tasks) > mobileBubaoStatusMaxTasks {
		incoming.Tasks = incoming.Tasks[:mobileBubaoStatusMaxTasks]
	}
	for _, task := range incoming.Tasks {
		bucket := strings.ToLower(strings.TrimSpace(task.Bucket))
		switch bucket {
		case "running", "waiting", "settled":
		default:
			continue
		}
		snapshot.Tasks = append(snapshot.Tasks, mobileBubaoTask{
			Key:           clipMobileBubaoRunes(strings.TrimSpace(task.Key), mobileBubaoStatusMaxKeyRunes),
			Name:          clipMobileBubaoRunes(strings.TrimSpace(task.Name), mobileBubaoStatusMaxNameRunes),
			Bucket:        bucket,
			Status:        strings.ToLower(strings.TrimSpace(task.Status)),
			Stage:         clipMobileBubaoRunes(strings.TrimSpace(task.Stage), mobileBubaoStatusMaxStageRunes),
			Location:      strings.TrimSpace(task.Location),
			CloudInstance: clipMobileBubaoRunes(strings.TrimSpace(task.CloudInstance), mobileBubaoStatusMaxRefRunes),
			CloudTask:     clipMobileBubaoRunes(strings.TrimSpace(task.CloudTask), mobileBubaoStatusMaxRefRunes),
			UpdatedAt:     strings.TrimSpace(task.UpdatedAt),
		})
	}
	return snapshot, nil
}

// clampMobileBubaoCount 把件数收进一个说得过去的范围。
func clampMobileBubaoCount(count int) int {
	if count < 0 {
		return 0
	}
	if count > mobileBubaoStatusMaxCount {
		return mobileBubaoStatusMaxCount
	}
	return count
}

// clipMobileBubaoRunes 截断一段字。
func clipMobileBubaoRunes(value string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit])
}

// MobileBubaoStatusHandler 读布宝的板面摘要。
//
// GET /api/mobile/bubao/status
func MobileBubaoStatusHandler(identity *auth.IdentityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateViewerRequest(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ownerID := mobilePrincipalOwnerID(principal)
		if ownerID == "" {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer identity missing")
			return
		}
		snapshot, ok := mobileBubaoStatusFor(principal.TenantID, ownerID)
		if !ok {
			// 桌面端还没报过：说「还没有」，不说「0 件在跑」——
			// 没报过和报过 0 是两回事，混起来会让人以为活已经跑完了。
			writeJSON(w, http.StatusOK, mobileBubaoStatusPayload(mobileBubaoStatus{}, false))
			return
		}
		writeJSON(w, http.StatusOK, mobileBubaoStatusPayload(snapshot, true))
	}
}
