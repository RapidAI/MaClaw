package guiapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/pptx"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

const (
	semanticTrustedOfficeWriteAdapter        = "semantic_write_trusted_office"
	semanticTrustedOfficeWriteImplementation = "trusted-office-write-v1"
	// semanticOfficeArtifactMaxBytes bounds the read-back that registers a
	// written deck/sheet as a deliverable broker artifact. Larger files still
	// succeed as workspace writes; they just skip artifact delivery.
	semanticOfficeArtifactMaxBytes = 32 << 20
)

// semanticOfficeArtifactMIME maps the produced office file extension to the
// artifact contract MIME. The trusted office adapter writes spreadsheets,
// presentations, and Word documents, so any other extension means "not an
// office artifact".
func semanticOfficeArtifactMIME(path string) (string, bool) {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", true
	case ".pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation", true
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document", true
	default:
		return "", false
	}
}

func semanticUnpublishedLegacyOfficeProvider(registered RegisteredTool) bool {
	for _, provision := range registered.CapabilityProvisions {
		if provision.Capability == tool.CapabilityDocumentWriteOffice {
			return true
		}
	}
	return false
}

func semanticTrustedOfficeWriteDefinition() map[string]interface{} {
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        semanticTrustedOfficeWriteAdapter,
			"description": "Write a spreadsheet, a presentation deck, or a Word document into a workspace path. Spreadsheet: path + sheets. Presentation (.pptx): path + title + optional subtitle/theme/purpose + slides. theme is clean, magazine, eink, dashboard, retro, sketch, whiteboard, handmade, research, mckinsey, official, course, finance, aurora, marketing, medical, boardroom, emerald, summit, violet, nova, graphite, a custom style id, or auto (when the user or prompt specifies a style or theme=<id>, pass that exact id in theme). Each slide takes title, optional kicker, optional layout (auto/bullets/cards/timeline/comparison/section/agenda/kpi/quote/closing), bullets, notes, optional images, optional native editable charts (bar/column/bar_h/line/radar/pie/area — PowerPoint chart objects, not pictures), and optional native tables (headers + rows). Mix layouts across slides (agenda, section, cards, timeline, comparison, kpi, charts, quote, closing) so the deck has visual rhythm and follows the chosen style's motif. Word document (.docx): path + document {\"title\" (大标题), \"byline\" (署名行，如 学院　学号　姓名), \"blocks\": [{\"type\": \"heading1|heading2|heading3|para|bullet\", \"text\"}], optional \"style\"}. Defaults are Chinese coursework formatting (title 黑体 bold centered 四号, body 宋体 小四, 1.25 line spacing, two-character first-line indent); override through document.style when the user specifies fonts/sizes/spacing. A Word-document request must use the document form — never deliver an xlsx or PDF in its place. Pass exactly one of sheets, slides, or document; omit the unused keys entirely.",
			"parameters":  semanticTrustedOfficeWriteInvocationSchema(),
		},
	}
}

func semanticTrustedOfficeWriteInvocationSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"path": map[string]interface{}{"type": "string"},
			"sheets": map[string]interface{}{
				"type":        "array",
				"description": "Spreadsheet form (.xlsx). Pass ONLY when writing a spreadsheet; omit this key entirely for a presentation. Never pass both sheets and slides.",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"name": map[string]interface{}{"type": "string"},
						"rows": map[string]interface{}{
							"type": "array",
							"items": map[string]interface{}{
								"type":  "array",
								"items": map[string]interface{}{"type": "string"},
							},
						},
					},
					"required":             []string{"name", "rows"},
					"additionalProperties": false,
				},
			},
			"title":    map[string]interface{}{"type": "string"},
			"subtitle": map[string]interface{}{"type": "string"},
			"theme": map[string]interface{}{
				"type":        "string",
				"description": "Style id: clean, magazine, eink, dashboard, retro, sketch, whiteboard, handmade, research, mckinsey, official, course, finance, aurora, marketing, medical, boardroom, emerald, summit, violet, nova, graphite, any custom style id, or auto. Legacy aliases (business, academic, warm, launch, tech, education, ceremony, minimal, modern, consulting) and Chinese labels also resolve. An explicit id wins; when the user specifies a style or theme=<id>, pass that exact id. 导入模板的 id 由已存文件填字，并替换模板里的表格、图表和图片。",
			},
			"purpose": map[string]interface{}{
				"type":        "string",
				"description": "What the deck is for, in the user's words (答辩, 生日, 季度汇报, 产品发布, 课件, 年会, 战略汇报, 数据看板, 党政汇报, 技术分享, 头脑风暴). Used for automatic style choice when theme is auto.",
			},
			"slides": map[string]interface{}{
				"type":        "array",
				"description": "Presentation form (.pptx). Pass ONLY when writing a presentation; omit this key entirely for a spreadsheet. Never pass both sheets and slides.",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"title": map[string]interface{}{"type": "string"},
						"kicker": map[string]interface{}{
							"type":        "string",
							"description": "Small eyebrow above the slide title.",
						},
						"layout": map[string]interface{}{
							"type":        "string",
							"description": "auto (default), bullets, cards (2-6 points as \"heading：detail\"), timeline (2-6 steps/stages), comparison (2-6 side-by-side contrast points), section, agenda, kpi (bullets as \"value | label\"), quote, or closing. Vary layouts across slides. Photos, charts, and tables stay on the bullet layout.",
						},
						"bullets": map[string]interface{}{
							"type":  "array",
							"items": map[string]interface{}{"type": "string"},
						},
						"notes": map[string]interface{}{"type": "string"},
						"images": map[string]interface{}{
							"type":        "array",
							"description": "Embed local image files on this slide (e.g. photos fetched with download_file). path is a workspace-relative name or an absolute path; width/height are optional explicit sizes in inches (aspect ratio is preserved when omitted).",
							"maxItems":    pptx.MaxSlideImages,
							"items": map[string]interface{}{
								"type": "object",
								"properties": map[string]interface{}{
									"path":   map[string]interface{}{"type": "string"},
									"width":  map[string]interface{}{"type": "number"},
									"height": map[string]interface{}{"type": "number"},
								},
								"required":             []string{"path"},
								"additionalProperties": false,
							},
						},
						"charts": map[string]interface{}{
							"type":        "array",
							"description": "Native PowerPoint charts. chart_type: bar, column, bar_h, line, radar, pie, area (柱状图/雷达图 aliases ok). categories length must match each series.values. pie takes one series.",
							"maxItems":    pptx.MaxSlideCharts,
							"items": map[string]interface{}{
								"type": "object",
								"properties": map[string]interface{}{
									"chart_type": map[string]interface{}{"type": "string"},
									"title":      map[string]interface{}{"type": "string"},
									"categories": map[string]interface{}{
										"type":     "array",
										"maxItems": pptx.MaxChartCategories,
										"items":    map[string]interface{}{"type": "string"},
									},
									"series": map[string]interface{}{
										"type":     "array",
										"maxItems": pptx.MaxChartSeries,
										"items": map[string]interface{}{
											"type": "object",
											"properties": map[string]interface{}{
												"name": map[string]interface{}{"type": "string"},
												"values": map[string]interface{}{
													"type":     "array",
													"maxItems": pptx.MaxChartCategories,
													"items":    map[string]interface{}{"type": "number"},
												},
											},
											"required":             []string{"name", "values"},
											"additionalProperties": false,
										},
									},
								},
								"required":             []string{"chart_type", "categories", "series"},
								"additionalProperties": false,
							},
						},
						"tables": map[string]interface{}{
							"type":        "array",
							"description": "Native PowerPoint tables. headers is the optional header row (column names); rows is an array of row arrays of cell strings. Every row must have the same number of cells as headers (or as the first row when headers is omitted). Keep cells short.",
							"maxItems":    pptx.MaxSlideTables,
							"items": map[string]interface{}{
								"type": "object",
								"properties": map[string]interface{}{
									"title": map[string]interface{}{"type": "string"},
									"headers": map[string]interface{}{
										"type":     "array",
										"maxItems": pptx.MaxTableCols,
										"items":    map[string]interface{}{"type": "string"},
									},
									"rows": map[string]interface{}{
										"type":     "array",
										"maxItems": pptx.MaxTableRows,
										"items": map[string]interface{}{
											"type":     "array",
											"maxItems": pptx.MaxTableCols,
											"items":    map[string]interface{}{"type": "string"},
										},
									},
								},
								"required":             []string{"rows"},
								"additionalProperties": false,
							},
						},
					},
					"required":             []string{"title"},
					"additionalProperties": false,
				},
			},
			"document": map[string]interface{}{
				"type":        "object",
				"description": "Word document form (.docx). Pass ONLY when writing a Word document; omit this key entirely for spreadsheets and presentations. Never deliver an xlsx or PDF in place of a Word document.",
				"properties": map[string]interface{}{
					"title":  map[string]interface{}{"type": "string", "description": "Article headline. 黑体 bold centered (四号 14pt) by default."},
					"byline": map[string]interface{}{"type": "string", "description": "Line under the title: 学院　学号　姓名. 宋体 centered by default."},
					"blocks": map[string]interface{}{
						"type":        "array",
						"description": "Ordered body content. type: heading1/heading2/heading3 (黑体 bold), para (宋体, first-line indent), bullet (list line).",
						"items": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"type": map[string]interface{}{"type": "string", "description": "heading1, heading2, heading3, para, or bullet"},
								"text": map[string]interface{}{"type": "string"},
							},
							"required":             []string{"type", "text"},
							"additionalProperties": false,
						},
					},
					"style": map[string]interface{}{
						"type":        "object",
						"description": "Optional overrides of the coursework defaults: body_font (宋体), body_size_pt (12 小四), title_font (黑体), title_size_pt (14 四号), heading_font (黑体), line_spacing (1.25), no_first_indent (false).",
						"properties": map[string]interface{}{
							"body_font":       map[string]interface{}{"type": "string"},
							"body_size_pt":    map[string]interface{}{"type": "number"},
							"title_font":      map[string]interface{}{"type": "string"},
							"title_size_pt":   map[string]interface{}{"type": "number"},
							"heading_font":    map[string]interface{}{"type": "string"},
							"line_spacing":    map[string]interface{}{"type": "number"},
							"no_first_indent": map[string]interface{}{"type": "boolean"},
						},
						"additionalProperties": false,
					},
				},
				"required":             []string{"blocks"},
				"additionalProperties": false,
			},
		},
		"required":             []string{"path"},
		"additionalProperties": false,
	}
}

