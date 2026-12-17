package agentservice

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

// runOnlineHelpRetrieval searches the shared docs index, then the shared
// source tree when the docs have no usable hit. The result is one tool
// message. Tenant knowledge is included and does not count as a docs hit.
func (c *coreAgentCallbacks) runOnlineHelpRetrieval() (name, argsJSON, result string, ok bool) {
	if c == nil || c.onlineHelpRetrievalRan {
		return "", "", "", false
	}
	c.onlineHelpRetrievalRan = true
	query := strings.TrimSpace(c.userText)
	if query == "" {
		return "", "", "", false
	}
	c.pinOnlineHelpMirrors()
	var b strings.Builder
	if c.knowledgeStore != nil {
		text, hits, failed := c.knowledgeSearch(map[string]interface{}{"query": query, "limit": 5}, true)
		if failed {
			b.WriteString("本租户知识库读取失败。\n")
			b.WriteString(text)
			b.WriteString("\n")
		} else if hits > 0 {
			b.WriteString("本租户知识库：\n")
			b.WriteString(text)
			b.WriteString("\n")
		}
	}
	docsUsable := false
	if c.helpDocsReady {
		indexPath := filepath.Join(filepath.Dir(c.helpPinnedDocs), OnlineHelpDocsIndexName)
		hits, err := SearchOnlineHelpDocs(indexPath, query, 5)
		if err != nil {
			b.WriteString("共享文档索引读取失败：")
			b.WriteString(err.Error())
			b.WriteString("\n")
		} else if len(hits) > 0 {
			docsUsable = true
			b.WriteString("共享文档命中：\n")
			writeOnlineHelpHits(&b, OnlineHelpDocsDirName, hits)
		}
	} else {
		b.WriteString("共享文档镜像还没有发布。\n")
	}
	if !docsUsable {
		if c.helpSourceReady {
			hits, truncated, err := SearchOnlineHelpSource(c.helpPinnedSource, query, 5)
			if err != nil {
				b.WriteString("共享源码检索失败：")
				b.WriteString(err.Error())
				b.WriteString("\n")
			} else if len(hits) > 0 {
				b.WriteString("文档没有可用命中，共享源码命中：\n")
				writeOnlineHelpHits(&b, OnlineHelpMirrorDirName, hits)
				if truncated {
					b.WriteString("源码树没有在时限内看完。\n")
				}
			} else if truncated {
				b.WriteString("文档没有可用命中。源码树没有在时限内看完。\n")
			} else {
				b.WriteString("文档和源码里都没有找到与这个问题对应的内容。\n")
			}
		} else if !c.helpDocsReady {
			b.WriteString("共享源码镜像还没有发布。\n")
		} else {
			b.WriteString("文档没有可用命中，共享源码镜像还没有发布。\n")
		}
	}
	raw, err := json.Marshal(map[string]any{"query": query, "path": OnlineHelpDocsDirName})
	if err != nil {
		return "", "", "", false
	}
	return "ripgrep", string(raw), strings.TrimSpace(b.String()), true
}

func writeOnlineHelpHits(b *strings.Builder, root string, hits []OnlineHelpDocHit) {
	for _, hit := range hits {
		b.WriteString(root)
		b.WriteByte('/')
		b.WriteString(hit.Path)
		if hit.Heading != "" {
			b.WriteString(" （")
			b.WriteString(hit.Heading)
			b.WriteString("）")
		}
		b.WriteByte('\n')
		body := strings.TrimSpace(hit.Body)
		if body != "" {
			b.WriteString(body)
			b.WriteString("\n\n")
		}
	}
}
