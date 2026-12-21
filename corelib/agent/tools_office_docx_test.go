package agent

import (
	"archive/zip"
	"encoding/xml"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/docx"
)

// sampleDocxDocument reproduces the coursework contract from the 2026-12-21
// production incident: a 实践小论文 Word document whose format the host could
// not write natively (the model was forced onto xlsx/pdf producers).
func sampleDocxDocument() docx.Document {
	return docx.Document{
		Title:  "触摸信仰的温度——党史馆参观记",
		Byline: "都柏林学院　学号：26371126　姓名：马雨桐",
		Blocks: []docx.Block{
			{Type: "heading2", Text: "一、在历史现场"},
			{Type: "para", Text: "展厅里的光线被调得很柔和。沿着回字形的参观路线，一百多年的历史被拆解成无数个具体而微的瞬间。"},
			{Type: "para", Text: "再往里走是长征展区。实物布景、声音和光影把雪山草地“搬”进了室内。"},
			{Type: "heading2", Text: "二、回望来路"},
			{Type: "bullet", Text: "中共一大代表平均年龄二十八岁。"},
			{Type: "bullet", Text: "长征途中红军平均每天行军约三十五公里。"},
			{Type: "para", Text: "这次参观给我的，不只是知识的补充，更是一种精神上的“校准”。"},
		},
	}
}

func readDocxPart(t *testing.T, path, part string) string {
	t.Helper()
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("open docx zip: %v", err)
	}
	defer reader.Close()
	for _, file := range reader.File {
		if file.Name != part {
			continue
		}
		handle, err := file.Open()
		if err != nil {
			t.Fatalf("open part %s: %v", part, err)
		}
		defer handle.Close()
		data, err := io.ReadAll(handle)
		if err != nil {
			t.Fatalf("read part %s: %v", part, err)
		}
		return string(data)
	}
	t.Fatalf("docx is missing required part %s", part)
	return ""
}

func TestWriteDocxDetailedProducesValidDocx(t *testing.T) {
	path := filepath.Join(t.TempDir(), "党史馆参观记.docx")
	text, err := WriteDocxDetailed(map[string]interface{}{
		"path": path,
		"data": sampleDocxDocument(),
	})
	if err != nil {
		t.Fatalf("WriteDocxDetailed: %v (text=%s)", err, text)
	}
	if !strings.Contains(text, "党史馆参观记.docx") {
		t.Fatalf("write receipt does not name the file: %s", text)
	}
	for _, part := range []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml"} {
		readDocxPart(t, path, part)
	}
}