// semanticTrustedOfficeWriteArgsAllowed admits exactly one document form:
// spreadsheet (path + sheets) or presentation (path + slides, optional
// title/subtitle). Mixing two non-empty forms or adding any other key is
// rejected before Admit, from semanticOfficeWriteFormAdmission, so a model
// cannot smuggle legacy office-soup arguments and a missing form cannot be
// stored as a failed execution. The adapter calls this again as a backstop.
//
// The rendered schema necessarily declares both forms at once, and models
// habitually fill the unused one with an empty array, a null, or a
// stringified JSON array (observed 2026-08-26: {"slides":[...],"sheets":[]}
// and later both forms as JSON strings). An empty unused form carries no
// intent, so it is dropped here instead of burning the one-shot grant on a
// correctable shape mistake; only two non-empty forms (a genuine mix) or
// two empty forms (ambiguous) are still rejected.
func semanticTrustedOfficeWriteArgsAllowed(args map[string]interface{}) (path string, data map[string]interface{}, err error) {
	var sheets, slides, document, title, subtitle interface{}
	var theme, purpose string
	hasTheme, hasPurpose := false, false
	hasPath, hasSheets, hasSlides, hasDocument := false, false, false, false
	for key, raw := range args {
		switch key {
		case "path":
			value, ok := raw.(string)
			if !ok {
				return "", nil, fmt.Errorf("trusted_office_write_arguments_rejected: path must be a string")
			}
			path, hasPath = value, true
		case "sheets":
			sheets, hasSheets = raw, true
		case "slides":
			slides, hasSlides = raw, true
		case "document":
			document, hasDocument = raw, true
		case "title":
			title = raw
		case "subtitle":
			subtitle = raw
		case "theme":
			value, ok := raw.(string)
			if !ok {
				return "", nil, fmt.Errorf("trusted_office_write_arguments_rejected: theme must be a string")
			}
			theme, hasTheme = value, true
		case "purpose":
			value, ok := raw.(string)
			if !ok {
				return "", nil, fmt.Errorf("trusted_office_write_arguments_rejected: purpose must be a string")
			}
			purpose, hasPurpose = value, true
		default:
			return "", nil, fmt.Errorf("trusted_office_write_arguments_rejected: unexpected key %q; pass path plus exactly one of sheets (spreadsheet), slides (presentation), or document (Word)", key)
		}
	}
	sheetsForm := semanticOfficeDocumentForm(sheets, hasSheets)
	slidesForm := semanticOfficeDocumentForm(slides, hasSlides)
	documentForm := semanticOfficeDocumentObjectForm(document, hasDocument)
	// An empty unused form carries no intent and is dropped (the wash does
	// the same upstream; this backstop tolerates callers that skipped it).
	// Two non-empty forms are a genuine mix — rejected so the model restates
	// a single clear form.
	present := 0
	if sheetsForm.present {
		present++
	}
	if slidesForm.present {
		present++
	}
	if documentForm.present {
		present++
	}
	if present > 1 {
		// The document object form is never "empty" (an empty object reports
		// absent in semanticOfficeDocumentObjectForm), so only the two array
		// forms can yield here.
		if sheetsForm.present && sheetsForm.empty {
			sheetsForm.present = false
			present--
		}
		if slidesForm.present && slidesForm.empty {
			slidesForm.present = false
			present--
		}
	}
	switch {
	case present > 1:
		return "", nil, fmt.Errorf("trusted_office_write_arguments_rejected: pass exactly one of sheets (spreadsheet), slides (presentation), or document (Word), and omit the other keys entirely")
	case present == 0:
		switch ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path))); ext {
		case ".xlsx":
			return "", nil, fmt.Errorf("trusted_office_write_arguments_rejected: an .xlsx path needs sheets, and slides/document must be omitted")
		case ".pptx":
			return "", nil, fmt.Errorf("trusted_office_write_arguments_rejected: a .pptx path needs slides, and sheets/document must be omitted")
		case ".docx":
			return "", nil, fmt.Errorf("trusted_office_write_arguments_rejected: a .docx path needs document, and sheets/slides must be omitted")
		case "":
			return "", nil, fmt.Errorf("trusted_office_write_arguments_rejected: pass exactly one of sheets (spreadsheet), slides (presentation), or document (Word), and omit the other keys entirely")
		default:
			return "", nil, fmt.Errorf("trusted_office_write_arguments_rejected: %s is not a spreadsheet, presentation, or Word document; this tool writes .xlsx (sheets), .pptx (slides), or .docx (document)", ext)
		}
	}
	if !hasPath || strings.TrimSpace(path) == "" {
		return "", nil, fmt.Errorf("trusted_office_write_arguments_rejected: path is required")
	}
	path = strings.TrimSpace(path)
	if err := semanticOfficeWritePathMatchesForm(path, sheetsForm.present, documentForm.present); err != nil {
		return "", nil, err
	}
	if sheetsForm.present {
		return path, map[string]interface{}{"sheets": sheetsForm.value}, nil
	}
	if documentForm.present {
		data = map[string]interface{}{"document": documentForm.value}
		return path, data, nil
	}
	data = map[string]interface{}{"slides": slidesForm.value}
	if title != nil {
		data["title"] = title
	}
	if subtitle != nil {
		data["subtitle"] = subtitle
	}
	if hasTheme && strings.TrimSpace(theme) != "" {
		data["theme"] = strings.TrimSpace(theme)
	}
	if hasPurpose && strings.TrimSpace(purpose) != "" {
		data["purpose"] = strings.TrimSpace(purpose)
	}
	return path, data, nil
}

