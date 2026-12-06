package agent

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// DataOntologyToolUseSentence is the prompt contract for check and ask.
// The knowledge tool schema repeats this sentence. not_measure does not block prose.
const DataOntologyToolUseSentence = "这两个工具在列表里时，从表里要一个数必须先 data_ontology_check_answerable 再 data_ontology_ask。do_not_fall_back=true 的结果就是答案，禁止再用 knowledge_search 的正文算出一个数。do_not_fall_back=false 的 not_measure 不封锁散文。"

var ontologyDigitRun = regexp.MustCompile(`\d+(?:\.\d+)?`)

type ontologyJudgedResult struct {
	Kind    string   `json:"kind"`
	Covered bool     `json:"covered"`
	Code    string   `json:"code"`
	Value   *float64 `json:"value"`
	Missing []string `json:"missing"`
	Nearest json.RawMessage `json:"nearest"`
}

// RefuseUngroundedMeasureAnswer rewrites a numeric conclusion when this turn
// already judged a measure as uncovered. A not_measure result, a plain refusal,
// and a turn that never judged coverage are left unchanged. An authorized ask
// value is kept; 20 matches 20.0 and does not match 2.
func RefuseUngroundedMeasureAnswer(text string, history []ConversationEntry) string {
	var uncovered *ontologyJudgedResult
	var allowed []float64
	for _, entry := range history {
		if strings.TrimSpace(entry.Role) != "tool" {
			continue
		}
		name := strings.TrimSpace(entry.ToolName)
		if name != "data_ontology_check_answerable" && name != "data_ontology_ask" {
			continue
		}
		body, ok := ontologyToolBody(entry.Content)
		if !ok {
			continue
		}
		var judged ontologyJudgedResult
		if err := json.Unmarshal([]byte(body), &judged); err != nil {
			continue
		}
		if judged.Kind != "measure" {
			continue
		}
		if !judged.Covered {
			copy := judged
			uncovered = &copy
		}
		if name == "data_ontology_ask" && judged.Code == "ok" && judged.Value != nil {
			allowed = append(allowed, *judged.Value)
		}
	}
	if uncovered == nil || text == "" {
		return text
	}
	replacement := ontologyCoveragePhrase(uncovered)
	return ontologyDigitRun.ReplaceAllStringFunc(text, func(run string) string {
		value, err := strconv.ParseFloat(run, 64)
		if err != nil {
			return replacement
		}
		for _, okValue := range allowed {
			if ontologySameNumber(value, okValue) {
				return run
			}
		}
		return replacement
	})
}

func ontologyToolBody(content interface{}) (string, bool) {
	switch typed := content.(type) {
	case string:
		body := strings.TrimSpace(typed)
		if body == "" || !strings.HasPrefix(body, "{") {
			return "", false
		}
		return body, true
	default:
		return "", false
	}
}

func ontologyCoveragePhrase(judged *ontologyJudgedResult) string {
	parts := make([]string, 0, len(judged.Missing)+1)
	for _, item := range judged.Missing {
		if cleaned := ontologyStripDigits(item); cleaned != "" {
			parts = append(parts, cleaned)
		}
	}
	for _, name := range ontologyNearestNames(judged.Nearest) {
		if cleaned := ontologyStripDigits(name); cleaned != "" {
			parts = append(parts, cleaned)
		}
	}
	if len(parts) == 0 {
		return "无法从已确认指标得出"
	}
	return strings.Join(parts, " ")
}

func ontologyNearestNames(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var matches []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &matches); err == nil {
		out := make([]string, 0, len(matches))
		for _, match := range matches {
			if name := strings.TrimSpace(match.Name); name != "" {
				out = append(out, name)
			}
		}
		return out
	}
	var one string
	if err := json.Unmarshal(raw, &one); err == nil && strings.TrimSpace(one) != "" {
		return []string{strings.TrimSpace(one)}
	}
	return nil
}

func ontologyStripDigits(text string) string {
	var b strings.Builder
	for _, r := range text {
		if unicode.IsDigit(r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func ontologySameNumber(left, right float64) bool {
	diff := math.Abs(left - right)
	scale := math.Max(math.Abs(left), math.Abs(right))
	if scale < 1 {
		scale = 1
	}
	return diff <= scale*1e-9
}
