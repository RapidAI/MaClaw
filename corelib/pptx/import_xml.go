package pptx

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
)

// xElem is one XML element with the original byte span kept, so a later edit
// can replace an a:t value without rewriting the rest of the slide.
type xElem struct {
	prefix     string
	local      string
	attrs      map[string]string
	start      int
	end        int
	innerStart int
	innerEnd   int
	selfClose  bool
	text       string
	parent     *xElem
	children   []*xElem
}

func (e *xElem) findAll(local string) []*xElem {
	if e == nil {
		return nil
	}
	var out []*xElem
	var walk func(*xElem)
	walk = func(n *xElem) {
		for _, child := range n.children {
			if child.local == local {
				out = append(out, child)
			}
			walk(child)
		}
	}
	walk(e)
	return out
}

func (e *xElem) attr(name string) string {
	if e == nil || len(e.attrs) == 0 {
		return ""
	}
	if v, ok := e.attrs[name]; ok {
		return v
	}
	var found string
	seen := 0
	for key, v := range e.attrs {
		local := key
		if i := strings.LastIndex(key, ":"); i >= 0 {
			local = key[i+1:]
		}
		if strings.EqualFold(local, name) {
			found = v
			seen++
		}
	}
	if seen == 1 {
		return found
	}
	return ""
}

// attrPrefixed prefers r:id over a bare id when both are present.
func (e *xElem) attrPrefixed(name string) string {
	if e == nil {
		return ""
	}
	bare := ""
	for key, v := range e.attrs {
		local := key
		prefixed := false
		if i := strings.LastIndex(key, ":"); i >= 0 {
			local = key[i+1:]
			prefixed = true
		}
		if !strings.EqualFold(local, name) {
			continue
		}
		if prefixed {
			return v
		}
		bare = v
	}
	return bare
}

func parseXMLTree(b []byte) (*xElem, error) {
	if bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}) {
		b = b[3:]
	}
	root := &xElem{local: "#root"}
	if _, err := parseChildren(b, 0, root); err != nil {
		return nil, err
	}
	root.innerEnd = len(b)
	root.end = len(b)
	return root, nil
}

func documentElement(b []byte) (*xElem, error) {
	root, err := parseXMLTree(b)
	if err != nil {
		return nil, err
	}
	for _, child := range root.children {
		if child.local != "" {
			return child, nil
		}
	}
	return nil, fmt.Errorf("pptx_import_xml: no document element")
}

func parseChildren(b []byte, i int, parent *xElem) (int, error) {
	for i < len(b) {
		if b[i] != '<' {
			j := i
			for j < len(b) && b[j] != '<' {
				j++
			}
			parent.text += unescapeXMLText(string(b[i:j]))
			i = j
			continue
		}
		if bytes.HasPrefix(b[i:], []byte("</")) {
			return i, nil
		}
		if bytes.HasPrefix(b[i:], []byte("<![CDATA[")) {
			// CDATA is literal text content, not markup to skip: a text run
			// stored in CDATA must still be readable for digest and fill.
			const cdataOpen = len("<![CDATA[")
			j := bytes.Index(b[i+cdataOpen:], []byte("]]>"))
			if j < 0 {
				return i, fmt.Errorf("pptx_import_xml: unclosed cdata")
			}
			parent.text += string(b[i+cdataOpen : i+cdataOpen+j])
			i += cdataOpen + j + 3
			continue
		}
		next, err := skipXMLNoise(b, i)
		if err != nil {
			return i, err
		}
		if next != i {
			i = next
			continue
		}
		child, next, err := parseElement(b, i)
		if err != nil {
			return i, err
		}
		child.parent = parent
		parent.children = append(parent.children, child)
		i = next
	}
	return i, nil
}

func skipXMLNoise(b []byte, i int) (int, error) {
	switch {
	case bytes.HasPrefix(b[i:], []byte("<?")):
		j := bytes.Index(b[i:], []byte("?>"))
		if j < 0 {
			return i, fmt.Errorf("pptx_import_xml: unclosed instruction")
		}
		return i + j + 2, nil
	case bytes.HasPrefix(b[i:], []byte("<!--")):
		j := bytes.Index(b[i:], []byte("-->"))
		if j < 0 {
			return i, fmt.Errorf("pptx_import_xml: unclosed comment")
		}
		return i + j + 3, nil
	case bytes.HasPrefix(b[i:], []byte("<![CDATA[")):
		j := bytes.Index(b[i:], []byte("]]>"))
		if j < 0 {
			return i, fmt.Errorf("pptx_import_xml: unclosed cdata")
		}
		return i + j + 3, nil
	default:
		return i, nil
	}
}

func parseElement(b []byte, i int) (*xElem, int, error) {
	start := i
	i++
	if i >= len(b) {
		return nil, start, fmt.Errorf("pptx_import_xml: truncated tag")
	}
	name, i, err := readXMLName(b, i)
	if err != nil {
		return nil, start, err
	}
	el := &xElem{start: start}
	el.prefix, el.local = splitXMLName(name)
	attrs, self, i, err := readXMLAttrs(b, i)
	if err != nil {
		return nil, start, err
	}
	el.attrs = attrs
	el.innerStart = i
	if self {
		el.selfClose = true
		el.innerEnd = i
		el.end = i
		return el, i, nil
	}
	i, err = parseChildren(b, i, el)
	if err != nil {
		return nil, start, err
	}
	el.innerEnd = i
	if !bytes.HasPrefix(b[i:], []byte("</")) {
		return nil, start, fmt.Errorf("pptx_import_xml: %s not closed", name)
	}
	i += 2
	endName, i, err := readXMLName(b, i)
	if err != nil {
		return nil, start, err
	}
	if endName != name {
		return nil, start, fmt.Errorf("pptx_import_xml: %s closed by %s", name, endName)
	}
	for i < len(b) && (b[i] == ' ' || b[i] == '\n' || b[i] == '\r' || b[i] == '\t') {
		i++
	}
	if i >= len(b) || b[i] != '>' {
		return nil, start, fmt.Errorf("pptx_import_xml: %s close tag", name)
	}
	i++
	el.end = i
	return el, i, nil
}