// semanticOfficeDocumentObjectForm normalizes the Word document form. Unlike
// the array forms there is no meaningful "empty" document — an empty object
// carries no intent and is treated as absent so the mixed-form arbitration
// sees one clear form. A non-empty object is present even when incomplete
// (missing blocks); the schema's required-blocks rule rejects that before a
// grant is consumed, so the arbitration only ever sees real intent here.
func semanticOfficeDocumentObjectForm(raw interface{}, present bool) semanticOfficeForm {
	if !present || raw == nil {
		return semanticOfficeForm{}
	}
	if text, ok := raw.(string); ok {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return semanticOfficeForm{}
		}
		var parsed interface{}
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return semanticOfficeForm{value: raw, present: true}
		}
		raw = parsed
	}
	obj, ok := raw.(map[string]interface{})
	if !ok {
		return semanticOfficeForm{value: raw, present: true}
	}
	if len(obj) == 0 {
		return semanticOfficeForm{}
	}
	return semanticOfficeForm{value: obj, present: true}
}

// semanticOfficeDocumentForm normalizes one optional document form (sheets
// or slides). Absent, null, and empty-string values carry no intent and are
// reported as not present. A string holding a JSON array is unwrapped into
// the array itself; any other string is kept as-is so the writer downstream
// rejects it with its own descriptive error. An empty array stays present
// (an intentionally empty workbook/deck is admissible on its own) and is
// flagged via empty so the caller can drop it only when the other form
// carries the real content.
type semanticOfficeForm struct {
	value   interface{}
	present bool
	empty   bool
}

func semanticOfficeDocumentForm(raw interface{}, present bool) semanticOfficeForm {
	if !present || raw == nil {
		return semanticOfficeForm{}
	}
	if text, ok := raw.(string); ok {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return semanticOfficeForm{}
		}
		var parsed interface{}
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return semanticOfficeForm{value: raw, present: true}
		}
		raw = parsed
	}
	if arr, ok := raw.([]interface{}); ok && len(arr) == 0 {
		return semanticOfficeForm{value: raw, present: true, empty: true}
	}
	return semanticOfficeForm{value: raw, present: true}
}

// semanticOfficeWriteInvocationArgs washes model-supplied office arguments
// before canonical schema validation, the same boundary role as
// semanticGeneratePDFInvocationArgs. The rendered schema declares sheets and
// slides side by side, so models habitually fill the unused half with an
// empty array or null, and weaker models stringify whole arrays (observed
// 2026-08-26 birthday-deck turn: {"slides":[...],"sheets":[]}, then both
// forms as JSON strings). Canonicalization would reject those shapes as
// parameter_schema_invalid and burn the one-shot grant on a correctable
// mistake, so they are normalized here first. Genuinely mixed, unknown, or
// mistyped content passes through unchanged so admission still fails closed.
func semanticOfficeWriteInvocationArgs(argsJSON string) string {
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &parsed) != nil || parsed == nil {
		return argsJSON
	}
	_, sheetsRaw := parsed["sheets"]
	_, slidesRaw := parsed["slides"]
	_, documentRaw := parsed["document"]
	if !sheetsRaw && !slidesRaw && !documentRaw {
		return argsJSON
	}
	sheets := semanticOfficeDocumentForm(parsed["sheets"], sheetsRaw)
	slides := semanticOfficeDocumentForm(parsed["slides"], slidesRaw)
	document := semanticOfficeDocumentObjectForm(parsed["document"], documentRaw)
	changed := false
	// A form whose value carries no intent (null or empty string/object) is
	// not a schema-valid payload; drop the key outright.
	if sheetsRaw && !sheets.present {
		delete(parsed, "sheets")
		sheetsRaw = false
		changed = true
	}
	if slidesRaw && !slides.present {
		delete(parsed, "slides")
		slidesRaw = false
		changed = true
	}
	if documentRaw && !document.present {
		delete(parsed, "document")
		documentRaw = false
		changed = true
	}
	// Several forms arrived: an empty unused form next to a content-bearing
	// form is the model filling the unused half of the schema, not a real mix.
	if sheetsRaw && slidesRaw {
		if sheets.empty && !slides.empty {
			delete(parsed, "sheets")
			changed = true
		} else if slides.empty && !sheets.empty {
			delete(parsed, "slides")
			changed = true
		}
	}
	if sheetsRaw && documentRaw {
		if sheets.empty {
			delete(parsed, "sheets")
			changed = true
		}
	}
	if slidesRaw && documentRaw {
		if slides.empty {
			delete(parsed, "slides")
			changed = true
		}
	}
	// Stringified values are replaced by their parsed form: arrays become
	// schema-valid, anything else is rejected by canonicalization either way.
	if _, ok := parsed["sheets"].(string); ok && sheets.present {
		if _, stillString := sheets.value.(string); !stillString {
			parsed["sheets"] = sheets.value
			changed = true
		}
	}
	if _, ok := parsed["slides"].(string); ok && slides.present {
		if _, stillString := slides.value.(string); !stillString {
			parsed["slides"] = slides.value
			changed = true
		}
	}
	if _, ok := parsed["document"].(string); ok && document.present {
		if _, stillString := document.value.(string); !stillString {
			parsed["document"] = document.value
			changed = true
		}
	}
	if semanticOfficeUnwrapSlideCharts(parsed) {
		changed = true
	}
	if semanticOfficeUnwrapSlideTables(parsed) {
		changed = true
	}
	if semanticOfficeUnwrapSlideImages(parsed) {
		changed = true
	}
	if !changed {
		return argsJSON
	}
	body, err := json.Marshal(parsed)
	if err != nil {
		return argsJSON
	}
	return string(body)
}

