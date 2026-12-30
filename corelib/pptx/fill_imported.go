package pptx

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"log"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ImportedSlotMap is the agent's reading of which source slides to keep and
// which words to replace. Generation copies the stored file and fills these.
type ImportedSlotMap struct {
	Slides []ImportedSlideSlot `json:"slides"`
}

// ImportedSlideSlot is one source slide. Index is the digest slide index.
// Texts point at paragraphs in text shapes; Tables, Charts, and Pictures point
// at the slide's native tables, chart frames, and pictures (the same order as
// the import digest). A fill=true rich slot is replaced with the outline
// page's data; when the outline page has none, that source element is dropped
// from the output page so sample content never leaks into the deck.
type ImportedSlideSlot struct {
	Index      int                   `json:"index"`
	Role       string                `json:"role"`
	Clone      string                `json:"clone"`
	Background string                `json:"background,omitempty"`
	Texts      []ImportedTextSlot    `json:"texts"`
	Tables     []ImportedTableSlot   `json:"tables,omitempty"`
	Charts     []ImportedChartSlot   `json:"charts,omitempty"`
	Pictures   []ImportedPictureSlot `json:"pictures,omitempty"`
}

// ImportedTableSlot marks one source table as a data table.
type ImportedTableSlot struct {
	Table  int    `json:"table"`
	Fill   bool   `json:"fill"`
	Sample string `json:"sample,omitempty"`
}

// ImportedChartSlot marks one source chart as a data chart.
type ImportedChartSlot struct {
	Chart  int    `json:"chart"`
	Fill   bool   `json:"fill"`
	Sample string `json:"sample,omitempty"`
}

// ImportedPictureSlot marks one source picture as a content photo slot.
// Logos, QR codes, and layout art stay fill=false (or are omitted).
type ImportedPictureSlot struct {
	Picture int    `json:"picture"`
	Fill    bool   `json:"fill"`
	Sample  string `json:"sample,omitempty"`
}

// ImportedTextSlot points at one paragraph in a text shape.
// Shape is 0-based among shapes that contain text. Fill false leaves every
// a:t in that paragraph unchanged.
type ImportedTextSlot struct {
	Shape     int    `json:"shape"`
	Paragraph int    `json:"paragraph"`
	Fill      bool   `json:"fill"`
	Sample    string `json:"sample,omitempty"`
	Slot      string `json:"slot,omitempty"`
	Template  string `json:"template,omitempty"`
}

// ImportedDeck is one stored template the writer can fill.
type ImportedDeck struct {
	ID         string
	MasterPath string
	Slots      ImportedSlotMap
}

var (
	importedDeckMu  sync.Mutex
	importedDecks   = map[string]ImportedDeck{}
	importedFillNow = func() time.Time { return time.Now() }
)

// SetImportedDecks replaces the in-memory import registry. Nil clears it.
func SetImportedDecks(decks []ImportedDeck) error {
	next := make(map[string]ImportedDeck, len(decks))
	for _, deck := range decks {
		id := strings.ToLower(strings.TrimSpace(deck.ID))
		if id == "" {
			continue
		}
		deck.ID = id
		next[id] = deck
	}
	importedDeckMu.Lock()
	importedDecks = next
	importedDeckMu.Unlock()
	return nil
}

// LookupImportedDeck resolves a theme id. A theme= prefix is ignored.
// auto does not select an imported deck.
func LookupImportedDeck(theme string) (ImportedDeck, bool) {
	key := strings.ToLower(strings.TrimSpace(theme))
	key = strings.TrimSpace(strings.TrimPrefix(key, "theme="))
	switch key {
	case "", "auto", "default", "自动", "默认":
		return ImportedDeck{}, false
	}
	importedDeckMu.Lock()
	deck, ok := importedDecks[key]
	importedDeckMu.Unlock()
	return deck, ok
}

// WriteImportedIfMatched fills a stored template when theme names one.
// A registered deck whose file is missing is an error, not a new blank deck.
func WriteImportedIfMatched(path string, outline Outline) (bool, error) {
	deck, ok := LookupImportedDeck(outline.Theme)
	if !ok {
		return false, nil
	}
	if strings.TrimSpace(deck.MasterPath) == "" {
		log.Printf("[ppt-import] fill miss id=%s", deck.ID)
		return true, fmt.Errorf("导入模板「%s」的源文件不在了", deck.ID)
	}
	if _, err := os.Stat(deck.MasterPath); err != nil {
		log.Printf("[ppt-import] fill miss id=%s", deck.ID)
		return true, fmt.Errorf("导入模板「%s」的源文件不在了", deck.ID)
	}
	if err := FillImportedDeck(path, deck.MasterPath, deck.Slots, outline); err != nil {
		return true, err
	}
	log.Printf("[ppt-import] fill id=%s", deck.ID)
	return true, nil
}

// ValidateImportedSlotMap checks a model slot map against the digest.
func ValidateImportedSlotMap(slots ImportedSlotMap, digest ImportDigest) error {
	if len(slots.Slides) == 0 {
		log.Printf("[ppt-import] slot validate: no slides")
		return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
	}
	seen := map[int]bool{}
	var cover, toc, closing, content int
	filled := false
	for _, slide := range slots.Slides {
		if slide.Index < 0 || slide.Index >= len(digest.Slides) || seen[slide.Index] {
			log.Printf("[ppt-import] slot validate: invalid or duplicate slide index=%d total=%d", slide.Index, len(digest.Slides))
			return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
		}
		seen[slide.Index] = true
		switch slide.Role {
		case "cover":
			cover++
			if slide.Clone != "once" {
				return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
			}
		case "toc":
			toc++
			if slide.Clone != "once" {
				return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
			}
		case "closing", "fixed":
			if slide.Role == "closing" {
				closing++
			}
			if slide.Clone != "once" {
				return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
			}
		case "section":
			if slide.Clone != "per_section" {
				return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
			}
		case "content":
			content++
			if slide.Clone != "per_content" {
				return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
			}
		default:
			return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
		}
		view := digest.Slides[slide.Index]
		if slide.Background != "" && !slideNamesMedia(view, slide.Background) {
			return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
		}
		for _, text := range slide.Texts {
			if text.Shape < 0 || text.Shape >= len(view.Shapes) {
				return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
			}
			shape := view.Shapes[text.Shape]
			if shape.StockPlaceholder {
				return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
			}
			if text.Paragraph < 0 || text.Paragraph >= len(shape.Paragraphs) {
				return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
			}
			if text.Fill {
				filled = true
				if strings.TrimSpace(text.Template) == "" && !knownFillSlot(text.Slot) {
					return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
				}
			}
		}
		seenTable, seenChart, seenPicture := map[int]bool{}, map[int]bool{}, map[int]bool{}
		for _, table := range slide.Tables {
			if table.Table < 0 || table.Table >= len(view.Tables) || seenTable[table.Table] {
				return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
			}
			seenTable[table.Table] = true
			if table.Fill {
				filled = true
			}
		}
		for _, chart := range slide.Charts {
			if chart.Chart < 0 || chart.Chart >= len(view.Charts) || seenChart[chart.Chart] {
				return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
			}
			seenChart[chart.Chart] = true
			if chart.Fill {
				filled = true
			}
		}
		for _, picture := range slide.Pictures {
			if picture.Picture < 0 || picture.Picture >= len(view.Pictures) || seenPicture[picture.Picture] {
				return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
			}
			seenPicture[picture.Picture] = true
			if picture.Fill {
				filled = true
			}
		}
	}
	if cover > 1 || toc > 1 || closing > 1 || content < 1 || !filled {
		log.Printf("[ppt-import] slot validate: cover=%d toc=%d closing=%d content=%d filled=%t", cover, toc, closing, content, filled)
		return importErr("slots", "这份 PPT 的版式没能标成可填的模板")
	}
	return nil
}

