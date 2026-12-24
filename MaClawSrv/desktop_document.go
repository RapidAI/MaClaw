package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"html"
	"mime"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

const (
	desktopDocxMIME        = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	desktopDeliverMaxRunes = 100_000
)

// desktopDocument turns arranged text into the file the chat will carry.
// A .docx name is a Word package built from that text. Every other name is
// those text bytes under that name. A file that already exists on the desktop
// is read by path and is not built here.
func desktopDocument(name, content string) (string, string, []byte, error) {
	name, err := desktopDeliverName(name)
	if err != nil {
		return "", "", nil, err
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return "", "", nil, fmt.Errorf("desktop deliver requires content")
	}
	if utf8.RuneCountInString(content) > desktopDeliverMaxRunes || len(content) > desktop.FileBytesMax {
		return "", "", nil, fmt.Errorf("desktop deliver content is too long")
	}
	if strings.HasSuffix(strings.ToLower(name), ".docx") {
		raw, err := desktopDocx(content)
		if err != nil {
			return "", "", nil, err
		}
		return name, desktopDocxMIME, raw, nil
	}
	return name, desktopDeliverMIME(name), []byte(content), nil
}

func desktopDeliverName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") || strings.HasPrefix(name, ".") {
		return "", fmt.Errorf("desktop deliver name is not a file name")
	}
	if utf8.RuneCountInString(name) > 80 {
		return "", fmt.Errorf("desktop deliver name is too long")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("desktop deliver name is not a file name")
		}
	}
	return name, nil
}

// desktopDeliverMIME is the type the chat download uses. An unknown name is
// still sent, as application/octet-stream.
func desktopDeliverMIME(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".docx":
		return desktopDocxMIME
	case ".txt", ".md", ".csv", ".log":
		return "text/plain"
	case ".pdf":
		return "application/pdf"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".json":
		return "application/json"
	case ".html", ".htm":
		return "text/html"
	case ".xml":
		return "application/xml"
	case ".zip":
		return "application/zip"
	case ".pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case "":
		return "application/octet-stream"
	default:
		if kind := mime.TypeByExtension(strings.ToLower(path.Ext(name))); kind != "" {
			media, _, err := mime.ParseMediaType(kind)
			if err == nil && desktopMIMEOK(media) {
				return strings.ToLower(media)
			}
		}
		return "application/octet-stream"
	}
}

func desktopMIMEOK(raw string) bool {
	mimeType := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.IndexByte(mimeType, ';'); i >= 0 {
		mimeType = strings.TrimSpace(mimeType[:i])
	}
	parts := strings.Split(mimeType, "/")
	if len(parts) != 2 {
		return false
	}
	for _, part := range parts {
		if part == "" || len(part) > 127 {
			return false
		}
		for j := 0; j < len(part); j++ {
			c := part[j]
			letter := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
			if j == 0 {
				if !letter {
					return false
				}
				continue
			}
			if !letter && c != '.' && c != '+' && c != '_' && c != '-' {
				return false
			}
		}
	}
	return true
}

func desktopDocx(content string) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	parts := []struct{ name, body string }{
		{"[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
			`</Types>`},
		{"_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
			`</Relationships>`},
		{"word/document.xml", desktopDocumentXML(content)},
		{"word/_rels/document.xml.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"></Relationships>`},
	}
	for _, part := range parts {
		writer, err := zw.Create(part.name)
		if err != nil {
			return nil, err
		}
		if _, err := writer.Write([]byte(part.body)); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func desktopDocumentXML(content string) string {
	var body strings.Builder
	body.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	body.WriteString(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`)
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimRight(line, "\r")
		body.WriteString(`<w:p><w:r><w:t xml:space="preserve">`)
		body.WriteString(html.EscapeString(line))
		body.WriteString(`</w:t></w:r></w:p>`)
	}
	body.WriteString(`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/></w:sectPr></w:body></w:document>`)
	return body.String()
}

// desktopRefuseBrokenPDF runs all server-side PDF quality gates before a PDF
// is delivered to the person: blank first page and images overflowing the page.
func desktopRefuseBrokenPDF(name string, raw []byte) error {
	if err := desktopRefuseBlankPDF(name, raw); err != nil {
		return err
	}
	return desktopRefuseOverflowImagePDF(name, raw)
}

// desktopRefuseBlankPDF rejects a delivered PDF whose first page carries no
// text. A LibreOffice headless export inserts a blank cover when the source
// opened on a title/empty page; the person then opens a file that starts on
// an empty sheet. Only a name ending in .pdf is checked; other types, and a
// file we cannot parse as a PDF, pass through (a non-PDF body returns no
// text and no error from PDFPageBody).
func desktopRefuseBlankPDF(name string, raw []byte) error {
	if !strings.HasSuffix(strings.ToLower(name), ".pdf") || len(raw) == 0 {
		return nil
	}
	body, err := agent.PDFPageBody(raw, 0)
	if err != nil {
		// A file we cannot read is not declared blank: the existing empty/too-
		// large checks already catch the real failures.
		return nil
	}
	if strings.TrimSpace(body) == "" {
		return fmt.Errorf("refused: blank_first_page — the PDF %s starts on an empty page, so it is not delivered. Regenerate it without a cover page, a leading page break, or an empty first paragraph (prefer bot_generate_pdf, which renders Markdown straight to the page), then deliver again", name)
	}
	return nil
}

// desktopRefuseOverflowImagePDF rejects a delivered PDF whose embedded images
// spill past the page bounds. LibreOffice Writer HTML import ignores CSS
// max-width:100% and lays out <img> at raw 96-DPI pixels (1px = 0.75pt), so
// unscaled figures overflow A4 pages and get clipped on the right/bottom.
func desktopRefuseOverflowImagePDF(name string, raw []byte) error {
	if !strings.HasSuffix(strings.ToLower(name), ".pdf") || len(raw) == 0 {
		return nil
	}
	overflows, err := agent.PDFOverflowImages(raw)
	if err != nil || len(overflows) == 0 {
		return nil
	}
	seen := map[int]bool{}
	var pages []string
	for _, ov := range overflows {
		if seen[ov.Page] {
			continue
		}
		seen[ov.Page] = true
		if len(pages) < 8 {
			pages = append(pages, fmt.Sprintf("%d", ov.Page))
		}
	}
	pageList := strings.Join(pages, ", ")
	if len(seen) > len(pages) {
		pageList += fmt.Sprintf(" (+%d more)", len(seen)-len(pages))
	}
	first := overflows[0]
	return fmt.Errorf(
		"refused: image_overflow_page — the PDF %s has %d image(s) overflowing the page on page(s) [%s] (e.g. page %d image %s renders %.0fx%.0fpt, overflow +%.0fpt X / +%.0fpt Y on a %.0fx%.0fpt page), so it is not delivered. "+
			"LibreOffice HTML-to-PDF ignores CSS max-width/width percentages and renders <img> at raw pixels (1px = 0.75pt). "+
			"Fix it by either building a .docx with python-docx add_picture(path, width=Inches(6.0)) and converting with soffice --headless --convert-to pdf, "+
			"or setting explicit HTML attributes width and height on every <img> (width <= 600, preserving aspect ratio; flatten transparent PNGs onto white), then regenerate and deliver again",
		name, len(overflows), pageList, first.Page, first.ImageName, first.ImgWidth, first.ImgHeight, first.OverflowX, first.OverflowY, first.PageWidth, first.PageHeight,
	)
}
