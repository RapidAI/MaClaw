package agentservice

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/docx"
	"github.com/RapidAI/CodeClaw/corelib/excel"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

const (
	reviewedHostOfficeWriteProviderID     = "core-officewrite"
	reviewedHostOfficeWriteImplementation = "local"
	reviewedHostOfficeWriteAdapterName    = "host_document_write_office"
	reviewedHostOfficeWriteMaxSheets      = 32
	reviewedHostOfficeWriteMaxRows        = 1000
	reviewedHostOfficeWriteMaxCols        = 256
	reviewedHostOfficeWriteMaxBlocks      = docx.MaxBlocks
	reviewedHostOfficeWriteMaxBlockBytes  = docx.MaxBlockTextBytes
)

type reviewedHostOfficeWriter interface {
	WriteReviewedHostOffice(ctx context.Context, principal Principal, path string, data excel.WriteData) (string, error)
	// WriteReviewedHostWord is the Word half of the same workspace write.
	// One interface keeps the adapter's two formats attached together so a
	// catalog that publishes the spreadsheet cannot silently lack the Word
	// document the same capability descriptor promises.
	WriteReviewedHostWord(ctx context.Context, principal Principal, path string, document docx.Document) (string, error)
}

func reviewedHostOfficeWriteInvocationSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"path": map[string]interface{}{"type": "string"},
			"sheets": map[string]interface{}{
				"type": "array",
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
			"document": map[string]interface{}{
				"type":        "object",
				"description": "Word document form (.docx). Pass only when writing a Word document; omit sheets entirely.",
				"properties": map[string]interface{}{
					"title":  map[string]interface{}{"type": "string"},
					"byline": map[string]interface{}{"type": "string"},
					"blocks": map[string]interface{}{
						"type": "array",
						"items": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"type": map[string]interface{}{"type": "string"},
								"text": map[string]interface{}{"type": "string"},
							},
							"required":             []string{"type", "text"},
							"additionalProperties": false,
						},
					},
					"style": map[string]interface{}{
						"type": "object",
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

func reviewedHostOfficeWriteContractDigest() string {
	return coretool.SchemaDigest([]byte("document.write.office:v1:host-officewrite-spreadsheet-word"))
}

// ProjectReviewedHostOfficeWriteProvider projects the host-owned workspace
// document writes: spreadsheets (sheets) and Word documents (document). It is
// not a Skill/MCP discovery entry and must not import GUI office / write_excel.
// The closed schema accepts path plus exactly one of sheets or document.
// Channel, destination, group_name, action, and file_path are rejected.
// Presentation stays unpublished (no native pptx writer on this host layer).
// The host process observes the write, so the handler result is the local
// completion receipt.
func ProjectReviewedHostOfficeWriteProvider(writer reviewedHostOfficeWriter) (coretool.ProviderSpec, map[string]interface{}, hostOwnedRuntimeBinding, error) {
	if writer == nil {
		return coretool.ProviderSpec{}, nil, hostOwnedRuntimeBinding{}, fmt.Errorf("host office writer is unavailable")
	}
	parameters := reviewedHostOfficeWriteInvocationSchema()
	authorization, err := coretool.NewParameterAuthorization(parameters)
	if err != nil {
		return coretool.ProviderSpec{}, nil, hostOwnedRuntimeBinding{}, fmt.Errorf("authorize host office write schema: %w", err)
	}
	invocationDigest, err := dynamicHostInvocationDigest(parameters)
	if err != nil {
		return coretool.ProviderSpec{}, nil, hostOwnedRuntimeBinding{}, err
	}
	contractDigest := reviewedHostOfficeWriteContractDigest()
	bindingSchemaDigest := coretool.SchemaDigest([]byte(strings.Join([]string{
		"host-officewrite-path-forms-v1", contractDigest, invocationDigest,
	}, "\x00")))
	provider := coretool.ProviderSpec{
		AdapterName: reviewedHostOfficeWriteAdapterName,
		Binding: coretool.ProviderBinding{
			Kind:             reviewedHostProviderKind,
			ProviderID:       reviewedHostOfficeWriteProviderID,
			ImplementationID: reviewedHostOfficeWriteImplementation,
			SchemaDigest:     bindingSchemaDigest,
		},
		ParameterAuthorization: authorization,
		Provides: []coretool.CapabilityProvision{
			{Capability: CapabilityOfficeWrite, Qualifiers: map[string]string{QualifierDocumentFormat: DocumentFormatSpreadsheet}, Quality: 1},
			{Capability: CapabilityOfficeWrite, Qualifiers: map[string]string{QualifierDocumentFormat: DocumentFormatWord}, Quality: 1},
		},
		Effects: []coretool.EffectClass{coretool.EffectSensitive},
		Ready:   true,
	}
	definition := map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        "dynamic_provider",
			"description": "",
			"parameters":  parameters,
		},
	}
	return provider, definition, hostOwnedRuntimeBinding{execute: executeReviewedHostOfficeWrite(writer)}, nil
}