// semanticOfficeUnwrapSlideCharts replaces stringified chart arrays (and the
// nested categories/series/values arrays) with parsed arrays. Nested
// stringify is the same correctable mistake as top-level slides.
func semanticOfficeUnwrapSlideCharts(parsed map[string]interface{}) bool {
	slides, ok := parsed["slides"].([]interface{})
	if !ok {
		return false
	}
	changed := false
	for _, item := range slides {
		slide, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if semanticOfficeUnwrapJSONArrayField(slide, "charts") {
			changed = true
		}
		charts, ok := slide["charts"].([]interface{})
		if !ok {
			continue
		}
		for ci, rawChart := range charts {
			if obj, ok := semanticOfficeUnwrapStringifiedObject(rawChart); ok {
				charts[ci] = obj
				rawChart = obj
				changed = true
			}
			chart, ok := rawChart.(map[string]interface{})
			if !ok {
				continue
			}
			if semanticOfficeUnwrapJSONArrayField(chart, "categories") {
				changed = true
			}
			if semanticOfficeUnwrapJSONArrayField(chart, "series") {
				changed = true
			}
			series, ok := chart["series"].([]interface{})
			if !ok {
				continue
			}
			for si, rawSeries := range series {
				if obj, ok := semanticOfficeUnwrapStringifiedObject(rawSeries); ok {
					series[si] = obj
					rawSeries = obj
					changed = true
				}
				seriesObj, ok := rawSeries.(map[string]interface{})
				if !ok {
					continue
				}
				if semanticOfficeUnwrapJSONArrayField(seriesObj, "values") {
					changed = true
				}
			}
		}
	}
	return changed
}

// semanticOfficeUnwrapSlideTables parses stringified tables arrays, their
// headers, and the rows array so a correctable stringify mistake does not burn
// the one-shot office grant.
func semanticOfficeUnwrapSlideTables(parsed map[string]interface{}) bool {
	slides, ok := parsed["slides"].([]interface{})
	if !ok {
		return false
	}
	changed := false
	for _, item := range slides {
		slide, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if semanticOfficeUnwrapJSONArrayField(slide, "tables") {
			changed = true
		}
		tables, ok := slide["tables"].([]interface{})
		if !ok {
			continue
		}
		for ti, rawTable := range tables {
			if obj, ok := semanticOfficeUnwrapStringifiedObject(rawTable); ok {
				tables[ti] = obj
				rawTable = obj
				changed = true
			}
			table, ok := rawTable.(map[string]interface{})
			if !ok {
				continue
			}
			if semanticOfficeUnwrapJSONArrayField(table, "headers") {
				changed = true
			}
			if semanticOfficeUnwrapJSONArrayField(table, "rows") {
				changed = true
			}
			rows, ok := table["rows"].([]interface{})
			if !ok {
				continue
			}
			for i, rawRow := range rows {
				if _, isString := rawRow.(string); !isString {
					continue
				}
				form := semanticOfficeDocumentForm(rawRow, true)
				if _, isArray := form.value.([]interface{}); isArray {
					rows[i] = form.value
					changed = true
				}
			}
		}
	}
	return changed
}

// semanticOfficeUnwrapSlideImages parses stringified images arrays and
// stringified image objects so path resolution and schema validation see the
// object form instead of losing the one-shot grant to a correctable slip.
func semanticOfficeUnwrapSlideImages(parsed map[string]interface{}) bool {
	slides, ok := parsed["slides"].([]interface{})
	if !ok {
		return false
	}
	changed := false
	for _, item := range slides {
		slide, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if semanticOfficeUnwrapJSONArrayField(slide, "images") {
			changed = true
		}
		images, ok := slide["images"].([]interface{})
		if !ok {
			continue
		}
		for ii, rawImage := range images {
			if obj, ok := semanticOfficeUnwrapStringifiedObject(rawImage); ok {
				images[ii] = obj
				changed = true
			}
		}
	}
	return changed
}