func knownFillSlot(slot string) bool {
	switch slot {
	case "title", "subtitle", "date", "toc_item", "section_title", "section_index", "body", "kicker", "speaker", "dept":
		return true
	default:
		return false
	}
}

func slideNamesMedia(slide ImportDigestSlide, name string) bool {
	if slide.Background == name {
		return true
	}
	for _, pic := range slide.Pictures {
		if pic.Media == name {
			return true
		}
	}
	return false
}

// FillImportedDeck copies masterPath to dstPath and replaces fill-in text.
// Image and background relationships stay byte-for-byte. A chart part is kept
// by the first output page that uses it; each later page gets its own copy of
// that chart and of the chart's non-image parts. Only slot-map slides are emitted.
func FillImportedDeck(dstPath, masterPath string, slots ImportedSlotMap, outline Outline) error {
	pkg, err := readImportPackage(masterPath)
	if err != nil {
		return err
	}
	digest, err := digestPackage(pkg)
	if err != nil {
		return err
	}
	if err := ValidateImportedSlotMap(slots, digest); err != nil {
		return err
	}
	if err := validateImportedOutlineRich(outline); err != nil {
		return err
	}
	plans := planImportedSlides(slots, outline)
	if len(plans) == 0 {
		return importErr("slots", "这份大纲没有能填进模板的页")
	}
	files := make(map[string][]byte, len(pkg.files)+len(plans))
	for name, body := range pkg.files {
		if isGeneratedSlidePart(name) {
			continue
		}
		files[name] = body
	}
	pres := files["ppt/presentation.xml"]
	presRoot, err := documentElement(pres)
	if err != nil {
		return importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
	}
	lists := presRoot.findAll("sldIdLst")
	if len(lists) == 0 {
		return importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
	}
	relPrefix := relationshipPrefix(presRoot)
	sldPrefix := lists[0].prefix
	var relIDs []string
	relsPath := "ppt/_rels/presentation.xml.rels"
	nextRel := nextRelationshipID(files[relsPath])
	claimedParts := map[string]bool{}
	mediaToneCache := map[string]bgTone{}
	var orphanParts []string
	for i, plan := range plans {
		part := pkg.slides[plan.source].part
		name := fmt.Sprintf("slide%d.xml", i+1)
		slidePart := "ppt/slides/" + name
		relName := slideRelsName(slidePart)
		var relBytes []byte
		if raw := pkg.files[pkg.slides[plan.source].rels]; len(raw) > 0 {
			relBytes = append([]byte(nil), raw...)
		} else {
			relBytes = []byte(emptyRels)
		}
		slideRaw := pkg.files[part]
		slideRoot, err := documentElement(slideRaw)
		if err != nil {
			return importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
		}
		resolvedDarkBg := resolveSlideDarkBackgroundParsed(slideRoot, relBytes, pkg.files, pkg.width, pkg.height, mediaToneCache)
		edited, err := fillSlideXMLParsed(slideRaw, slideRoot, plan.spec, plan.values, resolvedDarkBg)
		if err != nil {
			return err
		}
		edited, relBytes, dropped, err := applyImportedRichContentWithDark(files, relBytes, edited, plan.spec, plan.values, pkg, resolvedDarkBg)
		if err != nil {
			return err
		}
		orphanParts = append(orphanParts, dropped...)
		relBytes, droppedParts := duplicateSharedSlideParts(files, relBytes, slidePart, claimedParts)
		orphanParts = append(orphanParts, droppedParts...)
		files[slidePart] = edited
		files[relName] = relBytes
		relIDs = append(relIDs, fmt.Sprintf("rId%d", nextRel+i))
	}
	files[relsPath] = rewriteRelationships(files[relsPath], relIDs)
	files["ppt/presentation.xml"] = rewriteSlideList(pres, lists[0], sldPrefix, relPrefix, relIDs)
	files["[Content_Types].xml"] = rewriteContentTypes(files["[Content_Types].xml"], len(plans))
	if removed := pruneOrphanParts(files, orphanParts); len(removed) > 0 {
		files["[Content_Types].xml"] = pruneContentTypeOverrides(files["[Content_Types].xml"], removed)
	}
	if err := writeZipFile(dstPath, files); err != nil {
		return err
	}
	log.Printf("[ppt-import] fill pages=%d", len(plans))
	return nil
}

const emptyRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" +
	`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"></Relationships>`

type importedPlan struct {
	source int
	spec   ImportedSlideSlot
	values fillValues
}

type fillValues struct {
	title, subtitle, kicker, body string
	sectionTitle, sectionIndex    string
	toc                           []string
	date, speaker, dept           string
	page                          outlinePage
}

func planImportedSlides(slots ImportedSlotMap, outline Outline) []importedPlan {
	ordered := append([]ImportedSlideSlot(nil), slots.Slides...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Index < ordered[j].Index })
	hasCover := false
	var sectionSpecs, contentSpecs []ImportedSlideSlot
	for _, slide := range ordered {
		switch slide.Role {
		case "cover":
			hasCover = true
		case "section":
			sectionSpecs = append(sectionSpecs, slide)
		case "content":
			contentSpecs = append(contentSpecs, slide)
		}
	}
	agenda, flow, sections, contents, closing, fallbackSubtitle := classifyOutline(outline, hasCover)
	toc := agenda
	if len(toc) == 0 {
		for _, section := range sections {
			if t := strings.TrimSpace(section.title); t != "" {
				toc = append(toc, t)
			}
		}
	}
	if len(agenda) == 0 && len(toc) < 2 {
		seenTOC := make(map[string]bool, len(toc)+len(contents))
		for _, t := range toc {
			seenTOC[t] = true
		}
		for _, c := range contents {
			t := strings.TrimSpace(c.title)
			if t == "" || seenTOC[t] {
				continue
			}
			seenTOC[t] = true
			toc = append(toc, t)
		}
	}
	subtitle := strings.TrimSpace(outline.Subtitle)
	if subtitle == "" {
		subtitle = fallbackSubtitle
	}
	base := fillValues{
		date:     importedFillNow().Format("2006-01-02"),
		speaker:  subtitle,
		toc:      toc,
		title:    strings.TrimSpace(outline.Title),
		subtitle: subtitle,
	}
	var plans []importedPlan
	bodyEmitted := false
	for _, slide := range ordered {
		switch slide.Role {
		case "cover", "fixed":
			plans = append(plans, importedPlan{source: slide.Index, spec: slide, values: base})
		case "toc":
			if len(toc) == 0 {
				continue
			}
			values := base
			values.title = ""
			values.body = ""
			plans = append(plans, importedPlan{source: slide.Index, spec: slide, values: values})
		case "closing":
			values := base
			values.title = ""
			values.body = ""
			if closing != nil {
				values.title = closing.title
				values.kicker = closing.kicker
				values.body = strings.Join(closing.bullets, "\n")
			}
			plans = append(plans, importedPlan{source: slide.Index, spec: slide, values: values})
		case "section", "content":
			if bodyEmitted {
				continue
			}
			bodyEmitted = true
			if len(contents) > 0 {
				secIdx := 0
				contentIdx := 0
				for _, item := range flow {
					switch item.kind {
					case "section":
						if len(sectionSpecs) == 0 {
							continue
						}
						secIdx++
						spec := sectionSpecs[(secIdx-1)%len(sectionSpecs)]
						values := base
						values.title = item.page.title
						values.kicker = item.page.kicker
						values.sectionTitle = item.page.title
						values.sectionIndex = fmt.Sprintf("%02d", secIdx)
						values.body = ""
						plans = append(plans, importedPlan{source: spec.Index, spec: spec, values: values})
					case "content":
						if len(contentSpecs) == 0 {
							continue
						}
						spec := pickContentSlot(contentSpecs, item.page, contentIdx)
						contentIdx++
						values := base
						values.title = item.page.title
						values.kicker = item.page.kicker
						values.body = strings.Join(item.page.bullets, "\n")
						values.page = item.page
						plans = append(plans, importedPlan{source: spec.Index, spec: spec, values: values})
					}
				}
				continue
			}
			for i, section := range sections {
				if len(sectionSpecs) > 0 {
					spec := sectionSpecs[i%len(sectionSpecs)]
					values := base
					values.title = section.title
					values.kicker = section.kicker
					values.sectionTitle = section.title
					values.sectionIndex = fmt.Sprintf("%02d", i+1)
					values.body = ""
					plans = append(plans, importedPlan{source: spec.Index, spec: spec, values: values})
				}
				if len(contentSpecs) > 0 {
					spec := contentSpecs[i%len(contentSpecs)]
					values := base
					values.title = section.title
					values.kicker = ""
					values.body = section.title
					plans = append(plans, importedPlan{source: spec.Index, spec: spec, values: values})
				}
			}
		}
	}
	return plans
}