func AttachReviewedHostOfficeWriteProvider(catalog DynamicSemanticCatalog, writer reviewedHostOfficeWriter) (DynamicSemanticCatalog, error) {
	provider, definition, host, err := ProjectReviewedHostOfficeWriteProvider(writer)
	if err != nil {
		return DynamicSemanticCatalog{}, err
	}
	if err := catalog.add(provider, definition, dynamicSemanticRuntimeBinding{
		provider: provider.Binding,
		host:     &host,
	}); err != nil {
		return DynamicSemanticCatalog{}, err
	}
	return catalog, nil
}

func executeReviewedHostOfficeWrite(writer reviewedHostOfficeWriter) func(context.Context, Principal, map[string]interface{}) (string, error) {
	return func(ctx context.Context, principal Principal, args map[string]interface{}) (string, error) {
		if writer == nil {
			return "", fmt.Errorf("host_office_write_unavailable")
		}
		path, data, document, err := reviewedHostOfficeWriteArgsAllowed(args)
		if err != nil {
			return "", err
		}
		if document != nil {
			parsed, parseErr := reviewedHostWordDocumentFromArgs(document)
			if parseErr != nil {
				return "", parseErr
			}
			return writer.WriteReviewedHostWord(ctx, principal, path, parsed)
		}
		sheets, err := reviewedHostOfficeSheetsToWriteData(data["sheets"])
		if err != nil {
			return "", err
		}
		return writer.WriteReviewedHostOffice(ctx, principal, path, sheets)
	}
}

func reviewedHostOfficeWriteArgsAllowed(args map[string]interface{}) (path string, data map[string]interface{}, document map[string]interface{}, err error) {
	if len(args) > 2 {
		return "", nil, nil, fmt.Errorf("host_office_write_arguments_rejected")
	}
	path = ""
	var rawSheets, rawDocument interface{}
	hasPath, hasSheets, hasDocument := false, false, false
	for key, raw := range args {
		switch key {
		case "path":
			value, ok := raw.(string)
			if !ok {
				return "", nil, nil, fmt.Errorf("host_office_write_arguments_rejected")
			}
			path, hasPath = value, true
		case "sheets":
			rawSheets, hasSheets = raw, true
		case "document":
			rawDocument, hasDocument = raw, true
		default:
			return "", nil, nil, fmt.Errorf("host_office_write_arguments_rejected")
		}
	}
	if !hasPath || strings.TrimSpace(path) == "" {
		return "", nil, nil, fmt.Errorf("host_office_write_path_required")
	}
	switch {
	case hasSheets && hasDocument:
		return "", nil, nil, fmt.Errorf("host_office_write_arguments_rejected: pass exactly one of sheets or document")
	case hasSheets:
		return path, map[string]interface{}{"sheets": rawSheets}, nil, nil
	case hasDocument:
		obj, ok := rawDocument.(map[string]interface{})
		if !ok {
			return "", nil, nil, fmt.Errorf("host_office_write_arguments_rejected: document must be an object")
		}
		return path, nil, obj, nil
	default:
		return "", nil, nil, fmt.Errorf("host_office_write_arguments_rejected: pass exactly one of sheets or document")
	}
}