// semanticOfficeUnwrapStringifiedObject parses a JSON-string table/chart/image
// element (a common model slip inside an otherwise valid array) into its
// object form. Non-object JSON values are left untouched for schema validation.
func semanticOfficeUnwrapStringifiedObject(raw interface{}) (map[string]interface{}, bool) {
	text, ok := raw.(string)
	if !ok {
		return nil, false
	}
	form := semanticOfficeDocumentForm(text, true)
	obj, ok := form.value.(map[string]interface{})
	if !ok {
		return nil, false
	}
	return obj, true
}

func semanticOfficeUnwrapJSONArrayField(obj map[string]interface{}, key string) bool {
	raw, ok := obj[key]
	if !ok {
		return false
	}
	if _, wasString := raw.(string); !wasString {
		return false
	}
	form := semanticOfficeDocumentForm(raw, true)
	if !form.present {
		return false
	}
	if _, isArray := form.value.([]interface{}); !isArray {
		return false
	}
	obj[key] = form.value
	return true
}

// semanticOfficeWriteBeforeEffect is a refusal that returned before any
// spreadsheet or deck bytes were written. The coordinated caller retracts
// it. trusted_office_write_failed is not this type: the writer already ran,
// and a later file must not erase that outcome.
type semanticOfficeWriteBeforeEffect struct{ error }

func (e semanticOfficeWriteBeforeEffect) Unwrap() error { return e.error }

func officeWriteBeforeEffect(err error) error {
	if err == nil {
		return nil
	}
	return semanticOfficeWriteBeforeEffect{err}
}

func (h *IMMessageHandler) writeTrustedOffice(principalID, path string, data map[string]interface{}) (string, error) {
	if h == nil {
		return "", officeWriteBeforeEffect(fmt.Errorf("trusted_office_write_unavailable"))
	}
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return "", officeWriteBeforeEffect(fmt.Errorf("trusted_office_write_principal_required"))
	}
	if h.semanticTrustedOfficeWrite != nil {
		return h.semanticTrustedOfficeWrite(principalID, path, data)
	}
	workspace := trustedPrincipalBoundWorkspace(h, principalID)
	absPath, err := trustedFileWriteResolvePath(workspace, path)
	if err != nil {
		return "", officeWriteBeforeEffect(err)
	}
	if info, statErr := os.Stat(absPath); statErr == nil && info.IsDir() {
		return "", officeWriteBeforeEffect(fmt.Errorf("trusted_office_write_path_is_directory"))
	}
	if _, isPresentation := data["slides"]; isPresentation {
		if err := resolveOfficeSlideImages(workspace, data); err != nil {
			return "", officeWriteBeforeEffect(err)
		}
		if _, err := agent.WritePPTXDetailed(map[string]interface{}{"path": absPath, "data": data}); err != nil {
			return "", fmt.Errorf("trusted_office_write_failed: %w", err)
		}
		display := trustedFileWriteDisplayPath(workspace, absPath, path)
		return fmt.Sprintf("Wrote presentation %s", display), nil
	}
	if document, isDocument := data["document"]; isDocument {
		if _, err := agent.WriteDocxDetailed(map[string]interface{}{"path": absPath, "data": document}); err != nil {
			return "", fmt.Errorf("trusted_office_write_failed: %w", err)
		}
		display := trustedFileWriteDisplayPath(workspace, absPath, path)
		return fmt.Sprintf("Wrote Word document %s", display), nil
	}
	if _, err := agent.WriteExcelDetailed(map[string]interface{}{"path": absPath, "data": data}); err != nil {
		return "", fmt.Errorf("trusted_office_write_failed: %w", err)
	}
	display := trustedFileWriteDisplayPath(workspace, absPath, path)
	return fmt.Sprintf("Wrote spreadsheet %s", display), nil
}

// resolveOfficeSlideImages rewrites every slide image path in a presentation
// payload to an absolute in-workspace file before the deck renders. Models
// reference photos by artifact name ("pexels-photo-….jpeg") or by the path
// they passed to download_file; both are resolved against the bound
// workspace with the same containment rule as file writes. A path that
// escapes the workspace or does not exist fails the write fail-closed, so a
// typo surfaces as an explicit error instead of a deck with silent gaps.
func resolveOfficeSlideImages(workspace string, data map[string]interface{}) error {
	raw, ok := data["slides"]
	if !ok {
		return nil
	}
	slides, ok := raw.([]interface{})
	if !ok {
		return nil // the writer downstream reports the malformed shape itself
	}
	for _, item := range slides {
		slide, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		images, ok := slide["images"].([]interface{})
		if !ok {
			continue
		}
		for _, rawImage := range images {
			image, ok := rawImage.(map[string]interface{})
			if !ok {
				continue
			}
			path, ok := image["path"].(string)
			if !ok || strings.TrimSpace(path) == "" {
				continue
			}
			abs, err := trustedFileWriteResolvePath(workspace, path)
			if err != nil {
				return fmt.Errorf("trusted_office_write_image_path_rejected: %s (%s)", strings.TrimSpace(path), err.Error())
			}
			if info, statErr := os.Stat(abs); statErr != nil || info.IsDir() {
				return fmt.Errorf("trusted_office_write_image_missing: %s", strings.TrimSpace(path))
			}
			image["path"] = abs
		}
	}
	return nil
}