func pickContentSlot(specs []ImportedSlideSlot, page outlinePage, ordinal int) ImportedSlideSlot {
	if len(specs) == 1 {
		return specs[0]
	}
	bestScore := -1
	var tied []ImportedSlideSlot
	for _, spec := range specs {
		score := contentSlotMatchScore(spec, page)
		if score > bestScore {
			bestScore = score
			tied = append(tied[:0], spec)
		} else if score == bestScore {
			tied = append(tied, spec)
		}
	}
	if ordinal < 0 {
		ordinal = 0
	}
	if len(tied) > 0 {
		return tied[ordinal%len(tied)]
	}
	return specs[ordinal%len(specs)]
}

func contentSlotMatchScore(spec ImportedSlideSlot, page outlinePage) int {
	var fillTables, fillCharts, fillPics int
	for _, t := range spec.Tables {
		if t.Fill {
			fillTables++
		}
	}
	for _, c := range spec.Charts {
		if c.Fill {
			fillCharts++
		}
	}
	for _, p := range spec.Pictures {
		if p.Fill {
			fillPics++
		}
	}
	var hasTitle, hasBody bool
	for _, t := range spec.Texts {
		if !t.Fill {
			continue
		}
		if t.Slot == "title" || strings.Contains(t.Template, "{title}") {
			hasTitle = true
		}
		if t.Slot == "body" || strings.Contains(t.Template, "{body}") {
			hasBody = true
		}
	}
	score := 0
	if len(page.tables) > 0 && fillTables > 0 {
		score += 4
	}
	if len(page.charts) > 0 && fillCharts > 0 {
		score += 4
	}
	if len(page.images) > 0 && fillPics > 0 {
		score += 4
	}
	if len(page.tables)+len(page.charts)+len(page.images) == 0 && fillTables+fillCharts+fillPics == 0 {
		score += 2
	}
	if strings.TrimSpace(page.title) != "" && hasTitle {
		score += 2
	}
	if len(page.bullets) > 0 && hasBody {
		score++
	}
	return score
}

type outlinePage struct {
	title, kicker string
	bullets       []string
	images        []OutlineImage
	charts        []OutlineChart
	tables        []OutlineTable
}

type outlineFlowItem struct {
	kind string // "section" or "content"
	page outlinePage
}

func isRedundantCoverSlide(spec OutlineSlide, outline Outline) bool {
	layout := strings.ToLower(strings.TrimSpace(spec.Layout))
	if layout == "cover" {
		return true
	}
	if layout != "" && layout != "auto" {
		return false
	}
	if len(spec.Charts) > 0 || len(spec.Tables) > 0 || len(spec.Images) > 0 {
		return false
	}
	deckTitle := strings.TrimSpace(outline.Title)
	slideTitle := strings.TrimSpace(spec.Title)
	if deckTitle == "" || !strings.EqualFold(deckTitle, slideTitle) {
		return false
	}
	bullets := nonemptyBullets(spec.Bullets)
	if len(bullets) == 0 {
		return true
	}
	if len(bullets) == 1 {
		sub := strings.TrimSpace(outline.Subtitle)
		if sub == "" || strings.EqualFold(sub, strings.TrimSpace(bullets[0])) {
			return true
		}
	}
	return false
}

func classifyOutline(outline Outline, hasCover bool) (agenda []string, flow []outlineFlowItem, sections, contents []outlinePage, closing *outlinePage, fallbackSubtitle string) {
	for i, spec := range outline.Slides {
		if i == 0 && hasCover && isRedundantCoverSlide(spec, outline) {
			if bullets := nonemptyBullets(spec.Bullets); len(bullets) == 1 {
				fallbackSubtitle = strings.TrimSpace(bullets[0])
			}
			continue
		}
		page := outlinePage{
			title:   strings.TrimSpace(spec.Title),
			kicker:  strings.TrimSpace(spec.Kicker),
			bullets: nonemptyBullets(spec.Bullets),
			images:  append([]OutlineImage(nil), spec.Images...),
			charts:  append([]OutlineChart(nil), spec.Charts...),
			tables:  append([]OutlineTable(nil), spec.Tables...),
		}
		switch effectiveLayout(spec) {
		case "section":
			sections = append(sections, page)
			flow = append(flow, outlineFlowItem{kind: "section", page: page})
		case "closing":
			if closing == nil {
				cp := page
				closing = &cp
			}
		case "agenda":
			if len(agenda) == 0 {
				agenda = append([]string(nil), page.bullets...)
			}
		default:
			contents = append(contents, page)
			flow = append(flow, outlineFlowItem{kind: "content", page: page})
		}
	}
	return agenda, flow, sections, contents, closing, fallbackSubtitle
}

func fillSlideXML(raw []byte, spec ImportedSlideSlot, values fillValues) ([]byte, error) {
	return fillSlideXMLWithBg(raw, spec, values, false)
}

func fillSlideXMLWithBg(raw []byte, spec ImportedSlideSlot, values fillValues, inheritedDarkBg bool) ([]byte, error) {
	root, err := documentElement(raw)
	if err != nil {
		return nil, importErr("open", "这份 PPT 打不开（可能已加密或已损坏）")
	}
	slideTone := slideBackgroundTone(root)
	darkBg := slideTone == bgToneDark || (slideTone == bgToneUnknown && inheritedDarkBg)
	return fillSlideXMLParsed(raw, root, spec, values, darkBg)
}


