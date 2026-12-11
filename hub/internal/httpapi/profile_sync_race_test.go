package httpapi

// 服务端那份先决条件（「只许创建」+ revision 对不上）在并发下守不住。
//
// 先决条件是**查了再写**：先看云端现在这份在不在、revision 对不对得上，再
// 决定写不写。以前这段没有锁 —— 两个并发请求同时读到「云端还没有」，于是都
// 落盘，**后写的那份把先写的那份盖掉**，而且两边都收到 200。那个「只许创建」
// 的先决条件声称要堵住的首次同步竞态，其实还开着（§4.4 / §4.5：整份
// last-write-wins 会让两台机器互相抹掉）。
//
// 修法照 virtual_repository_sync 的先例：整段读-判-写放在 `profileSyncFileMu`
// 里，GET / DELETE 一并纳入。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"testing"
)

// 并发首次推送：只能有一个赢家。
//
// 「只许创建」这个先决条件存在的理由就是堵住首次同步的竞态 —— 两台刚注册的
// 机器都还没拉过，都带「*」推上来。没有串行化的话两个都读到「云端还没有」，
// 都落盘，输的那份被静默盖掉，而它那台机器还以为自己推成了。
func TestUploadProfileConcurrentCreateOnlyLetsExactlyOneWriterWin(t *testing.T) {
	st, identity, baseDir := newKnowledgeShareHandlerTestDeps(t)
	principal, token := newProfileSyncTestPrincipal(t, st, "profile-race@example.com")
	handler := UploadProfileHandler(identity, baseDir)

	const racers = 8
	type outcome struct {
		code    int
		body    string
		payload string
	}
	start := make(chan struct{})
	outcomes := make(chan outcome, racers)
	var wg sync.WaitGroup
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			payload := fmt.Sprintf(`{"dimensions":{"preferred_languages":{"value":"lang-%d"}}}`, i)
			rec := doKnowledgeShareJSON(t, handler, http.MethodPut, "/api/profile?scope=desktop-user", token, map[string]any{
				"payload":           json.RawMessage(payload),
				"if_match_revision": profileSyncCreateOnlyRevision,
			})
			outcomes <- outcome{code: rec.Code, body: rec.Body.String(), payload: payload}
		}(i)
	}
	close(start)
	wg.Wait()
	close(outcomes)

	winners, conflicts, others := 0, 0, 0
	winnerPayload := ""
	firstOther := ""
	for o := range outcomes {
		switch o.code {
		case http.StatusOK:
			winners++
			winnerPayload = o.payload
		case http.StatusConflict:
			conflicts++
		default:
			others++
			if firstOther == "" {
				firstOther = fmt.Sprintf("%d: %s", o.code, o.body)
			}
		}
	}
	if winners != 1 {
		t.Fatalf("%d concurrent first pushes were told they succeeded, want exactly 1 —— 「只许创建」在并发下没拦住，输的那份被静默盖掉了", winners)
	}
	if conflicts != racers-1 {
		t.Fatalf("got %d conflicts and %d winners, want %d conflicts: 输的那次必须被告知去合并，而不是被当成成功", conflicts, winners, racers-1)
	}
	if others != 0 {
		t.Fatalf("%d concurrent first pushes failed outright (%s) —— 并发写同一份文档不该互相踩坏", others, firstOther)
	}

	// 云端留的那份必须就是赢家的那份：输的那份不能留下。
	_, path := loadProfileSyncMeta(baseDir, principal, "desktop-user")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != winnerPayload {
		t.Fatalf("the cloud document is not the winner's: %s", data)
	}
}