// semanticCanonicalDetailedRejection carries a pre-execution refusal whose
// detail is model-actionable: it echoes the model's own value (an image path
// it supplied), not schema internals, so narrowing it to the generic
// parameter_schema_invalid text would only hide the fix. The generic oracle
// narrowing in semanticModelParameterRejection stays in place for everything
// else; only this typed error bypasses it.
type semanticCanonicalDetailedRejection struct{ text string }

func (e *semanticCanonicalDetailedRejection) Error() string { return e.text }

// semanticCanonicalRejectionText maps a canonicalization failure to the
// model-facing refusal: detailed pre-execution rejections keep their text,
// shape errors against the rendered schema surface their field path (the
// schema is fully rendered to the model, so the path is no oracle — see
// tool.ParameterError), and only authorization-closure or internal failures
// narrow to the generic schema message.
func semanticCanonicalRejectionText(err error) string {
	var detailed *semanticCanonicalDetailedRejection
	if errors.As(err, &detailed) {
		return detailed.text
	}
	var paramErr *tool.ParameterError
	if errors.As(err, &paramErr) && paramErr.Path != "" {
		text := "[system rejected] " + paramErr.Code + ": " + paramErr.Path
		if hint := strings.TrimSpace(paramErr.Hint); hint != "" {
			text += " (" + hint + ")"
		}
		return text
	}
	return "[system rejected] parameter_schema_invalid"
}

// semanticOfficeSlideImageCheck validates presentation image paths at
// canonicalization time — BEFORE the admission transaction consumes the
// one-shot office grant. The paths are the model's own workspace-relative
// references (typically the Path line reported by download_file), so a
// missing or escaping file is a correctable argument mistake, exactly the
// class §4.12 says must never burn a grant. Running the same check inside
// the adapter instead consumed the grant on a path typo and stranded the
// whole deck turn (2026-08-27 birthday-deck turn: two image_missing
// failures, then "office was not available").
func semanticOfficeSlideImageCheck(workspace, argsJSON string) error {
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &parsed) != nil || parsed == nil {
		return nil
	}
	slides, ok := parsed["slides"].([]interface{})
	if !ok {
		return nil
	}
	for _, item := range slides {
		slide, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		images, ok := slide["images"].([]interface{})
		if !ok {
			continue
		}
		for _, rawImage := range images {
			image, ok := rawImage.(map[string]interface{})
			if !ok {
				continue
			}
			path, ok := image["path"].(string)
			if !ok || strings.TrimSpace(path) == "" {
				continue
			}
			path = strings.TrimSpace(path)
			abs, err := trustedFileWriteResolvePath(workspace, path)
			if err != nil {
				return &semanticCanonicalDetailedRejection{text: fmt.Sprintf("[system rejected] trusted_office_write_image_path_rejected: %s (%s). The call was refused before execution, so the tool remains available: use a path inside the writable directory, then call again.", path, err.Error())}
			}
			if info, statErr := os.Stat(abs); statErr != nil || info.IsDir() {
				return &semanticCanonicalDetailedRejection{text: fmt.Sprintf("[system rejected] trusted_office_write_image_missing: %s. The call was refused before execution, so the tool remains available: reference the image by the workspace-relative Path reported when it was acquired, then call again.%s", path, semanticWorkspaceImageHint(workspace))}
			}
		}
	}
	return nil
}

// semanticOfficeWriteFormAdmission enforces the one-form contract before
// Admit. The rendered schema has to declare sheets and slides together, and
// its only required field is path, so a resume call that carries path, title,
// and purpose is schema-legal. Checking that shape inside the adapter ran
// after Admit and completed the selection as failed. The need was then an
// outcome, and the Word file the host attached later could not discharge it.
func semanticOfficeWriteFormAdmission(canonicalJSON []byte) error {
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalJSON, &args); err != nil || args == nil {
		return &semanticCanonicalDetailedRejection{text: "[system rejected] trusted_office_write_arguments_rejected: arguments must be an object. The call was refused before execution, so the tool remains available."}
	}
	if _, _, err := semanticTrustedOfficeWriteArgsAllowed(args); err != nil {
		return &semanticCanonicalDetailedRejection{text: "[system rejected] " + err.Error() + ". The call was refused before execution, so the tool remains available."}
	}
	return nil
}