func readXMLName(b []byte, i int) (string, int, error) {
	if i >= len(b) {
		return "", i, fmt.Errorf("pptx_import_xml: missing name")
	}
	start := i
	for i < len(b) {
		c := b[i]
		if c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '>' || c == '/' || c == '=' {
			break
		}
		i++
	}
	if i == start {
		return "", i, fmt.Errorf("pptx_import_xml: missing name")
	}
	return string(b[start:i]), i, nil
}

func readXMLAttrs(b []byte, i int) (map[string]string, bool, int, error) {
	attrs := map[string]string{}
	for i < len(b) {
		for i < len(b) && (b[i] == ' ' || b[i] == '\n' || b[i] == '\r' || b[i] == '\t') {
			i++
		}
		if i >= len(b) {
			return nil, false, i, fmt.Errorf("pptx_import_xml: truncated attributes")
		}
		if b[i] == '>' {
			return attrs, false, i + 1, nil
		}
		if b[i] == '/' {
			if i+1 >= len(b) || b[i+1] != '>' {
				return nil, false, i, fmt.Errorf("pptx_import_xml: bad empty tag")
			}
			return attrs, true, i + 2, nil
		}
		name, next, err := readXMLName(b, i)
		if err != nil {
			return nil, false, i, err
		}
		i = next
		for i < len(b) && (b[i] == ' ' || b[i] == '\n' || b[i] == '\r' || b[i] == '\t') {
			i++
		}
		if i >= len(b) || b[i] != '=' {
			return nil, false, i, fmt.Errorf("pptx_import_xml: attribute %s", name)
		}
		i++
		for i < len(b) && (b[i] == ' ' || b[i] == '\n' || b[i] == '\r' || b[i] == '\t') {
			i++
		}
		if i >= len(b) || (b[i] != '"' && b[i] != '\'') {
			return nil, false, i, fmt.Errorf("pptx_import_xml: attribute %s value", name)
		}
		quote := b[i]
		i++
		valStart := i
		for i < len(b) && b[i] != quote {
			i++
		}
		if i >= len(b) {
			return nil, false, i, fmt.Errorf("pptx_import_xml: attribute %s quote", name)
		}
		attrs[name] = unescapeXMLText(string(b[valStart:i]))
		i++
	}
	return nil, false, i, fmt.Errorf("pptx_import_xml: truncated attributes")
}

func splitXMLName(name string) (string, string) {
	if i := strings.IndexByte(name, ':'); i >= 0 {
		return name[:i], name[i+1:]
	}
	return "", name
}

func unescapeXMLText(s string) string {
	if !strings.Contains(s, "&") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '&' {
			b.WriteByte(s[i])
			i++
			continue
		}
		j := strings.IndexByte(s[i:], ';')
		if j < 0 {
			b.WriteByte(s[i])
			i++
			continue
		}
		ent := s[i+1 : i+j]
		switch ent {
		case "amp":
			b.WriteByte('&')
		case "lt":
			b.WriteByte('<')
		case "gt":
			b.WriteByte('>')
		case "quot":
			b.WriteByte('"')
		case "apos":
			b.WriteByte('\'')
		default:
			if len(ent) > 1 && ent[0] == '#' {
				r, ok := xmlCharRef(ent[1:])
				if ok {
					b.WriteRune(r)
					i += j + 1
					continue
				}
			}
			b.WriteString(s[i : i+j+1])
		}
		i += j + 1
	}
	return b.String()
}

func xmlCharRef(s string) (rune, bool) {
	base := 10
	if strings.HasPrefix(strings.ToLower(s), "x") {
		base = 16
		s = s[1:]
	}
	if s == "" {
		return 0, false
	}
	var n int
	for _, c := range s {
		n *= base
		switch {
		case c >= '0' && c <= '9':
			n += int(c - '0')
		case base == 16 && c >= 'a' && c <= 'f':
			n += int(c-'a') + 10
		case base == 16 && c >= 'A' && c <= 'F':
			n += int(c-'A') + 10
		default:
			return 0, false
		}
	}
	return rune(n), true
}

func escapeXMLText(s string) string {
	s = sanitizeXMLText(s)
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '\n':
			b.WriteString("&#xA;")
		case '\r':
			b.WriteString("&#xD;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

type xmlEdit struct {
	start int
	end   int
	repl  []byte
}

func applyXMLEdits(b []byte, edits []xmlEdit) []byte {
	if len(edits) == 0 {
		return append([]byte(nil), b...)
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var out []byte
	at := 0
	for _, edit := range edits {
		if edit.start < at || edit.end > len(b) || edit.start > edit.end {
			continue
		}
		out = append(out, b[at:edit.start]...)
		out = append(out, edit.repl...)
		at = edit.end
	}
	out = append(out, b[at:]...)
	return out
}