func fillSlideXMLParsed(raw []byte, root *xElem, spec ImportedSlideSlot, values fillValues, darkBg bool) ([]byte, error) {
	shapes := textShapes(root)
	bodySlots := 0
	seenBody := make(map[[2]int]bool, len(spec.Texts))
	for _, slot := range spec.Texts {
		if plainBodyFill(slot) {
			key := [2]int{slot.Shape, slot.Paragraph}
			if !seenBody[key] {
				seenBody[key] = true
				bodySlots++
			}
		}
	}
	var edits []xmlEdit
	toc := 0
	bodyIndex := 0
	filledParas := make(map[[2]int]bool, len(spec.Texts))
	for _, slot := range spec.Texts {
		if !slot.Fill {
			continue
		}
		key := [2]int{slot.Shape, slot.Paragraph}
		if filledParas[key] {
			continue
		}
		if slot.Shape < 0 || slot.Shape >= len(shapes) {
			return nil, importErr("slots", "这份 PPT 的版式没能标成可填的模板")
		}
		paras := shapeParagraphs(shapes[slot.Shape])
		if slot.Paragraph < 0 || slot.Paragraph >= len(paras) {
			return nil, importErr("slots", "这份 PPT 的版式没能标成可填的模板")
		}
		para := paras[slot.Paragraph]
		nodes := para.findAll("t")
		if len(nodes) == 0 {
			return nil, importErr("slots", "这份 PPT 的版式没能标成可填的模板")
		}
		var text string
		if bodySlots > 1 && plainBodyFill(slot) {
			text = withListMarker(paragraphText(para), distributedBody(bodyLines(values.body), bodyIndex, bodySlots))
			bodyIndex++
		} else {
			text = slotReplacement(slot, values, &toc)
		}
		filledParas[key] = true
		primaryIdx := primaryTextNodeIndex(nodes)
		if darkBg && strings.TrimSpace(text) != "" && !shapeHasLightFill(shapes[slot.Shape]) {
			if colorEdit, ok := ensureDarkBgRunContrastEdit(raw, para, nodes[primaryIdx]); ok {
				edits = append(edits, colorEdit)
			}
		}
		edits = append(edits, textNodeEdit(raw, nodes[primaryIdx], text))
		for idx, extra := range nodes {
			if idx == primaryIdx {
				continue
			}
			edits = append(edits, textNodeEdit(raw, extra, ""))
		}
	}
	// Render-time cleanup for unfilled placeholder prompts: keeps shapes
	// fillable during import while stripping leftover template instructions.
	for sIdx, sp := range shapes {
		for pIdx, para := range shapeParagraphs(sp) {
			if filledParas[[2]int{sIdx, pIdx}] {
				continue
			}
			if !isUnfilledPlaceholderPrompt(paragraphText(para)) {
				continue
			}
			for _, node := range para.findAll("t") {
				edits = append(edits, textNodeEdit(raw, node, ""))
			}
		}
	}
	return applyXMLEdits(raw, edits), nil
}

// primaryTextNodeIndex picks the longest non-whitespace text node in a
// paragraph so multi-run headings keep the styled run's <a:rPr> instead of
// inheriting an unstyled leading whitespace run.
func primaryTextNodeIndex(nodes []*xElem) int {
	bestIdx := 0
	bestLen := -1
	for i, n := range nodes {
		l := len(strings.TrimSpace(n.text))
		if l > bestLen {
			bestLen = l
			bestIdx = i
		}
	}
	return bestIdx
}

