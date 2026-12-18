package pptx

import (
	"fmt"
	"strings"

	ppt "github.com/Vantagics/GoPPT"
)

// OutlineTable is a native editable PowerPoint table on a slide. Headers is
// the optional header row; Rows are the body rows. Every row must have the
// same number of cells (when Headers is set it is the column count).
type OutlineTable struct {
	Title   string     `json:"title,omitempty"`
	Headers []string   `json:"headers,omitempty"`
	Rows    [][]string `json:"rows"`
}

// Table payload ceilings. The managed office schema repeats these as maxItems
// hints; ValidateSlideTables is the actual enforcement.
const (
	MaxSlideTables     = 2
	MaxTableRows       = 12
	MaxTableCols       = 6
	maxTableTitleRunes = 80
)

// ValidateSlideTables rejects a malformed table payload. Shared by the native
// writer, the imported-template filler, and the managed office canonicalizer
// so a bad table never consumes the office grant.
func ValidateSlideTables(tables []OutlineTable) error {
	if len(tables) == 0 {
		return nil
	}
	if len(tables) > MaxSlideTables {
		return fmt.Errorf("pptx_slide_tables_too_many: %d > %d", len(tables), MaxSlideTables)
	}
	for i, table := range tables {
		if title := sanitizeXMLText(strings.TrimSpace(table.Title)); len([]rune(title)) > maxTableTitleRunes {
			return fmt.Errorf("pptx_table_title_too_long: table %d", i+1)
		}
		if len(table.Rows) == 0 {
			return fmt.Errorf("pptx_table_rows_required: table %d", i+1)
		}
		if len(table.Rows) > MaxTableRows {
			return fmt.Errorf("pptx_table_rows_too_many: table %d %d > %d", i+1, len(table.Rows), MaxTableRows)
		}
		cols := len(table.Headers)
		if cols == 0 {
			cols = len(table.Rows[0])
		}
		if cols == 0 {
			return fmt.Errorf("pptx_table_columns_required: table %d", i+1)
		}
		if cols > MaxTableCols {
			return fmt.Errorf("pptx_table_columns_too_many: table %d %d > %d", i+1, cols, MaxTableCols)
		}
		if len(table.Headers) > 0 && len(table.Headers) != cols {
			return fmt.Errorf("pptx_table_row_length_mismatch: table %d header=%d columns=%d", i+1, len(table.Headers), cols)
		}
		for r, row := range table.Rows {
			if len(row) != cols {
				return fmt.Errorf("pptx_table_row_length_mismatch: table %d row %d cells=%d columns=%d", i+1, r+1, len(row), cols)
			}
		}
	}
	return nil
}

// tableMatrix returns the rendered rows: an optional header row followed by
// the body rows, padded to the widest row with empty cells. Validation
// guarantees equal widths for accepted payloads; the padding keeps direct
// callers from panicking on ragged input.
func tableMatrix(spec OutlineTable) [][]string {
	cols := len(spec.Headers)
	for _, row := range spec.Rows {
		if len(row) > cols {
			cols = len(row)
		}
	}
	if cols == 0 {
		return nil
	}
	out := make([][]string, 0, len(spec.Rows)+1)
	if len(spec.Headers) > 0 {
		out = append(out, padTableRow(spec.Headers, cols))
	}
	for _, row := range spec.Rows {
		out = append(out, padTableRow(row, cols))
	}
	return out
}

func padTableRow(row []string, cols int) []string {
	out := make([]string, cols)
	for i := 0; i < cols && i < len(row); i++ {
		out[i] = row[i]
	}
	return out
}

// buildSlideTables lays the slide's tables in a vertical stack inside the
// region. Geometry comes from computeSlideContentLayout, matching the photo
// and chart regions.
func buildSlideTables(slide *ppt.Slide, tables []OutlineTable, x, y, width, height int64, theme deckTheme) error {
	if len(tables) == 0 {
		return nil
	}
	if len(tables) > MaxSlideTables {
		return fmt.Errorf("pptx_slide_tables_too_many: %d > %d", len(tables), MaxSlideTables)
	}
	if width <= 0 || height <= 0 {
		return fmt.Errorf("pptx_slide_tables_no_room")
	}
	slot := height / int64(len(tables))
	for i, spec := range tables {
		tableH := slot - 2*deckGutter
		if tableH <= 0 {
			tableH = slot
		}
		if err := buildGoPPTTable(slide, spec, x, y+int64(i)*slot+deckGutter, width, tableH, theme); err != nil {
			return err
		}
	}
	return nil
}

// buildGoPPTTable renders one OutlineTable into an existing GoPPT slide. The
// imported-template filler uses it for injected tables too, so both paths
// share the same header/body treatment.
func buildGoPPTTable(slide *ppt.Slide, spec OutlineTable, x, y, width, height int64, theme deckTheme) error {
	if slide == nil {
		return nil
	}
	rows := tableMatrix(spec)
	if len(rows) == 0 {
		return nil
	}
	rowCount := len(rows)
	colCount := len(rows[0])
	if width <= 0 || height <= 0 || rowCount == 0 || colCount == 0 {
		return fmt.Errorf("pptx_slide_tables_no_room")
	}
	table := slide.CreateTableShape(rowCount, colCount)
	table.SetWidth(width).SetHeight(height)
	table.BaseShape.SetOffsetX(x).SetOffsetY(y)
	bodySize := 12
	switch {
	case rowCount > 8 || colCount > 4:
		bodySize = 10
	case rowCount <= 4 && colCount <= 3:
		bodySize = 13
	}
	for r := 0; r < rowCount; r++ {
		header := r == 0 && len(spec.Headers) > 0
		for c := 0; c < colCount; c++ {
			cell := table.GetCell(r, c)
			text := ""
			if c < len(rows[r]) {
				text = sanitizeXMLText(strings.TrimSpace(rows[r][c]))
			}
			bg := theme.white
			if header {
				bg = theme.navy
			} else if r%2 == 0 {
				bg = theme.card
			}
			cell.SetFill(ppt.NewFill().SetSolid(bg))
			cell.SetMargins(60000, 60000, 30000, 30000)
			cell.SetAnchor("ctr")
			if text == "" {
				continue
			}
			if len(cell.GetParagraphs()) == 0 {
				cell.SetText("")
			}
			para := cell.GetParagraphs()[0]
			if header {
				para.GetAlignment().SetHorizontal(ppt.HorizontalCenter)
			}
			run := para.CreateTextRun(text)
			size := bodySize
			color := theme.ink
			if header {
				size = bodySize + 1
				color = theme.onDark
			}
			font := run.GetFont().SetName(defaultDeckFont).SetSize(size).SetBold(header).SetColor(color)
			font.NameEA = defaultDeckFont
		}
	}
	return nil
}