// reviewedHostWordDocumentFromArgs folds the closed-schema document object
// into the docx writer model. Unknown keys are already rejected by the
// parameter schema; this validates the shape the writer actually consumes.
func reviewedHostWordDocumentFromArgs(raw map[string]interface{}) (docx.Document, error) {
	var document docx.Document
	if title, ok := raw["title"].(string); ok {
		document.Title = title
	}
	if byline, ok := raw["byline"].(string); ok {
		document.Byline = byline
	}
	rawBlocks, ok := raw["blocks"]
	if !ok {
		return docx.Document{}, fmt.Errorf("host_office_write_arguments_rejected: document.blocks is required")
	}
	items, ok := rawBlocks.([]interface{})
	if !ok || len(items) == 0 {
		return docx.Document{}, fmt.Errorf("host_office_write_arguments_rejected: document.blocks must be a non-empty array")
	}
	if len(items) > reviewedHostOfficeWriteMaxBlocks {
		return docx.Document{}, fmt.Errorf("host_office_write_arguments_rejected: document.blocks exceeds %d entries", reviewedHostOfficeWriteMaxBlocks)
	}
	for _, item := range items {
		block, ok := item.(map[string]interface{})
		if !ok {
			return docx.Document{}, fmt.Errorf("host_office_write_arguments_rejected: document.blocks items must be objects")
		}
		kind, _ := block["type"].(string)
		text, _ := block["text"].(string)
		if len(text) > reviewedHostOfficeWriteMaxBlockBytes {
			return docx.Document{}, fmt.Errorf("host_office_write_arguments_rejected: document.blocks[%d] text exceeds %d bytes", len(document.Blocks)+1, reviewedHostOfficeWriteMaxBlockBytes)
		}
		document.Blocks = append(document.Blocks, docx.Block{Type: kind, Text: text})
	}
	if style, ok := raw["style"].(map[string]interface{}); ok {
		document.Style = reviewedHostWordStyleFromArgs(style)
	}
	return document, nil
}

func reviewedHostWordStyleFromArgs(style map[string]interface{}) docx.Style {
	var out docx.Style
	if text, ok := style["body_font"].(string); ok {
		out.BodyFont = text
	}
	if value, ok := style["body_size_pt"].(float64); ok {
		out.BodySizePt = value
	}
	if text, ok := style["title_font"].(string); ok {
		out.TitleFont = text
	}
	if value, ok := style["title_size_pt"].(float64); ok {
		out.TitleSizePt = value
	}
	if text, ok := style["heading_font"].(string); ok {
		out.HeadingFont = text
	}
	if value, ok := style["line_spacing"].(float64); ok {
		out.LineSpacing = value
	}
	if value, ok := style["no_first_indent"].(bool); ok {
		out.NoFirstIndent = value
	}
	return out
}

func reviewedHostOfficeSheetsToWriteData(raw interface{}) (excel.WriteData, error) {
	items, ok := raw.([]interface{})
	if !ok || len(items) == 0 || len(items) > reviewedHostOfficeWriteMaxSheets {
		return excel.WriteData{}, fmt.Errorf("host_office_write_sheets_rejected")
	}
	out := excel.WriteData{Sheets: make([]excel.WriteSheet, 0, len(items))}
	for _, item := range items {
		sheet, ok := item.(map[string]interface{})
		if !ok {
			return excel.WriteData{}, fmt.Errorf("host_office_write_sheets_rejected")
		}
		name := ""
		var rawRows interface{}
		hasName, hasRows := false, false
		for key, value := range sheet {
			switch key {
			case "name":
				text, ok := value.(string)
				if !ok {
					return excel.WriteData{}, fmt.Errorf("host_office_write_sheets_rejected")
				}
				name, hasName = strings.TrimSpace(text), true
			case "rows":
				rawRows, hasRows = value, true
			default:
				return excel.WriteData{}, fmt.Errorf("host_office_write_sheets_rejected")
			}
		}
		if !hasName || !hasRows || name == "" {
			return excel.WriteData{}, fmt.Errorf("host_office_write_sheets_rejected")
		}
		rows, err := reviewedHostOfficeRowsToWriteCells(rawRows)
		if err != nil {
			return excel.WriteData{}, err
		}
		out.Sheets = append(out.Sheets, excel.WriteSheet{Name: name, Rows: rows})
	}
	return out, nil
}