func isUnfilledPlaceholderPrompt(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, marker := range []string{
		"请在这里输入", "子目录在这里输入", "在此输入",
		"请输入标题", "请输入副标题", "请输入正文", "请输入内容",
		"单击此处", "点击此处", "点击添加", "单击添加", "双击此处",
		"click to add", "click to edit", "enter title", "enter subtitle",
		"add title", "add subtitle", "add text",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

type bgTone int

const (
	bgToneUnknown bgTone = iota
	bgToneLight
	bgToneDark
)

func slideHasDarkBackground(root *xElem) bool {
	return slideBackgroundTone(root) == bgToneDark
}

// slideBackgroundTone inspects explicit <p:bg> fills so a light content slide
// overriding a dark slideMaster is recognized as light rather than dark.
func slideBackgroundTone(root *xElem) bgTone {
	if root == nil {
		return bgToneUnknown
	}
	for _, bg := range root.findAll("bg") {
		if tone := elementFillTone(bg); tone != bgToneUnknown {
			return tone
		}
	}
	return bgToneUnknown
}

func shapeHasLightFill(sp *xElem) bool {
	if sp == nil {
		return false
	}
	spPr := childByLocal(sp, "spPr")
	if spPr == nil {
		return false
	}
	return directFillTone(spPr) == bgToneLight
}

// directFillTone checks only direct fill children (solidFill/gradFill) of an
// element such as spPr or tcPr, never recursing into border (<a:ln*>) colors.
func directFillTone(container *xElem) bgTone {
	if container == nil {
		return bgToneUnknown
	}
	if sf := childByLocal(container, "solidFill"); sf != nil {
		return elementFillTone(sf)
	}
	if gf := childByLocal(container, "gradFill"); gf != nil {
		return elementFillTone(gf)
	}
	return bgToneUnknown
}

func colorIsTranslucent(clr *xElem) bool {
	if clr == nil {
		return false
	}
	alpha := childByLocal(clr, "alpha")
	if alpha == nil {
		return false
	}
	raw := strings.TrimSpace(alpha.attr("val"))
	if strings.HasSuffix(raw, "%") {
		pct, err := strconv.ParseFloat(strings.TrimSuffix(raw, "%"), 64)
		return err == nil && pct < 50.0
	}
	val, err := strconv.Atoi(raw)
	return err == nil && val < 50000
}

func elementFillTone(el *xElem) bgTone {
	if el == nil {
		return bgToneUnknown
	}
	for _, clr := range el.findAll("srgbClr") {
		if colorIsTranslucent(clr) {
			continue
		}
		if isDarkHexColor(clr.attr("val")) {
			return bgToneDark
		}
		if len(strings.TrimPrefix(strings.TrimSpace(clr.attr("val")), "#")) == 6 {
			return bgToneLight
		}
	}
	for _, clr := range el.findAll("schemeClr") {
		if colorIsTranslucent(clr) {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(clr.attr("val"))) {
		case "dk1", "dk2":
			return bgToneDark
		case "lt1", "lt2":
			return bgToneLight
		}
	}
	return bgToneUnknown
}

// layoutOrMasterHasDarkBackground resolves the slide's slideLayout and
// slideMaster XML parts to detect dark backgrounds defined on the master/layout.
func layoutOrMasterHasDarkBackground(slideRels []byte, pkgFiles map[string][]byte) bool {
	return layoutOrMasterBackgroundTone(slideRels, pkgFiles) == bgToneDark
}

func layoutOrMasterBackgroundTone(slideRels []byte, pkgFiles map[string][]byte) bgTone {
	return layoutOrMasterBackgroundToneWithMedia(slideRels, pkgFiles, 0, 0, nil)
}

func resolveSlideDarkBackgroundParsed(slideRoot *xElem, slideRels []byte, pkgFiles map[string][]byte, slideW, slideH int64, cache map[string]bgTone) bool {
	if slideRoot != nil {
		if tone := xmlBackgroundTone(slideRoot, "ppt/slides", slideRels, pkgFiles, slideW, slideH, cache); tone != bgToneUnknown {
			return tone == bgToneDark
		}
	}
	return layoutOrMasterBackgroundToneWithMedia(slideRels, pkgFiles, slideW, slideH, cache) == bgToneDark
}

// DetectImportedCoverDark reports whether an imported template's cover slide
// (or first slide when no cover role is mapped) has a dark color or image background.
func DetectImportedCoverDark(masterPath string, slots ImportedSlotMap) bool {
	pkg, err := readImportPackage(masterPath)
	if err != nil || len(pkg.slides) == 0 {
		return false
	}
	coverIdx := 0
	for _, s := range slots.Slides {
		if s.Role == "cover" && s.Index >= 0 && s.Index < len(pkg.slides) {
			coverIdx = s.Index
			break
		}
	}
	sl := pkg.slides[coverIdx]
	root, _ := documentElement(pkg.files[sl.part])
	return resolveSlideDarkBackgroundParsed(root, pkg.files[sl.rels], pkg.files, pkg.width, pkg.height, map[string]bgTone{})
}

func layoutOrMasterBackgroundToneWithMedia(slideRels []byte, pkgFiles map[string][]byte, slideW, slideH int64, cache map[string]bgTone) bgTone {
	if len(slideRels) == 0 || len(pkgFiles) == 0 {
		return bgToneUnknown
	}
	layoutPart := resolveRelTargetPart(slideRels, "ppt/slides", "slidelayout")
	if layoutPart == "" {
		return bgToneUnknown
	}
	layoutRels := pkgFiles[slideRelsName(layoutPart)]
	if raw := pkgFiles[layoutPart]; len(raw) > 0 {
		if root, err := documentElement(raw); err == nil {
			if tone := xmlBackgroundTone(root, path.Dir(layoutPart), layoutRels, pkgFiles, slideW, slideH, cache); tone != bgToneUnknown {
				return tone
			}
		}
	}
	masterPart := resolveRelTargetPart(layoutRels, path.Dir(layoutPart), "slidemaster")
	if masterPart == "" {
		return bgToneUnknown
	}
	masterRels := pkgFiles[slideRelsName(masterPart)]
	if raw := pkgFiles[masterPart]; len(raw) > 0 {
		if root, err := documentElement(raw); err == nil {
			return xmlBackgroundTone(root, path.Dir(masterPart), masterRels, pkgFiles, slideW, slideH, cache)
		}
	}
	return bgToneUnknown
}

// xmlBackgroundTone checks visual background layers from front to back:
// 1) full-bleed <p:pic> or filled <p:sp> (>=70% slide area, drawn over <p:bg>),
// 2) <p:bg> picture fill (<a:blipFill>), and
// 3) explicit <p:bg> solid/gradient color.
func xmlBackgroundTone(root *xElem, partDir string, relsBytes []byte, pkgFiles map[string][]byte, slideW, slideH int64, cache map[string]bgTone) bgTone {
	if root == nil {
		return bgToneUnknown
	}
	var rels map[string]string
	if len(relsBytes) > 0 && len(pkgFiles) > 0 {
		rels = relationshipTargets(relsBytes)
	}
	if slideW > 0 && slideH > 0 {
		slideArea := float64(slideW) * float64(slideH)
		for _, spTree := range root.findAll("spTree") {
			for i := len(spTree.children) - 1; i >= 0; i-- {
				ch := spTree.children[i]
				switch ch.local {
				case "pic":
					if len(rels) == 0 {
						continue
					}
					cx, cy := pictureExtent(ch)
					if cx <= 0 || cy <= 0 || float64(cx)*float64(cy) < slideArea*0.70 {
						continue
					}
					if rid := pictureMediaEmbed(ch, rels); rid != "" {
						if tone := mediaPartTone(resolvePart(partDir, rels[rid]), pkgFiles, cache); tone != bgToneUnknown {
							return tone
						}
					}
				case "sp":
					spPr := childByLocal(ch, "spPr")
					if spPr == nil {
						continue
					}
					cx, cy := pictureExtent(spPr)
					if cx <= 0 || cy <= 0 || float64(cx)*float64(cy) < slideArea*0.70 {
						continue
					}
					if len(rels) > 0 {
						if bf := childByLocal(spPr, "blipFill"); bf != nil {
							if rid := pictureMediaEmbed(bf, rels); rid != "" {
								if tone := mediaPartTone(resolvePart(partDir, rels[rid]), pkgFiles, cache); tone != bgToneUnknown {
									return tone
								}
							}
						}
					}
					if tone := directFillTone(spPr); tone != bgToneUnknown {
						return tone
					}
				}
			}
		}
	}
	if len(rels) > 0 {
		if rid := slideBackgroundEmbed(root, rels); rid != "" {
			if tone := mediaPartTone(resolvePart(partDir, rels[rid]), pkgFiles, cache); tone != bgToneUnknown {
				return tone
			}
		}
	}
	return slideBackgroundTone(root)
}

func mediaPartTone(mediaPart string, pkgFiles map[string][]byte, cache map[string]bgTone) bgTone {
	if mediaPart == "" {
		return bgToneUnknown
	}
	if cache != nil {
		if tone, ok := cache[mediaPart]; ok {
			return tone
		}
	}
	tone := imageDataTone(pkgFiles[mediaPart])
	if cache != nil {
		cache[mediaPart] = tone
	}
	return tone
}

func imageDataTone(raw []byte) bgTone {
	if len(raw) == 0 {
		return bgToneUnknown
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil || img == nil {
		return bgToneUnknown
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return bgToneUnknown
	}
	const samples = 16
	stepX := w / samples
	if stepX < 1 {
		stepX = 1
	}
	stepY := h / samples
	if stepY < 1 {
		stepY = 1
	}
	var sumLum float64
	var totalSamples, opaqueSamples int
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			totalSamples++
			r, g, bl, a := img.At(x, y).RGBA()
			// Ignore transparent or translucent overlays (<50% alpha).
			if a < 0x8000 {
				continue
			}
			// Convert 16-bit premultiplied RGBA to 8-bit RGB.
			rf := float64(r) * 255.0 / float64(a)
			gf := float64(g) * 255.0 / float64(a)
			bf := float64(bl) * 255.0 / float64(a)
			sumLum += 0.2126*rf + 0.7152*gf + 0.0722*bf
			opaqueSamples++
		}
	}
	if totalSamples == 0 || opaqueSamples*2 < totalSamples {
		return bgToneUnknown
	}
	if sumLum/float64(opaqueSamples) < 90.0 {
		return bgToneDark
	}
	return bgToneLight
}

func resolveRelTargetPart(relsBytes []byte, baseDir, typeToken string) string {
	if len(relsBytes) == 0 {
		return ""
	}
	root, err := documentElement(relsBytes)
	if err != nil || root == nil {
		return ""
	}
	for _, rel := range root.findAll("Relationship") {
		if !strings.Contains(strings.ToLower(rel.attr("Type")), typeToken) {
			continue
		}
		target := strings.TrimSpace(rel.attr("Target"))
		if target == "" {
			continue
		}
		if strings.HasPrefix(target, "/") {
			return strings.TrimPrefix(path.Clean(target), "/")
		}
		return path.Clean(path.Join(baseDir, target))
	}
	return ""
}

func isDarkHexColor(hex string) bool {
	hex = strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(hex) != 6 {
		return false
	}
	var r, g, b int
	if _, err := fmt.Sscanf(hex, "%02x%02x%02x", &r, &g, &b); err != nil {
		return false
	}
	// Perceived luminance (Rec. 709).
	lum := 0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)
	return lum < 90.0
}

