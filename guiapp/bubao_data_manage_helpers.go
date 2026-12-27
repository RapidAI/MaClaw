package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

// 布宝数据管理面的辅助件。
//
// 放在单独一个文件里：这个面的每一处动作都要落到**别的域**的类型上
// （knowledge.TextSaveRequest 之类的），这些类型不属于布宝，把它们跟布宝
// 的编排逻辑分开，编排那一层一眼看得完。

// knowledgeListOptionsForBubao 是布宝读知识库时的过滤条件。
//
// 空的过滤＝这台电脑上收进来的全部资料（IncludeEmptyOwner 开着：没有归属
// 的那批也是这台电脑收的）。按归属精确过滤会把它们漏掉 —— 布宝看到的
// 知识库会比用户看到的少。
func knowledgeListOptionsForBubao() knowledge.ListSourcesOptions {
	// 空的过滤就是「这个人的整个库」（applyDesktopKnowledgeMembershipRead：
	// 空的 owner 会落到 desktopUserID 并带 lineage，scope 默认是 all）。
	//
	// 这里**不**自己设 IncludeEmptyOwner / OwnerLineage：
	// normalizeKnowledgeListOptions 会把它们改成 false（成员制口径），
	// 自己设了也是白设。
	return knowledge.ListSourcesOptions{}
}

// knowledgeTextSaveRequestForBubao 把一段内容变成知识库的一次存入。
//
// 字段各归各位（别串）：
//
//   - Title 是这份资料叫什么。
//   - Kind 是**哪一类资料**（text / url / markdown …）。知识库认的是固定
//     那套词：分类不是类型 —— 把「笔记」当类型塞进去，后端会归成
//     conversation，存出来的东西和用户在面板上存的不一样。
//   - TopicHint 是这份资料讲什么（分类归这儿）。
//   - Labels 是标签。
//
// 名字空着就用内容开头那一行当标题（知识库自己也要有个能认的名字）。
func knowledgeTextSaveRequestForBubao(content, title, category, kind string, labels []string) knowledge.TextSaveRequest {
	title = strings.TrimSpace(title)
	if title == "" {
		title = knowledgeTitleFromContent(content)
	}
	req := knowledge.TextSaveRequest{
		Text:       content,
		Title:      title,
		SaveScope:  knowledge.SaveScopePersonal,
		AutoLabels: true,
	}
	kind = strings.TrimSpace(kind)
	if kind != "" {
		req.Kind = kind
	}
	if hint := strings.TrimSpace(category); hint != "" {
		req.TopicHint = hint
	}
	if len(labels) > 0 {
		req.Labels = append([]string(nil), labels...)
	}
	return req
}

// knowledgeSourceKindForBubao 布宝给的资料类型。
//
// 知识库认的是固定那套词。给一个不认的，就按「文本」算 —— 布宝这边不拿
// 分类当类型（分类是「讲什么」，类型是「哪一类资料」）。
func knowledgeSourceKindForBubao(fields map[string]interface{}) string {
	return knowledgeSourceKindForBubaoWithTopLevel("", fields)
}

func knowledgeSourceKindForBubaoWithTopLevel(topLevelKind string, fields map[string]interface{}) string {
	kind := strings.ToLower(strings.TrimSpace(topLevelKind))
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(bubaoDataString(fields, "kind")))
	}
	switch kind {
	case knowledge.SourceKindURL, knowledge.SourceKindHTML, knowledge.SourceKindDOCX,
		knowledge.SourceKindDOC, knowledge.SourceKindPDF, knowledge.SourceKindPPTX,
		knowledge.SourceKindPPT, knowledge.SourceKindXLSX, knowledge.SourceKindXLS,
		knowledge.SourceKindCSV, knowledge.SourceKindMarkdown, knowledge.SourceKindText,
		knowledge.SourceKindImage, knowledge.SourceKindConversation:
		return kind
	default:
		return knowledge.SourceKindText
	}
}

// knowledgeTitleFromContent 从内容里取一行能当标题的。
func knowledgeTitleFromContent(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// 太长的行不是标题（那是正文）。
		if len([]rune(line)) > 60 {
			return ""
		}
		return line
	}
	return ""
}

// knowledgeSourceUpdateRequestForBubao 把「要改的字段」变成知识库的一次改。
//
// 只认改得了的几项：标题、话题提示、来源可信度、标签。其余字段布宝改不了
// —— 知识库自己管着，不许从外面写坏。
func knowledgeSourceUpdateRequestForBubao(id string, req BubaoDataWriteRequest) knowledge.SourceUpdateRequest {
	out := knowledge.SourceUpdateRequest{ID: id}
	if title := strings.TrimSpace(req.Name); title != "" {
		out.Title = title
	}
	if hint := strings.TrimSpace(req.Description); hint != "" {
		out.TopicHint = hint
	}
	if fields := req.Fields; len(fields) > 0 {
		if trust, ok := fields["source_trust"].(float64); ok {
			out.SourceTrust = trust
		}
		if labels, ok := fields["labels"].([]interface{}); ok {
			out.Labels = make([]string, 0, len(labels))
			for _, item := range labels {
				if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
					out.Labels = append(out.Labels, text)
				}
			}
		} else if labels, ok := fields["labels"].([]string); ok {
			out.Labels = labels
		}
	}
	if len(req.Tags) > 0 {
		out.Labels = req.Tags
	}
	return out
}