// 拉取和推送并发时，拉到的正文和 revision 必须成对。
//
// revision 就是正文的 sha256。推送落盘是「先写正文、再写 meta」，不串起来的
// 话，一次拉取可能拿到「新正文 + 旧 revision」：客户端把正文收下了，revision
// 却记成旧的，下一次推送白吃一个 409。
func TestUploadProfileConcurrentReadSeesConsistentRevision(t *testing.T) {
	st, identity, baseDir := newKnowledgeShareHandlerTestDeps(t)
	_, token := newProfileSyncTestPrincipal(t, st, "profile-tear@example.com")
	put := UploadProfileHandler(identity, baseDir)
	get := DownloadProfileHandler(identity, baseDir)

	seed := doKnowledgeShareJSON(t, put, http.MethodPut, "/api/profile?scope=desktop-user", token, map[string]any{
		"payload":           json.RawMessage(`{"dimensions":{"communication_style":{"value":"seed"}}}`),
		"if_match_revision": profileSyncCreateOnlyRevision,
	})
	if seed.Code != http.StatusOK {
		t.Fatalf("seed push = %d: %s", seed.Code, seed.Body.String())
	}

	const rounds = 40
	const readers = 4
	const pulls = 25
	for round := 0; round < rounds; round++ {
		// 现在云端那份的 revision（这一轮只有一个写者，它就是当前值）。
		current := doKnowledgeShareJSON(t, get, http.MethodGet, "/api/profile?scope=desktop-user", token, nil)
		if current.Code != http.StatusOK {
			t.Fatalf("round %d: read = %d: %s", round, current.Code, current.Body.String())
		}
		revision := current.Header().Get("X-Profile-Revision")
		payload := fmt.Sprintf(`{"dimensions":{"communication_style":{"value":"style-%d"}}}`, round)

		var wg sync.WaitGroup
		wg.Add(1 + readers)
		go func() {
			defer wg.Done()
			doKnowledgeShareJSON(t, put, http.MethodPut, "/api/profile?scope=desktop-user", token, map[string]any{
				"payload":           json.RawMessage(payload),
				"if_match_revision": revision,
			})
		}()
		for r := 0; r < readers; r++ {
			go func() {
				defer wg.Done()
				// 一直拉到这一轮写完：读者得覆盖整个落盘窗口 —— 读得太快就
				// 根本碰不上「正文换了、meta 还没换」的那一瞬。
				for i := 0; i < pulls; i++ {
					rec := doKnowledgeShareJSON(t, get, http.MethodGet, "/api/profile?scope=desktop-user", token, nil)
					if rec.Code != http.StatusOK {
						continue
					}
					body := rec.Body.String()
					header := rec.Header().Get("X-Profile-Revision")
					sum := sha256.Sum256([]byte(body))
					if hex.EncodeToString(sum[:]) != header {
						t.Errorf("拉到的正文和 revision 不是一对: revision=%s 正文=%s", header, body)
						return
					}
				}
			}()
		}
		wg.Wait()
	}
}

// 云端已经是这份文档时，不该判成冲突。
//
// 照 virtual_repository_sync 的先例：两台机器收敛到同一份文档时，过期的
// if_match 不是真冲突 —— 云端存的正是客户端要写的那份，没什么可合并的。
// 判成冲突的话，客户端会白白走一遍「拉回来合并再推」，而重推只给一次机会。
func TestUploadProfileSameContentIsNotAConflict(t *testing.T) {
	st, identity, baseDir := newKnowledgeShareHandlerTestDeps(t)
	_, token := newProfileSyncTestPrincipal(t, st, "profile-same@example.com")
	handler := UploadProfileHandler(identity, baseDir)
	payload := `{"dimensions":{"communication_style":{"value":"简洁"}}}`

	first := doKnowledgeShareJSON(t, handler, http.MethodPut, "/api/profile?scope=desktop-user", token, map[string]any{
		"payload":           json.RawMessage(payload),
		"if_match_revision": profileSyncCreateOnlyRevision,
	})
	if first.Code != http.StatusOK {
		t.Fatalf("first push = %d: %s", first.Code, first.Body.String())
	}

	again := doKnowledgeShareJSON(t, handler, http.MethodPut, "/api/profile?scope=desktop-user", token, map[string]any{
		"payload":           json.RawMessage(payload),
		"if_match_revision": "stale-revision",
	})
	if again.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: 云端已经是这份文档，不该判成冲突", again.Code)
	}
}