// ensureDarkBgRunContrastEdit adds an explicit white solidFill to a run on a
// dark-background slide when the run lacks an explicit fill, preventing dark
// fallback text in preview renderers that do not resolve inherited theme colors.
func ensureDarkBgRunContrastEdit(raw []byte, para *xElem, targetText *xElem) (xmlEdit, bool) {
	var targetRun *xElem
	for _, child := range para.children {
		if child.local != "r" {
			continue
		}
		for _, t := range child.findAll("t") {
			if t == targetText {
				targetRun = child
				break
			}
		}
		if targetRun != nil {
			break
		}
	}
	if targetRun == nil {
		return xmlEdit{}, false
	}
	ap := "a:"
	if targetRun.prefix != "" {
		ap = targetRun.prefix + ":"
	}
	whiteFill := "<" + ap + `solidFill><` + ap + `srgbClr val="FFFFFF"/></` + ap + "solidFill>"
	rPr := childByLocal(targetRun, "rPr")
	if rPr == nil {
		repl := []byte("<" + ap + `rPr lang="zh-CN" dirty="0">` + whiteFill + "</" + ap + "rPr>")
		return xmlEdit{start: targetRun.innerStart, end: targetRun.innerStart, repl: repl}, true
	}
	if childByLocal(rPr, "solidFill") != nil || childByLocal(rPr, "gradFill") != nil || childByLocal(rPr, "noFill") != nil {
		return xmlEdit{}, false
	}
	if rPr.selfClose {
		body := bytesTrimEmptyTag(raw[rPr.start:rPr.end])
		closeName := rPr.local
		if rPr.prefix != "" {
			closeName = rPr.prefix + ":" + rPr.local
		}
		repl := append(append(body, '>'), []byte(whiteFill+"</"+closeName+">")...)
		return xmlEdit{start: rPr.start, end: rPr.end, repl: repl}, true
	}
	insertAt := rPr.innerStart
	// OOXML CT_TextCharacterProperties requires <a:ln> before <a:solidFill>.
	if ln := childByLocal(rPr, "ln"); ln != nil {
		insertAt = ln.end
	}
	return xmlEdit{start: insertAt, end: insertAt, repl: []byte(whiteFill)}, true
}

func bodyLines(body string) []string {
	if body == "" {
		return nil
	}
	return strings.Split(body, "\n")
}

func plainBodyFill(slot ImportedTextSlot) bool {
	return slot.Fill && slot.Slot == "body" && strings.TrimSpace(slot.Template) == ""
}

func distributedBody(bullets []string, index, total int) string {
	if index >= len(bullets) {
		return ""
	}
	if index == total-1 {
		return strings.Join(bullets[index:], "\n")
	}
	return bullets[index]
}

func withListMarker(original, text string) string {
	if text == "" {
		return ""
	}
	marker := ""
	for _, m := range []string{"- ", "• ", "· "} {
		if strings.HasPrefix(original, m) {
			marker = m
			break
		}
	}
	if marker == "" {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if line == "" || strings.HasPrefix(line, marker) {
			continue
		}
		lines[i] = marker + line
	}
	return strings.Join(lines, "\n")
}

func slotReplacement(slot ImportedTextSlot, values fillValues, toc *int) string {
	if strings.TrimSpace(slot.Template) != "" {
		return applySlotTemplate(slot.Template, values, toc)
	}
	return slotPlainValue(slot.Slot, values, toc)
}

func applySlotTemplate(tmpl string, values fillValues, toc *int) string {
	tokens := []string{"section_title", "section_index", "subtitle", "toc_item", "speaker", "kicker", "title", "body", "date", "dept"}
	out := tmpl
	for _, token := range tokens {
		needle := "{" + token + "}"
		for strings.Contains(out, needle) {
			out = strings.Replace(out, needle, slotPlainValue(token, values, toc), 1)
		}
	}
	return out
}

func slotPlainValue(slot string, values fillValues, toc *int) string {
	switch slot {
	case "title":
		return values.title
	case "subtitle":
		return values.subtitle
	case "date":
		return values.date
	case "kicker":
		return values.kicker
	case "body":
		return values.body
	case "section_title":
		return values.sectionTitle
	case "section_index":
		return values.sectionIndex
	case "speaker":
		return values.speaker
	case "dept":
		return values.dept
	case "toc_item":
		if toc != nil && *toc < len(values.toc) {
			v := values.toc[*toc]
			*toc++
			return v
		}
		return ""
	default:
		return ""
	}
}

func textNodeEdit(raw []byte, el *xElem, text string) xmlEdit {
	esc := []byte(escapeXMLText(text))
	if el.selfClose {
		body := bytesTrimEmptyTag(raw[el.start:el.end])
		closeName := el.local
		if el.prefix != "" {
			closeName = el.prefix + ":" + el.local
		}
		repl := append(append(body, '>'), esc...)
		repl = append(repl, []byte("</"+closeName+">")...)
		return xmlEdit{start: el.start, end: el.end, repl: repl}
	}
	return xmlEdit{start: el.innerStart, end: el.innerEnd, repl: esc}
}

func bytesTrimEmptyTag(tag []byte) []byte {
	tag = append([]byte(nil), tag...)
	tag = []byte(strings.TrimSpace(string(tag)))
	tag = []byte(strings.TrimSuffix(string(tag), "/>"))
	return tag
}

func relationshipPrefix(root *xElem) string {
	for key, val := range root.attrs {
		if !strings.Contains(val, "officeDocument/2006/relationships") {
			continue
		}
		if strings.HasPrefix(key, "xmlns:") {
			return strings.TrimPrefix(key, "xmlns:")
		}
	}
	return "r"
}

func rewriteSlideList(original []byte, list *xElem, sldPrefix, relPrefix string, relIDs []string) []byte {
	var extra strings.Builder
	sld := sldPrefix
	if sld != "" {
		sld += ":"
	}
	for i, id := range relIDs {
		fmt.Fprintf(&extra, `<%ssldId id="%d" %s:id="%s"/>`, sld, 256+i, relPrefix, id)
	}
	return rewriteElementInner(original, list, func(*xElem) bool { return false }, extra.String())
}

func rewriteRelationships(original []byte, relIDs []string) []byte {
	root, err := documentElement(original)
	if err != nil || root.local != "Relationships" {
		return original
	}
	var extra strings.Builder
	for i, id := range relIDs {
		fmt.Fprintf(&extra, `<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide%d.xml"/>`, id, i+1)
	}
	return rewriteElementInner(original, root, func(child *xElem) bool {
		return !(child.local == "Relationship" && isSlidePartName(resolvePart("ppt", child.attr("Target"))))
	}, extra.String())
}