func reviewedHostOfficeRowsToWriteCells(raw interface{}) ([][]excel.WriteCell, error) {
	items, ok := raw.([]interface{})
	if !ok || len(items) > reviewedHostOfficeWriteMaxRows {
		return nil, fmt.Errorf("host_office_write_rows_rejected")
	}
	out := make([][]excel.WriteCell, 0, len(items))
	for _, item := range items {
		cells, ok := item.([]interface{})
		if !ok || len(cells) > reviewedHostOfficeWriteMaxCols {
			return nil, fmt.Errorf("host_office_write_rows_rejected")
		}
		row := make([]excel.WriteCell, 0, len(cells))
		for _, cell := range cells {
			text, ok := cell.(string)
			if !ok {
				return nil, fmt.Errorf("host_office_write_rows_rejected")
			}
			row = append(row, excel.WriteCell{Value: text})
		}
		out = append(out, row)
	}
	return out, nil
}

func (c *coreAgentCallbacks) WriteReviewedHostOffice(ctx context.Context, principal Principal, path string, data excel.WriteData) (string, error) {
	if c == nil || strings.TrimSpace(c.workspace) == "" {
		return "", fmt.Errorf("host_office_write_unavailable")
	}
	if strings.TrimSpace(principal.TenantID) != strings.TrimSpace(c.principal.TenantID) ||
		strings.TrimSpace(principal.UserID) != strings.TrimSpace(c.principal.UserID) {
		return "", fmt.Errorf("host_office_write_principal_mismatch")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("host_office_write_path_required")
	}
	if len(data.Sheets) == 0 {
		return "", fmt.Errorf("host_office_write_sheets_rejected")
	}
	if ctx != nil {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}
	}
	absPath, err := c.resolveWorkspacePath(path)
	if err != nil {
		return "", err
	}
	if info, statErr := os.Stat(absPath); statErr == nil && info.IsDir() {
		return "", fmt.Errorf("host_office_write_path_is_directory")
	}
	if err := excel.WriteFile(absPath, data); err != nil {
		return "", err
	}
	display := reviewedHostWorkspaceRelative(c.workspace, absPath, path)
	return fmt.Sprintf("Wrote spreadsheet %s", display), nil
}

// WriteReviewedHostWord is the Word half of the reviewed office write. It
// mirrors WriteReviewedHostOffice's containment and receipt contract, so a
// Word document produced on a headless surface lands in the same bound
// workspace with the same completion receipt.
func (c *coreAgentCallbacks) WriteReviewedHostWord(ctx context.Context, principal Principal, path string, document docx.Document) (string, error) {
	if c == nil || strings.TrimSpace(c.workspace) == "" {
		return "", fmt.Errorf("host_office_write_unavailable")
	}
	if strings.TrimSpace(principal.TenantID) != strings.TrimSpace(c.principal.TenantID) ||
		strings.TrimSpace(principal.UserID) != strings.TrimSpace(c.principal.UserID) {
		return "", fmt.Errorf("host_office_write_principal_mismatch")
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("host_office_write_path_required")
	}
	if len(document.Blocks) == 0 && strings.TrimSpace(document.Title) == "" {
		return "", fmt.Errorf("host_office_write_document_rejected: title 与 blocks 不能同时为空")
	}
	if ctx != nil {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}
	}
	absPath, err := c.resolveWorkspacePath(path)
	if err != nil {
		return "", err
	}
	if info, statErr := os.Stat(absPath); statErr == nil && info.IsDir() {
		return "", fmt.Errorf("host_office_write_path_is_directory")
	}
	if err := docx.WriteFile(absPath, document); err != nil {
		return "", err
	}
	display := reviewedHostWorkspaceRelative(c.workspace, absPath, path)
	return fmt.Sprintf("Wrote Word document %s", display), nil
}
