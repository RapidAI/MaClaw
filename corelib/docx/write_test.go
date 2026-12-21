package docx

import (
	"archive/zip"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// sampleDocument reproduces the coursework contract from the 2026-12-21
// production incident: a 实践小论文 Word document whose format the host could
// not write natively (the model was forced onto xlsx/pdf producers).
func sampleDocument() Document {
	return Document{
		Title:  "触摸信仰的温度——党史馆参观记",
		Byline: "都柏林学院　学号：26371126　姓名：马雨桐",
		Blocks: []Block{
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

func requireDocxPart(t *testing.T, path, part string) string {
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
		data, err := readZipFile(file)
		if err != nil {
			t.Fatalf("read part %s: %v", part, err)
		}
		return string(data)
	}
	t.Fatalf("docx is missing required part %s", part)
	return ""
}

func readZipFile(file *zip.File) ([]byte, error) {
	handle, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	return io.ReadAll(handle)
}

func TestWriteFileProducesValidDocx(t *testing.T) {
	path := filepath.Join(t.TempDir(), "党史馆参观记.docx")
	if err := WriteFile(path, sampleDocument()); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	for _, part := range []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml"} {
		_ = requireDocxPart(t, path, part)
	}
}

func TestWriteFileDocumentXMLCarriesTheCourseworkContract(t *testing.T) {
	path := filepath.Join(t.TempDir(), "essay.docx")
	if err := WriteFile(path, sampleDocument()); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	document := requireDocxPart(t, path, "word/document.xml")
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
				} `xml:"pPr"`
				Runs []struct {
					Properties struct {
						Fonts struct {
							EastAsia string `xml:"eastAsia,attr"`
						} `xml:"rFonts"`
						Bold  string `xml:"b,attr"`
						Size  string `xml:"sz,attr"`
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
	if title.Runs[0].Properties.Bold != "1" && title.Runs[0].Properties.Bold != "true" {
		t.Fatalf("title is not bold: %#v", title.Runs[0].Properties)
	}
	if title.Runs[0].Properties.Size != "28" {
		t.Fatalf("title size (四号=14pt) expected w:sz=28, got %s", title.Runs[0].Properties.Size)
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
	if byline.Runs[0].Properties.Bold == "1" || byline.Runs[0].Properties.Bold == "true" {
		t.Fatalf("byline must not be bold: %#v", byline.Runs[0].Properties)
	}
	if byline.Runs[0].Properties.Fonts.EastAsia != "宋体" {
		t.Fatalf("byline east-asian font expected 宋体, got %q", byline.Runs[0].Properties.Fonts.EastAsia)
	}
	last := paragraphs[len(paragraphs)-1]
	if len(last.Runs) == 0 || last.Runs[0].Properties.Size != "24" {
		t.Fatalf("body size (小四=12pt) expected w:sz=24, got %#v", last.Runs)
	}
}

func TestWriteFileRoundTripsThroughOfficeRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "essay.docx")
	if err := WriteFile(path, sampleDocument()); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	args := map[string]interface{}{"file_path": path, "max_chars": 8000}
	text := agent.ToolReadDocument(args)
	for _, want := range []string{"触摸信仰的温度", "一、在历史现场", "长征展区", "中共一大代表平均年龄二十八岁"} {
		if !strings.Contains(text, want) {
			t.Fatalf("office read_document lost %q from the generated docx:\n%.600s", want, text)
		}
	}
}

func TestWriteFileAppendsExtensionAndCreatesDirectories(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "nested", "dir", "essay")
	if err := WriteFile(path, sampleDocument()); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := os.Stat(path + ".docx"); err != nil {
		t.Fatalf("expected %s.docx to exist: %v", path, err)
	}
}

func TestWriteFileRejectsEmptyDocument(t *testing.T) {
	if err := WriteFile(filepath.Join(t.TempDir(), "empty.docx"), Document{}); err == nil {
		t.Fatalf("empty document must be rejected")
	}
}

func TestResolvedStyleDefaultsAndOverrides(t *testing.T) {
	defaults := resolvedStyle(Style{})
	if defaults.titleFont != "黑体" || defaults.titleSize != 14 {
		t.Fatalf("title defaults: %#v", defaults)
	}
	if defaults.bodyFont != "宋体" || defaults.bodySize != 12 {
		t.Fatalf("body defaults: %#v", defaults)
	}
	if !defaults.indent || defaults.spacing != 1.25 {
		t.Fatalf("spacing defaults: %#v", defaults)
	}
	overridden := resolvedStyle(Style{BodyFont: "仿宋", BodySizePt: 14, LineSpacing: 1.5, NoFirstIndent: true})
	if overridden.bodyFont != "仿宋" || overridden.bodySize != 14 || overridden.spacing != 1.5 || overridden.indent {
		t.Fatalf("style overrides: %#v", overridden)
	}
}

func TestSpacingLineClampsBelowSingle(t *testing.T) {
	if got := spacingLine(0); got != 240 {
		t.Fatalf("spacingLine(0) = %d, want 240", got)
	}
	if got := spacingLine(1.25); got != 300 {
		t.Fatalf("spacingLine(1.25) = %d, want 300", got)
	}
}
