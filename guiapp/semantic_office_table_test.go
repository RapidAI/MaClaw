package guiapp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTrustedOfficeWriteArgsAllowedKeepsSlideTables(t *testing.T) {
	args := map[string]interface{}{
		"path": "deck.pptx",
		"slides": []interface{}{
			map[string]interface{}{
				"title": "季度数据",
				"tables": []interface{}{
					map[string]interface{}{
						"headers": []interface{}{"季度", "营收"},
						"rows":    []interface{}{[]interface{}{"Q1", "120"}, []interface{}{"Q2", "180"}},
					},
				},
			},
		},
	}
	path, data, err := semanticTrustedOfficeWriteArgsAllowed(args)
	if err != nil {
		t.Fatalf("admission rejected slide tables: %v", err)
	}
	if path != "deck.pptx" {
		t.Fatalf("path lost: %q", path)
	}
	slide := data["slides"].([]interface{})[0].(map[string]interface{})
	tables, ok := slide["tables"].([]interface{})
	if !ok || len(tables) != 1 {
		t.Fatalf("tables stripped by admission: %#v", slide)
	}
}

func TestSemanticOfficeSlideTableCheckIsPreExecution(t *testing.T) {
	good := `{"path":"deck.pptx","slides":[{"title":"t","tables":[{"headers":["季度","营收"],"rows":[["Q1","120"]]}]}]}`
	if err := semanticOfficeSlideTableCheck(good); err != nil {
		t.Fatalf("valid table must pass: %v", err)
	}
	if err := semanticOfficeSlideTableCheck(`{"path":"deck.pptx","slides":[{"title":"t"}]}`); err != nil {
		t.Fatalf("slides without tables must pass: %v", err)
	}
	if err := semanticOfficeSlideTableCheck(`{"path":"book.xlsx","sheets":[]}`); err != nil {
		t.Fatalf("spreadsheet form must pass: %v", err)
	}
	err := semanticOfficeSlideTableCheck(`{"path":"deck.pptx","slides":[{"title":"t","tables":[{"headers":["a","b"],"rows":[["only-one"]]}]}]}`)
	if err == nil || !strings.Contains(err.Error(), "pptx_table_row_length_mismatch") {
		t.Fatalf("ragged table must be rejected: %v", err)
	}
	if err != nil && !strings.Contains(err.Error(), "remains available") {
		t.Fatalf("rejection must state the grant is unconsumed: %v", err)
	}
	err = semanticOfficeSlideTableCheck(`{"path":"deck.pptx","slides":[{"title":"t","tables":[{"rows":[[1,2]]}]}]}`)
	if err == nil || !strings.Contains(err.Error(), "trusted_office_write_table_malformed") {
		t.Fatalf("non-string cells must be rejected: %v", err)
	}
}

func TestSemanticOfficeWriteInvocationArgsUnwrapsStringifiedTables(t *testing.T) {
	in := `{"path":"deck.pptx","slides":[{"title":"t","tables":"[{\"headers\":\"[\\\"季度\\\",\\\"营收\\\"]\",\"rows\":\"[[\\\"Q1\\\",\\\"120\\\"]]\"}]"}]}`
	out := semanticOfficeWriteInvocationArgs(in)
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatal(err)
	}
	slide := parsed["slides"].([]interface{})[0].(map[string]interface{})
	tables, ok := slide["tables"].([]interface{})
	if !ok || len(tables) != 1 {
		t.Fatalf("stringified tables not unwrapped: %#v", slide["tables"])
	}
	table := tables[0].(map[string]interface{})
	if _, ok := table["headers"].([]interface{}); !ok {
		t.Fatalf("stringified headers not unwrapped: %#v", table["headers"])
	}
	if _, ok := table["rows"].([]interface{}); !ok {
		t.Fatalf("stringified rows not unwrapped: %#v", table["rows"])
	}
}

func TestPPTExpertPromptMentionsRichImportedContent(t *testing.T) {
	prompt := builtinPPTXMakerPrompt()
	for _, want := range []string{"tables", "表格", "导入模板"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("expert prompt missing %q", want)
		}
	}
	if !strings.Contains(pptImportSystemPrompt, "pictures") || !strings.Contains(pptImportSystemPrompt, "tables") || !strings.Contains(pptImportSystemPrompt, "charts") {
		t.Fatal("import prompt does not describe table/chart/picture slots")
	}
}

func TestSemanticOfficeWriteInvocationArgsUnwrapsStringifiedTableObjects(t *testing.T) {
	in := `{"path":"deck.pptx","slides":[{"title":"t","tables":["{\"headers\":[\"季度\",\"营收\"],\"rows\":[[\"Q1\",\"120\"]]}"]}]}`
	out := semanticOfficeWriteInvocationArgs(in)
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatal(err)
	}
	slide := parsed["slides"].([]interface{})[0].(map[string]interface{})
	tables, ok := slide["tables"].([]interface{})
	if !ok || len(tables) != 1 {
		t.Fatalf("stringified table objects not unwrapped: %#v", slide["tables"])
	}
	table, ok := tables[0].(map[string]interface{})
	if !ok {
		t.Fatalf("table element is not an object: %#v", tables[0])
	}
	if _, ok := table["headers"].([]interface{}); !ok {
		t.Fatalf("headers not an array after table unwrap: %#v", table["headers"])
	}
	if _, ok := table["rows"].([]interface{}); !ok {
		t.Fatalf("rows not an array after table unwrap: %#v", table["rows"])
	}
	if err := semanticOfficeSlideTableCheck(out); err != nil {
		t.Fatalf("unwrapped table rejected by pre-check: %v", err)
	}
}