// semanticOfficeWritePathMatchesForm rejects a path the writer will not emit.
// Slides are saved as .pptx; any other extension is rewritten to .pptx before
// the bytes are written. Sheets are written as .xlsx at the given path, and
// the Word form as .docx at the given path. A mismatched extension would be
// admitted and would consume the grant on a file that is not the document the
// path names. No extension keeps the writer's own default.
func semanticOfficeWritePathMatchesForm(path string, sheets, document bool) error {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == "" {
		return nil
	}
	if sheets {
		if ext != ".xlsx" {
			return fmt.Errorf("trusted_office_write_arguments_rejected: sheets writes an .xlsx spreadsheet, not %s", ext)
		}
		return nil
	}
	if document {
		if ext != ".docx" {
			return fmt.Errorf("trusted_office_write_arguments_rejected: document writes a .docx Word document, not %s", ext)
		}
		return nil
	}
	if ext != ".pptx" {
		return fmt.Errorf("trusted_office_write_arguments_rejected: slides writes a .pptx presentation, not %s", ext)
	}
	return nil
}

// semanticOfficeSlideChartCheck validates native charts before the office
// grant is consumed, matching the slide-image pre-check.
func semanticOfficeSlideChartCheck(argsJSON string) error {
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &parsed) != nil || parsed == nil {
		return nil
	}
	slides, ok := parsed["slides"].([]interface{})
	if !ok {
		return nil
	}
	for i, item := range slides {
		slide, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		raw, ok := slide["charts"]
		if !ok || raw == nil {
			continue
		}
		body, err := json.Marshal(raw)
		if err != nil {
			return &semanticCanonicalDetailedRejection{text: fmt.Sprintf("[system rejected] trusted_office_write_chart_malformed: slide %d. The call was refused before execution, so the tool remains available: pass charts as objects with chart_type, categories, and series.", i+1)}
		}
		var charts []pptx.OutlineChart
		if err := json.Unmarshal(body, &charts); err != nil {
			return &semanticCanonicalDetailedRejection{text: fmt.Sprintf("[system rejected] trusted_office_write_chart_malformed: slide %d. The call was refused before execution, so the tool remains available: chart_type is a string; categories are strings; series.values are numbers of the same length as categories.", i+1)}
		}
		if err := pptx.ValidateSlideCharts(charts); err != nil {
			return &semanticCanonicalDetailedRejection{text: fmt.Sprintf("[system rejected] %s. The call was refused before execution, so the tool remains available: fix the chart payload and call again.", err.Error())}
		}
	}
	return nil
}

// semanticOfficeSlideTableCheck validates native tables before the office
// grant is consumed, matching the slide-chart pre-check.
func semanticOfficeSlideTableCheck(argsJSON string) error {
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &parsed) != nil || parsed == nil {
		return nil
	}
	slides, ok := parsed["slides"].([]interface{})
	if !ok {
		return nil
	}
	for i, item := range slides {
		slide, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		raw, ok := slide["tables"]
		if !ok || raw == nil {
			continue
		}
		body, err := json.Marshal(raw)
		if err != nil {
			return &semanticCanonicalDetailedRejection{text: fmt.Sprintf("[system rejected] trusted_office_write_table_malformed: slide %d. The call was refused before execution, so the tool remains available: pass tables as objects with rows, and optional headers.", i+1)}
		}
		var tables []pptx.OutlineTable
		if err := json.Unmarshal(body, &tables); err != nil {
			return &semanticCanonicalDetailedRejection{text: fmt.Sprintf("[system rejected] trusted_office_write_table_malformed: slide %d. The call was refused before execution, so the tool remains available: headers are strings; rows is an array of string arrays.", i+1)}
		}
		if err := pptx.ValidateSlideTables(tables); err != nil {
			return &semanticCanonicalDetailedRejection{text: fmt.Sprintf("[system rejected] %s. The call was refused before execution, so the tool remains available: fix the table payload and call again.", err.Error())}
		}
	}
	return nil
}

// semanticWorkspaceImageHint lists the image files currently at the workspace
// root so an image_missing rejection is self-correcting: the model sees what
// actually exists (typically the artifact name reported by download_file)
// instead of guessing suffixes for two more rounds (2026-08-27 birthday-deck
// turn: three rejections on "cat.jpg" while the file was "cat"). Non-image
// files and subdirectories stay out; the list is capped and sorted for
// determinism.
func semanticWorkspaceImageHint(workspace string) string {
	entries, err := os.ReadDir(workspace)
	if err != nil {
		return ""
	}
	images := make([]string, 0, 8)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		switch strings.ToLower(filepath.Ext(entry.Name())) {
		case ".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp", ".svg":
			images = append(images, entry.Name())
		}
	}
	if len(images) == 0 {
		return " No image files currently exist at the workspace root."
	}
	sort.Strings(images)
	if len(images) > 8 {
		images = images[:8]
	}
	return fmt.Sprintf(" Image files currently at the workspace root: %s.", strings.Join(images, ", "))
}

func semanticTrustedOfficeWriteResultProjection(text string) (string, error) {
	if strings.Contains(text, "[voice_base64") || strings.Contains(text, "[file_base64") {
		return "", fmt.Errorf("trusted_office_write_delivery_token")
	}
	if strings.Contains(text, "\"action\"") || strings.Contains(text, "write_excel") {
		return "", fmt.Errorf("trusted_office_write_legacy_name")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("trusted_office_write_empty")
	}
	return text, nil
}
