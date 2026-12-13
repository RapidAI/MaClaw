package user

// shadow 对照记录的**读法**：一处实现，guiapp 与 doctor 共用。
//
// 落盘在 guiapp 层（它知道数据目录在哪），但**读**这一层必须放在这里：
// doctor 在 `corelib/doctor`，够不着 guiapp 的文件 —— 而另一个进程
// （`maclaw-cli doctor`）拿到的运行期状态是空的，看到的只有「本次进程 0 条」。
// 切 on 的判据恰恰是这份记录（§17.1）：核对面读不到它，判据就没法执行。
//
// 记录格式也归这里管：写与读各写一份格式，迟早漂。

import (
	"bufio"
	"encoding/json"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ShadowLogFileName 是对照记录的文件名（数据目录里）。
//
// 写在哪一份文件里由 guiapp 决定（它的数据目录可以改），但**文件名**是
// 约定：doctor 要按同一个名字去找那份文件。
const ShadowLogFileName = "profile_shadow.jsonl"

// ShadowRecord 是一条对照记录。
//
// 与 guiapp 落盘的那份是**同一个结构**（那边是别名）：写与读共用一份格式，
// 字段一改两边一起改。
type ShadowRecord struct {
	// Kind 是「本该发生但没发生」的那一类（见 ShadowKind*）。
	Kind string `json:"kind"`
	// OwnerID 是这条记录属于哪个助手。
	OwnerID string `json:"owner_id,omitempty"`
	// At 是记录时刻（RFC3339）。
	At string `json:"at"`
	// Payload 是「本该注入 / 本该改」的内容。
	Payload string `json:"payload"`
	// Count 是同一条内容一共出现过多少次。
	Count int `json:"count,omitempty"`
	// FirstAt 是这一条**第一次**出现的时刻（At 是最后一次）。
	FirstAt string `json:"first_at,omitempty"`
}

// ShadowLogFacts 是从记录文件现算出来的实况。
type ShadowLogFacts struct {
	// Path 是记录文件的位置。
	Path string
	// Exists 说文件在不在。
	//
	// 文件不在 ≠ 「shadow 一次都没跑过」：也可能是数据目录被改过、GUI 没
	// 起过。诊断面要把这两种可能分开说，不能替运维下结论。
	Exists bool
	// Total 是文件里的**总条数**（收并之前：文件里一条不少）。
	Total int
	// ByKind 是每一类各多少条。
	ByKind map[string]int
	// FirstAt 是最早一条的时刻。
	FirstAt string
	// LastAt 是最近一条的时刻。
	LastAt string
}

// ShadowLogFactsOf 从记录文件现算实况（**只读**）。
//
// 文件不在就报「没有」—— 绝不凭空造一份记录出来（那是「shadow 跑过」的假
// 证据）。另一个进程（`maclaw-cli doctor`）只有磁盘上这份是真的。
func ShadowLogFactsOf(path string) ShadowLogFacts {
	facts := ShadowLogFacts{Path: strings.TrimSpace(path), ByKind: map[string]int{}}
	if facts.Path == "" {
		return facts
	}
	info, err := os.Stat(facts.Path)
	if err != nil || info.IsDir() {
		return facts
	}
	facts.Exists = true
	records, _ := readShadowLogRecords(facts.Path)
	for _, record := range records {
		facts.Total++
		kind := strings.TrimSpace(record.Kind)
		if kind == "" {
			kind = "(未分类)"
		}
		facts.ByKind[kind]++
		at := strings.TrimSpace(record.At)
		if at == "" {
			continue
		}
		if facts.FirstAt == "" || shadowAtBefore(at, facts.FirstAt) {
			facts.FirstAt = at
		}
		if facts.LastAt == "" || shadowAtBefore(facts.LastAt, at) {
			facts.LastAt = at
		}
	}
	return facts
}

// KindSummary 是「各类多少条」的一句话（诊断输出用）。
//
// 顺序按条数从多到少：核对面要看的通常是「注入类」还是「建议类」多。
func (f ShadowLogFacts) KindSummary() string {
	if len(f.ByKind) == 0 {
		return ""
	}
	type item struct {
		kind  string
		count int
	}
	items := make([]item, 0, len(f.ByKind))
	for kind, count := range f.ByKind {
		items = append(items, item{kind: kind, count: count})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].count != items[j].count {
			return items[i].count > items[j].count
		}
		return items[i].kind < items[j].kind
	})
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, item.kind+"×"+strconv.Itoa(item.count))
	}
	return strings.Join(parts, ", ")
}