func rewriteContentTypes(original []byte, slides int) []byte {
	root, err := documentElement(original)
	if err != nil {
		return original
	}
	var extra strings.Builder
	for i := 1; i <= slides; i++ {
		fmt.Fprintf(&extra, `<Override PartName="/ppt/slides/slide%d.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`, i)
	}
	return rewriteElementInner(original, root, func(child *xElem) bool {
		if child.local != "Override" {
			return true
		}
		part := strings.TrimPrefix(child.attr("PartName"), "/")
		return !isSlidePartName(part)
	}, extra.String())
}

func rewriteElementInner(original []byte, el *xElem, keep func(*xElem) bool, extra string) []byte {
	if el.selfClose {
		var b strings.Builder
		b.Write(original[:el.start])
		b.Write(bytesTrimEmptyTag(original[el.start:el.end]))
		b.WriteByte('>')
		b.WriteString(extra)
		closeName := el.local
		if el.prefix != "" {
			closeName = el.prefix + ":" + el.local
		}
		b.WriteString("</" + closeName + ">")
		b.Write(original[el.end:])
		return []byte(b.String())
	}
	var b strings.Builder
	b.Write(original[:el.innerStart])
	for _, child := range el.children {
		if keep(child) {
			b.Write(original[child.start:child.end])
		}
	}
	b.WriteString(extra)
	b.Write(original[el.innerEnd:])
	return []byte(b.String())
}

func nextRelationshipID(rels []byte) int {
	maxID := 1
	root, err := parseXMLTree(rels)
	if err != nil {
		return maxID
	}
	for _, rel := range root.findAll("Relationship") {
		id := rel.attr("Id")
		if !strings.HasPrefix(id, "rId") {
			continue
		}
		n := 0
		for _, c := range id[len("rId"):] {
			if c < '0' || c > '9' {
				n = 0
				break
			}
			n = n*10 + int(c-'0')
		}
		if n >= maxID {
			maxID = n + 1
		}
	}
	return maxID
}

func isGeneratedSlidePart(name string) bool {
	name = filepath.ToSlash(name)
	if strings.HasPrefix(name, "ppt/slides/_rels/") {
		base := filepath.Base(name)
		if strings.HasPrefix(base, "slide") && strings.HasSuffix(base, ".xml.rels") {
			return isSlidePartName("ppt/slides/" + strings.TrimSuffix(base, ".rels"))
		}
		return false
	}
	if strings.Count(name, "/") == 2 && strings.HasPrefix(name, "ppt/slides/") {
		return isSlidePartName(name)
	}
	return false
}

// duplicateSharedSlideParts ensures single-owner slide relationship parts
// (charts, tags, comments, notesSlides) are never shared by two output slides.
// PowerPoint refuses to open a deck where two slides reference the same tags,
// chart, comment, or notesSlide part. The first output slide that references a
// part keeps the original part and relationship bytes; each later cloned slide
// gets a deep copy (for charts, tags, comments) or drops the stale notesSlide
// relationship (since notesSlides carry a 1:1 back-link to one slide).
func duplicateSharedSlideParts(files map[string][]byte, rels []byte, slidePart string, claimed map[string]bool) ([]byte, []string) {
	if len(rels) == 0 {
		return rels, nil
	}
	root, err := documentElement(rels)
	if err != nil || root.local != "Relationships" {
		return rels, nil
	}
	var dupParts []string
	dupTargets := map[string][]string{}
	var dropRelIDs []string
	var droppedParts []string
	for _, rel := range root.findAll("Relationship") {
		if strings.EqualFold(rel.attr("TargetMode"), "External") {
			continue
		}
		typ := strings.TrimSpace(rel.attr("Type"))
		raw := rel.attr("Target")
		part := resolvePart("ppt/slides", raw)
		if part == "" {
			continue
		}
		if _, exists := files[part]; !exists {
			continue
		}
		if isNotesSlideRelType(typ) {
			if claimed[part] {
				if id := rel.attr("Id"); id != "" {
					dropRelIDs = append(dropRelIDs, id)
					droppedParts = append(droppedParts, part)
				}
				continue
			}
			claimed[part] = true
			retargetNotesSlideBackLink(files, part, slidePart)
			continue
		}
		if !isSingleOwnerSlideRelType(typ, part) {
			continue
		}
		if _, seen := dupTargets[part]; !seen {
			dupParts = append(dupParts, part)
		}
		dupTargets[part] = appendUnique(dupTargets[part], raw)
	}
	out := rels
	changed := false
	for _, id := range dropRelIDs {
		next := removeRelationship(out, id)
		if !bytes.Equal(next, out) {
			out = next
			changed = true
		}
	}
	for _, part := range dupParts {
		if !claimed[part] {
			claimed[part] = true
			continue
		}
		dest, ok := copyPackagePart(files, part, 0, map[string]string{})
		if !ok {
			continue
		}
		newTarget := relativeZipTarget("ppt/slides", dest)
		for _, raw := range dupTargets[part] {
			next := replaceExactTarget(out, raw, newTarget)
			if !bytes.Equal(next, out) {
				out = next
				changed = true
			}
		}
	}
	if !changed {
		return rels, droppedParts
	}
	return out, droppedParts
}

func isNotesSlideRelType(typ string) bool {
	return strings.HasSuffix(typ, "/notesSlide")
}

func isSingleOwnerSlideRelType(typ, part string) bool {
	switch {
	case isChartRelType(typ):
		return isChartPackagePart(part)
	case strings.HasSuffix(typ, "/tags"):
		return strings.HasPrefix(filepath.ToSlash(part), "ppt/tags/")
	case strings.HasSuffix(typ, "/comments"):
		return strings.HasPrefix(filepath.ToSlash(part), "ppt/comments/")
	default:
		return false
	}
}

// retargetNotesSlideBackLink keeps a notesSlide's reverse relationship pointed
// at the output slidePart when the slide's number changed during fill.
func retargetNotesSlideBackLink(files map[string][]byte, notesPart, slidePart string) {
	relName := slideRelsName(notesPart)
	raw := files[relName]
	if len(raw) == 0 {
		return
	}
	root, err := documentElement(raw)
	if err != nil || root.local != "Relationships" {
		return
	}
	notesDir := path.Dir(filepath.ToSlash(notesPart))
	want := relativeZipTarget(notesDir, slidePart)
	out := raw
	for _, rel := range root.findAll("Relationship") {
		if strings.EqualFold(rel.attr("TargetMode"), "External") {
			continue
		}
		if !strings.HasSuffix(strings.TrimSpace(rel.attr("Type")), "/slide") {
			continue
		}
		oldTarget := rel.attr("Target")
		if oldTarget != "" && oldTarget != want {
			out = replaceExactTarget(out, oldTarget, want)
		}
	}
	if !bytes.Equal(out, raw) {
		files[relName] = out
	}
}

func isChartRelType(typ string) bool {
	typ = strings.TrimSpace(typ)
	return strings.HasSuffix(typ, "/chart") || strings.HasSuffix(typ, "/chartEx")
}

func isChartPackagePart(name string) bool {
	name = filepath.ToSlash(name)
	if path.Dir(name) != "ppt/charts" {
		return false
	}
	_, _, ok := splitChartBase(path.Base(name))
	return ok
}