func TestWriteDocxDocumentXMLCarriesTheCourseworkContract(t *testing.T) {
	path := filepath.Join(t.TempDir(), "essay.docx")
	if _, err := WriteDocxDetailed(map[string]interface{}{"path": path, "data": sampleDocxDocument()}); err != nil {
		t.Fatalf("WriteDocxDetailed: %v", err)
	}
	document := readDocxPart(t, path, "word/document.xml")
	if !strings.Contains(document, "xmlns:w=") {
		t.Fatalf("document.xml is not namespaced OOXML: %.120s", document)
	}
	var decoded struct {
		XMLName xml.Name `xml:"document"`
		Body    struct {
			Paragraphs []struct {
				Properties struct {
					Spacing struct {
						Line     string `xml:"line,attr"`
						LineRule string `xml:"lineRule,attr"`
					} `xml:"spacing"`
					Indent struct {
						FirstLine string `xml:"firstLine,attr"`
					} `xml:"ind"`
				} `xml:"pPr"`
				Runs []struct {
					Properties struct {
						Fonts struct {
							EastAsia string `xml:"eastAsia,attr"`
						} `xml:"rFonts"`
						Size struct {
							Val string `xml:"val,attr"`
						} `xml:"sz"`
					} `xml:"rPr"`
					Text string `xml:"t"`
				} `xml:"r"`
			} `xml:"p"`
		} `xml:"body"`
	}
	if err := xml.Unmarshal([]byte(document), &decoded); err != nil {
		t.Fatalf("parse document.xml: %v\n%.400s", err, document)
	}
	paragraphs := decoded.Body.Paragraphs
	if len(paragraphs) < 7 {
		t.Fatalf("expected title+byline+5 body paragraphs, got %d", len(paragraphs))
	}
	title := paragraphs[0]
	if len(title.Runs) == 0 || title.Runs[0].Text != "触摸信仰的温度——党史馆参观记" {
		t.Fatalf("first paragraph is not the title: %#v", title.Runs)
	}
	if !strings.Contains(document, "<w:b/>") {
		t.Fatalf("document.xml carries no bold run")
	}
	if title.Runs[0].Properties.Size.Val != "28" {
		t.Fatalf("title size (四号=14pt) expected w:sz=28, got %q", title.Runs[0].Properties.Size.Val)
	}
	if title.Runs[0].Properties.Fonts.EastAsia != "黑体" {
		t.Fatalf("title east-asian font expected 黑体, got %q", title.Runs[0].Properties.Fonts.EastAsia)
	}
	if title.Properties.Spacing.Line != "300" || title.Properties.Spacing.LineRule != "auto" {
		t.Fatalf("1.25 line spacing expected line=300 lineRule=auto, got %#v", title.Properties.Spacing)
	}
	byline := paragraphs[1]
	if len(byline.Runs) == 0 || byline.Runs[0].Text != "都柏林学院　学号：26371126　姓名：马雨桐" {
		t.Fatalf("second paragraph is not the byline: %#v", byline.Runs)
	}
	if byline.Runs[0].Properties.Fonts.EastAsia != "宋体" {
		t.Fatalf("byline east-asian font expected 宋体, got %q", byline.Runs[0].Properties.Fonts.EastAsia)
	}
	last := paragraphs[len(paragraphs)-1]
	if len(last.Runs) == 0 || last.Runs[0].Properties.Size.Val != "24" {
		t.Fatalf("body size (小四=12pt) expected w:sz=24, got %#v", last.Runs)
	}
	if last.Properties.Indent.FirstLine != "480" {
		t.Fatalf("body first-line indent expected 480 twips (two 小四 chars), got %q", last.Properties.Indent.FirstLine)
	}
}

func TestWriteDocxRoundTripsThroughOfficeRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "essay.docx")
	if _, err := WriteDocxDetailed(map[string]interface{}{"path": path, "data": sampleDocxDocument()}); err != nil {
		t.Fatalf("WriteDocxDetailed: %v", err)
	}
	text := ToolReadDocument(map[string]interface{}{"file_path": path, "max_chars": 8000})
	// The pinned OfficeRead extractor silently drops some CJK lines (2026-12-21
	// finding: "一、…"-style section headings and certain short lines vanish
	// from the extracted text while the stored document.xml carries them —
	// pinned at the XML level in the test above). The round-trip asserts the
	// body text the reader keeps.
	for _, want := range []string{"触摸信仰的温度", "长征展区", "中共一大代表平均年龄二十八岁"} {
		if !strings.Contains(text, want) {
			t.Fatalf("office read_document lost %q from the generated docx:\n%.600s", want, text)
		}
	}
}

func TestWriteDocxAppendsExtensionAndRejectsEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "dir", "essay")
	if _, err := WriteDocxDetailed(map[string]interface{}{"path": path, "data": sampleDocxDocument()}); err != nil {
		t.Fatalf("WriteDocxDetailed: %v", err)
	}
	if _, err := WriteDocxDetailed(map[string]interface{}{"path": filepath.Join(dir, "empty.docx"), "data": docx.Document{}}); err == nil {
		t.Fatalf("empty document must be rejected")
	}
	if _, err := WriteDocxDetailed(map[string]interface{}{"path": filepath.Join(dir, "nopath.docx")}); err == nil {
		t.Fatalf("missing data must be rejected")
	}
}

func TestWriteDocxAcceptsStringifiedPayload(t *testing.T) {
	// The writer contract the office dispatch wraps: an alias-less string
	// payload still parses, matching write_pptx's tolerance for stringified
	// JSON from weaker models.
	path := filepath.Join(t.TempDir(), "stringy.docx")
	text, err := WriteDocxDetailed(map[string]interface{}{
		"path": path,
		"data": `{"title":"字符串载荷","blocks":[{"type":"para","text":"正文"}]}`,
	})
	if err != nil {
		t.Fatalf("string payload rejected: %v (text=%s)", err, text)
	}
	if !strings.Contains(text, "stringy.docx") {
		t.Fatalf("receipt missing file name: %s", text)
	}
}

