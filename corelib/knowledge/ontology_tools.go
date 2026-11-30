package knowledge

import "github.com/RapidAI/CodeClaw/corelib/agent"

// ontologyToolUseSentence is the prompt contract for check and ask.
// not_measure does not block prose. A true do_not_fall_back result is the answer.
const ontologyToolUseSentence = "这两个工具在列表里时，从表里要一个数必须先 data_ontology_check_answerable 再 data_ontology_ask。do_not_fall_back=true 的结果就是答案，禁止再用 knowledge_search 的正文算出一个数。do_not_fall_back=false 的 not_measure 不封锁散文。"

// DataOntologyToolDefs is the only JSON schema for the five data-ontology tools.
func DataOntologyToolDefs() []map[string]interface{} {
	question := map[string]interface{}{
		"type":        "string",
		"description": "原句。",
	}
	return []map[string]interface{}{
		agent.ToolDef("data_ontology_readiness",
			"返回数据本体开关、可见数据集数量、各状态计数和已确认指标数。",
			map[string]interface{}{}, nil),
		agent.ToolDef("data_ontology_search_terms",
			"按名称、说明或同义词检索已可见的数据本体术语。query 必填。limit 默认 8，最大 20。这不是列目录。",
			map[string]interface{}{
				"query": map[string]interface{}{"type": "string", "description": "术语、同义词或说明。"},
				"limit": map[string]interface{}{"type": "integer", "description": "默认 8，最大 20。"},
			}, []string{"query"}),
		agent.ToolDef("data_ontology_get_term",
			"读取一条术语，或一个数据集上的术语。term_id 与 dataset_id 至少给一个。列只出现在绑定里。停用列以 broken 出现。",
			map[string]interface{}{
				"term_id":    map[string]interface{}{"type": "string"},
				"dataset_id": map[string]interface{}{"type": "string"},
			}, nil),
		agent.ToolDef("data_ontology_check_answerable",
			"判断这句话能否用一条已确认的数据本体指标回答。"+ontologyToolUseSentence,
			map[string]interface{}{"question": question}, []string{"question"}),
		agent.ToolDef("data_ontology_ask",
			"对一条已确认指标执行一条没有过滤、没有分组的合计。"+ontologyToolUseSentence,
			map[string]interface{}{"question": question}, []string{"question"}),
	}
}