func splitChartBase(base string) (prefix string, n int, ok bool) {
	if !strings.HasSuffix(base, ".xml") {
		return "", 0, false
	}
	stem := strings.TrimSuffix(base, ".xml")
	switch {
	case strings.HasPrefix(stem, "chartEx"):
		prefix = "chartEx"
	case strings.HasPrefix(stem, "chart"):
		prefix = "chart"
	default:
		return "", 0, false
	}
	digits := stem[len(prefix):]
	if digits == "" || !allDigits(digits) {
		return "", 0, false
	}
	n, err := strconv.Atoi(digits)
	if err != nil {
		return "", 0, false
	}
	return prefix, n, true
}

func allDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// copyPackagePart copies src to a new package name. depth caps how far a
// chart's own relationships (embedding, style, colors) are followed.
func copyPackagePart(files map[string][]byte, src string, depth int, visited map[string]string) (string, bool) {
	if dest, ok := visited[src]; ok {
		return dest, true
	}
	body, ok := files[src]
	if !ok {
		return "", false
	}
	dest := ""
	if isChartPackagePart(src) {
		dest = nextChartPart(files, src)
	} else {
		dest = nextLoosePart(files, src)
	}
	if dest == "" || dest == src {
		return "", false
	}
	if _, exists := files[dest]; exists {
		return "", false
	}
	files[dest] = append([]byte(nil), body...)
	cloneContentTypeOverride(files, src, dest)
	visited[src] = dest
	if depth >= 4 {
		return dest, true
	}
	raw := files[slideRelsName(src)]
	if len(raw) == 0 {
		return dest, true
	}
	dir := path.Dir(filepath.ToSlash(src))
	files[slideRelsName(dest)] = rewriteCopiedRels(files, raw, dir, depth+1, visited)
	return dest, true
}

func rewriteCopiedRels(files map[string][]byte, rels []byte, dir string, depth int, visited map[string]string) []byte {
	root, err := documentElement(rels)
	if err != nil {
		return append([]byte(nil), rels...)
	}
	out := append([]byte(nil), rels...)
	for _, rel := range root.findAll("Relationship") {
		if strings.EqualFold(rel.attr("TargetMode"), "External") {
			continue
		}
		if strings.HasSuffix(strings.TrimSpace(rel.attr("Type")), "/image") {
			continue
		}
		raw := rel.attr("Target")
		part := resolvePart(dir, raw)
		if part == "" || strings.HasPrefix(part, "ppt/media/") {
			continue
		}
		if _, ok := files[part]; !ok {
			continue
		}
		dest, ok := visited[part]
		if !ok {
			dest, ok = copyPackagePart(files, part, depth, visited)
			if !ok {
				continue
			}
		}
		out = replaceExactTarget(out, raw, relativeZipTarget(dir, dest))
	}
	return out
}

func nextChartPart(files map[string][]byte, src string) string {
	prefix, _, ok := splitChartBase(path.Base(src))
	if !ok {
		return ""
	}
	maxN := 0
	for name := range files {
		base := path.Base(filepath.ToSlash(name))
		p, n, ok := splitChartBase(base)
		if !ok || p != prefix || n <= maxN {
			continue
		}
		if path.Dir(filepath.ToSlash(name)) != "ppt/charts" {
			continue
		}
		maxN = n
	}
	for n := maxN + 1; n < maxN+10000; n++ {
		name := "ppt/charts/" + prefix + strconv.Itoa(n) + ".xml"
		if _, exists := files[name]; !exists {
			return name
		}
	}
	return ""
}

func nextLoosePart(files map[string][]byte, src string) string {
	src = filepath.ToSlash(src)
	dir := path.Dir(src)
	base := path.Base(src)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	head := stem
	for len(head) > 0 && head[len(head)-1] >= '0' && head[len(head)-1] <= '9' {
		head = head[:len(head)-1]
	}
	if head == "" {
		head = stem
	}
	for n := 2; n <= 10000; n++ {
		name := dir + "/" + head + strconv.Itoa(n) + ext
		if _, exists := files[name]; !exists {
			return name
		}
	}
	for n := 2; n <= 10000; n++ {
		name := dir + "/" + stem + "-copy"
		if n > 2 {
			name += strconv.Itoa(n)
		}
		if _, exists := files[name]; !exists {
			return name
		}
	}
	return ""
}

func cloneContentTypeOverride(files map[string][]byte, src, dst string) {
	raw := files["[Content_Types].xml"]
	if len(raw) == 0 {
		return
	}
	root, err := documentElement(raw)
	if err != nil {
		return
	}
	srcName := "/" + strings.TrimPrefix(filepath.ToSlash(src), "/")
	dstName := "/" + strings.TrimPrefix(filepath.ToSlash(dst), "/")
	var sample []byte
	for _, child := range root.children {
		if child.local != "Override" {
			continue
		}
		switch child.attr("PartName") {
		case dstName:
			return
		case srcName:
			sample = raw[child.start:child.end]
		}
	}
	if len(sample) == 0 {
		return
	}
	cloned := replacePartName(sample, srcName, dstName)
	idx := bytes.LastIndex(raw, []byte("</Types>"))
	if idx < 0 {
		return
	}
	next := make([]byte, 0, len(raw)+len(cloned))
	next = append(next, raw[:idx]...)
	next = append(next, cloned...)
	next = append(next, raw[idx:]...)
	files["[Content_Types].xml"] = next
}

func replacePartName(el []byte, srcName, dstName string) []byte {
	out := bytes.Replace(el, []byte(`PartName="`+srcName+`"`), []byte(`PartName="`+dstName+`"`), 1)
	return bytes.Replace(out, []byte(`PartName='`+srcName+`'`), []byte(`PartName='`+dstName+`'`), 1)
}

func replaceExactTarget(rels []byte, oldTarget, newTarget string) []byte {
	if oldTarget == "" || oldTarget == newTarget {
		return rels
	}
	oldEsc := escapeXMLAttr(oldTarget)
	newEsc := escapeXMLAttr(newTarget)
	s := string(rels)
	s = strings.ReplaceAll(s, `Target="`+oldEsc+`"`, `Target="`+newEsc+`"`)
	s = strings.ReplaceAll(s, `Target='`+oldEsc+`'`, `Target='`+newEsc+`'`)
	if s == string(rels) {
		return rels
	}
	return []byte(s)
}

func escapeXMLAttr(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&apos;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func relativeZipTarget(fromDir, toPart string) string {
	fromDir = strings.Trim(filepath.ToSlash(fromDir), "/")
	toPart = strings.Trim(filepath.ToSlash(toPart), "/")
	var fromParts []string
	if fromDir != "" {
		fromParts = strings.Split(fromDir, "/")
	}
	toParts := strings.Split(toPart, "/")
	i := 0
	for i < len(fromParts) && i < len(toParts)-1 && fromParts[i] == toParts[i] {
		i++
	}
	var b strings.Builder
	for n := i; n < len(fromParts); n++ {
		if b.Len() > 0 {
			b.WriteByte('/')
		}
		b.WriteString("..")
	}
	for _, p := range toParts[i:] {
		if p == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('/')
		}
		b.WriteString(p)
	}
	if b.Len() == 0 {
		return path.Base(toPart)
	}
	return b.String()
}

func appendUnique(dst []string, v string) []string {
	for _, s := range dst {
		if s == v {
			return dst
		}
	}
	return append(dst, v)
}

func writeZipFile(path string, files map[string][]byte) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	zw := zip.NewWriter(f)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
		if _, err := w.Write(files[name]); err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}