func TestWriteDocxBoundsRejectUnboundedPayloads(t *testing.T) {
	dir := t.TempDir()
	tooMany := docx.Document{Title: "标题", Blocks: make([]docx.Block, docx.MaxBlocks+1)}
	for i := range tooMany.Blocks {
		tooMany.Blocks[i] = docx.Block{Type: "para", Text: "段落"}
	}
	if _, err := WriteDocxDetailed(map[string]interface{}{"path": filepath.Join(dir, "many.docx"), "data": tooMany}); err == nil || !strings.Contains(err.Error(), "blocks_too_many") {
		t.Fatalf("block-count bound err=%v", err)
	}
	tooLong := docx.Document{Title: "标题", Blocks: []docx.Block{{Type: "para", Text: strings.Repeat("字", docx.MaxBlockTextBytes+1)}}}
	if _, err := WriteDocxDetailed(map[string]interface{}{"path": filepath.Join(dir, "long.docx"), "data": tooLong}); err == nil || !strings.Contains(err.Error(), "block_text_too_large") {
		t.Fatalf("block-text bound err=%v", err)
	}
}

// A document without bullets ships no numbering part; a bulleted document
// carries exactly the named style this package registers.
func TestWriteDocxNumberingPartFollowsBullets(t *testing.T) {
	dir := t.TempDir()
	plain := docx.Document{Title: "标题", Blocks: []docx.Block{{Type: "para", Text: "正文段落"}}}
	plainPath := filepath.Join(dir, "plain.docx")
	if _, err := WriteDocxDetailed(map[string]interface{}{"path": plainPath, "data": plain}); err != nil {
		t.Fatalf("plain write: %v", err)
	}
	if part := findDocxPart(t, plainPath, "word/numbering.xml"); part != "" {
		t.Fatalf("bullet-less document carries a numbering part")
	}
	listed := docx.Document{Title: "标题", Blocks: []docx.Block{{Type: "bullet", Text: "列表项"}, {Type: "para", Text: "正文段落"}}}
	listedPath := filepath.Join(dir, "listed.docx")
	if _, err := WriteDocxDetailed(map[string]interface{}{"path": listedPath, "data": listed}); err != nil {
		t.Fatalf("listed write: %v", err)
	}
	if part := findDocxPart(t, listedPath, "word/numbering.xml"); part == "" {
		t.Fatalf("bulleted document is missing word/numbering.xml")
	}
}

func findDocxPart(t *testing.T, path, part string) string {
	t.Helper()
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("open docx zip: %v", err)
	}
	defer reader.Close()
	for _, file := range reader.File {
		if file.Name == part {
			handle, openErr := file.Open()
			if openErr != nil {
				t.Fatalf("open part %s: %v", part, openErr)
			}
			defer handle.Close()
			data, readErr := io.ReadAll(handle)
			if readErr != nil {
				t.Fatalf("read part %s: %v", part, readErr)
			}
			return string(data)
		}
	}
	return ""
}

// A newline inside a block renders as an in-paragraph soft line break (w:br),
// not a raw &#xA; that Word collapses into nothing.
func TestWriteDocxNewlinesBecomeSoftLineBreaks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "poem.docx")
	payload := docx.Document{Title: "标题", Blocks: []docx.Block{
		{Type: "para", Text: "第一行\n第二行\n第三行"},
	}}
	if _, err := WriteDocxDetailed(map[string]interface{}{"path": path, "data": payload}); err != nil {
		t.Fatalf("write: %v", err)
	}
	document := readDocxPart(t, path, "word/document.xml")
	if strings.Count(document, "<w:br/>") != 2 {
		t.Fatalf("expected two soft line breaks in document.xml:\n%.600s", document)
	}
	if strings.Contains(document, "第一行\n第二行") {
		t.Fatalf("raw newline survived inside w:t")
	}
}