// ReadShadowLog 读回最近的对照记录（最新的在后）。
//
// 同一条内容的多条记录收成一条（带出现次数与时间范围）—— 注入类记录每轮
// 一条，不收的话一屏全是同一句话，真正要看的会被挤出去（§17.1）。
//
// limit ≤ 0 表示**不限**（要几条给几条）。
func ReadShadowLog(path string, limit int) ([]ShadowRecord, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil
	}
	records, err := readShadowLogRecords(path)
	if err != nil {
		return records, err
	}
	records = CollapseShadowRecords(records)
	if limit > 0 && len(records) > limit {
		records = records[len(records)-limit:]
	}
	return records, nil
}

// CollapseShadowRecords 把同一条内容的多条记录收成一条。
//
// 收的是**核对面板上的读法**，不是文件：文件里一条不少（那是「shadow 跑了
// 多久」的证据 —— doctor 的计数照旧数全部）。收完的每一条带着出现次数与
// 第一次/最后一次的时刻，operator 看到的是「这一路一直在注入同一段东西」，
// 而不是五十遍同一句话。
//
// 按**最后一次**出现的时刻排：核对面板要看的是最近还在发生的那几条。
func CollapseShadowRecords(records []ShadowRecord) []ShadowRecord {
	type entry struct {
		record ShadowRecord
		count  int
		first  string
	}
	byKey := make(map[string]*entry, len(records))
	keys := make([]string, 0, len(records))
	for _, record := range records {
		key := record.Kind + "\x00" + record.OwnerID + "\x00" + record.Payload
		if existing, ok := byKey[key]; ok {
			existing.count++
			if existing.first == "" || (record.At != "" && shadowAtBefore(record.At, existing.first)) {
				existing.first = record.At
			}
			if existing.record.At == "" || (record.At != "" && shadowAtBefore(existing.record.At, record.At)) {
				existing.record.At = record.At
			}
			continue
		}
		byKey[key] = &entry{record: record, count: 1, first: record.At}
		keys = append(keys, key)
	}
	out := make([]ShadowRecord, 0, len(keys))
	for _, key := range keys {
		item := byKey[key]
		item.record.Count = item.count
		item.record.FirstAt = item.first
		out = append(out, item.record)
	}
	sort.SliceStable(out, func(i, j int) bool { return shadowAtBefore(out[i].At, out[j].At) })
	return out
}

// shadowAtBefore 按真实时刻比较两条 RFC3339 时间戳，避免不同时区偏移的字符串
// 按字典序排反；解析失败时退回字符串比较。
func shadowAtBefore(left string, right string) bool {
	lt, lerr := time.Parse(time.RFC3339Nano, strings.TrimSpace(left))
	rt, rerr := time.Parse(time.RFC3339Nano, strings.TrimSpace(right))
	if lerr == nil && rerr == nil {
		return lt.Before(rt)
	}
	return left < right
}

// readShadowLogRecords 把文件里的记录逐行读出来（**不收并**）。
//
// 坏行跳过：文件被裁剪过（trim）时最后一行可能是半截。
func readShadowLogRecords(path string) ([]ShadowRecord, error) {
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer file.Close()
	var records []ShadowRecord
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var record ShadowRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		records = append(records, record)
	}
	if err := scanner.Err(); err != nil {
		return records, err
	}
	return records, nil
}
