package pptx

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProbeTSCExemplarDigest(t *testing.T) {
	path := os.Getenv("MACLAW_TSC_PPTX")
	if path == "" {
		path = `F:\AI驱动的超级开发团队打造\2026 TSC ppt模版-专场名称-讲者姓名-题目.pptx`
	}
	if _, err := os.Stat(path); err != nil {
		t.Skip(err)
	}
	digest, err := BuildImportDigest(path)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(digest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "digest.json")
	if err := os.WriteFile(out, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("slides=%d size=%dx%d digest=%s", len(digest.Slides), digest.SlideWidthEMU, digest.SlideHeightEMU, out)
	// Keep a copy outside TempDir so the runner can read it after the test.
	keep := filepath.Join(os.TempDir(), "tsc-import-digest.json")
	if err := os.WriteFile(keep, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("kept=%s bytes=%d", keep, len(raw))
}

// TestFillTSCExemplarKeepsBackgrounds fills the real TSC deck with a hand-built
// slot map. The source file is never modified. The test skips when the exemplar
// is not on this machine.
func TestFillTSCExemplarKeepsBackgrounds(t *testing.T) {
	path := os.Getenv("MACLAW_TSC_PPTX")
	if path == "" {
		path = `F:\AI驱动的超级开发团队打造\2026 TSC ppt模版-专场名称-讲者姓名-题目.pptx`
	}
	if _, err := os.Stat(path); err != nil {
		t.Skip(err)
	}

	prev := importedFillNow
	importedFillNow = func() time.Time { return time.Date(2026, 12, 10, 9, 0, 0, 0, time.Local) }
	t.Cleanup(func() { importedFillNow = prev })

	digest, err := BuildImportDigest(path)
	if err != nil {
		t.Fatal(err)
	}
	slots := tscExemplarSlots()
	if err := ValidateImportedSlotMap(slots, digest); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "filled.pptx")
	outline := Outline{
		Title:    "新题目：把模板填成一场新专场",
		Subtitle: "讲者甲",
		Slides: []OutlineSlide{
			{Layout: "agenda", Bullets: []string{"认识模板", "换掉专场", "留下背景", "核对落款"}},
			{Title: "背景还在", Layout: "section"},
			{Title: "这一页只换正文", Layout: "bullets", Bullets: []string{
				"第一条新要点", "第二条新要点", "第三条新要点", "第四条新要点",
				"第五条新要点", "第六条新要点", "第七条新要点",
			}},
		},
	}
	if err := FillImportedDeck(dst, path, slots, outline); err != nil {
		t.Fatal(err)
	}

	stable := filepath.Join(`C:\Users\ma139\AppData\Local\Temp`, "tsc-filled.pptx")
	raw, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stable, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	previewDir := filepath.Join(`C:\Users\ma139\AppData\Local\Temp`, "tsc-filled-preview")
	_ = os.RemoveAll(previewDir)
	rendered, renderErr := RenderPreview(stable, PreviewOptions{
		OutputDir: previewDir,
		Width:     1280,
		MaxSlides: 5,
		Format:    "png",
		Draft:     false,
	})
	if renderErr != nil {
		t.Errorf("render: %v", renderErr)
	} else {
		for _, img := range rendered.Images {
			t.Logf("preview %s", img)
		}
	}

	src := readZip(t, path)
	got := readZip(t, stable)
	srcSlides, sw, sh, err := slideOrder(src)
	if err != nil {
		t.Fatal(err)
	}
	dstSlides, dw, dh, err := slideOrder(got)
	if err != nil {
		t.Fatal(err)
	}
	if sw != 12192000 || sh != 6858000 || dw != sw || dh != sh {
		t.Errorf("slide size src %dx%d dst %dx%d", sw, sh, dw, dh)
	}
	if len(dstSlides) != 5 || len(srcSlides) != 5 {
		t.Fatalf("pages src=%d dst=%d", len(srcSlides), len(dstSlides))
	}
	var slidesXML strings.Builder
	for i := 0; i < 5; i++ {
		srcBody := src[srcSlides[i].part]
		dstBody := got[dstSlides[i].part]
		srcBG := bgSpan(srcBody)
		dstBG := bgSpan(dstBody)
		if srcBG == "" || dstBG == "" || srcBG != dstBG {
			t.Errorf("slide %d background\nsrc %s\ndst %s", i+1, clipProbe(srcBG), clipProbe(dstBG))
		}
		if !bytes.Equal(src[srcSlides[i].rels], got[dstSlides[i].rels]) {
			t.Errorf("slide %d rels changed", i+1)
		}
		slidesXML.Write(dstBody)
	}
	for _, name := range []string{
		"ppt/media/image1.jpeg",
		"ppt/media/image2.png",
		"ppt/media/image3.jpeg",
		"ppt/media/image4.png",
		"ppt/media/image5.jpeg",
	} {
		if !bytes.Equal(src[name], got[name]) || len(src[name]) == 0 {
			t.Errorf("media %s src=%d dst=%d", name, len(src[name]), len(got[name]))
		}
	}
	xml := slidesXML.String()
	for _, keep := range []string{
		"奇安信事业部",
		"目录",
		"扫码进入",
		"专题讨论群",
		"讲者甲   奇安信事业部",
		"2026-12-10",
		"新题目：把模板填成一场新专场",
		"01.认识模板",
		"02.换掉专场",
		"03.留下背景",
		"04.核对落款",
		"背景还在",
		"这一页只换正文",
		"- 第一条新要点",
		"- 第二条新要点",
		"- 第三条新要点",
		"- 第四条新要点",
		"- 第五条新要点",
		"- 第六条新要点&#xA;- 第七条新要点",
	} {
		if strings.Count(xml, keep) < 1 {
			t.Errorf("missing %q", keep)
		}
	}
	// The source stores the closing line as two runs, "THANK " and "YOU".
	// A contiguous "THANK YOU" is not in the slide XML.
	if strings.Count(xml, "<a:t>THANK </a:t>") != 1 || strings.Count(xml, "<a:t>YOU</a:t>") != 1 {
		t.Errorf("closing THANK YOU runs changed")
	}
	if strings.Count(xml, "www.qianxin.com") != 5 {
		t.Errorf("url count = %d", strings.Count(xml, "www.qianxin.com"))
	}
	for _, once := range []string{
		"- 第一条新要点", "- 第二条新要点", "- 第三条新要点",
		"- 第四条新要点", "- 第五条新要点",
		"- 第六条新要点&#xA;- 第七条新要点",
	} {
		if n := strings.Count(xml, once); n != 1 {
			t.Errorf("%q count = %d", once, n)
		}
	}
	for _, gone := range []string{
		"XXX",
		"奇安信TSC-PPT模版",
		"PPT的设计原则",
		"字体用思源黑体",
		"如插入视频最好选择自动播放",
		"如需demo演示需要提前准备环境",
		"总时长控制在40分钟",
		"敏感内容一律脱敏",
		"文件命名规范",
		"2026-06-06",
		"<a:t>- </a:t>",
	} {
		if strings.Contains(xml, gone) {
			t.Errorf("leftover %q", gone)
		}
	}
	t.Logf("filled=%s", stable)
}

func tscExemplarSlots() ImportedSlotMap {
	return ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Background: "image1.jpeg", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Template: "{speaker}   奇安信{dept}事业部"},
			{Shape: 0, Paragraph: 1, Fill: true, Slot: "date"},
			{Shape: 1, Paragraph: 0, Fill: true, Slot: "title"},
			{Shape: 2, Paragraph: 0, Fill: false},
		}},
		{Index: 1, Role: "toc", Clone: "once", Background: "image3.jpeg", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: false},
			{Shape: 1, Paragraph: 0, Fill: false},
			{Shape: 2, Paragraph: 0, Fill: true, Template: "01.{toc_item}"},
			{Shape: 3, Paragraph: 0, Fill: true, Template: "02.{toc_item}"},
			{Shape: 4, Paragraph: 0, Fill: true, Template: "03.{toc_item}"},
			{Shape: 5, Paragraph: 0, Fill: true, Template: "04.{toc_item}"},
		}},
		{Index: 2, Role: "section", Clone: "per_section", Background: "image3.jpeg", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "section_index"},
			{Shape: 1, Paragraph: 0, Fill: true, Slot: "section_title"},
			{Shape: 2, Paragraph: 0, Fill: false},
		}},
		{Index: 3, Role: "content", Clone: "per_content", Background: "image3.jpeg", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
			{Shape: 1, Paragraph: 0, Fill: false},
			{Shape: 2, Paragraph: 0, Fill: true, Slot: "body"},
			{Shape: 2, Paragraph: 1, Fill: true, Slot: "body"},
			{Shape: 2, Paragraph: 2, Fill: true, Slot: "body"},
			{Shape: 2, Paragraph: 3, Fill: true, Slot: "body"},
			{Shape: 2, Paragraph: 4, Fill: true, Slot: "body"},
			{Shape: 2, Paragraph: 5, Fill: true, Slot: "body"},
		}},
		{Index: 4, Role: "closing", Clone: "once", Background: "image1.jpeg", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: false},
			{Shape: 1, Paragraph: 0, Fill: false},
			{Shape: 1, Paragraph: 1, Fill: false},
			{Shape: 2, Paragraph: 0, Fill: false},
		}},
	}}
}

func bgSpan(slide []byte) string {
	s := string(slide)
	i := strings.Index(s, "<p:bg")
	if i < 0 {
		return ""
	}
	j := strings.Index(s[i:], "</p:bg>")
	if j < 0 {
		return ""
	}
	return s[i : i+j+len("</p:bg>")]
}

func clipProbe(s string) string {
	if len(s) > 180 {
		return s[:180]
	}
	return s
}

func TestFillTSCExemplarMultiSectionClonesCleanly(t *testing.T) {
	path := os.Getenv("MACLAW_TSC_PPTX")
	if path == "" {
		home, _ := os.UserHomeDir()
		cand := filepath.Join(home, ".maclaw", "data", "ppt_style_sources", "ppt.pptx")
		if _, err := os.Stat(cand); err == nil {
			path = cand
		} else {
			path = `F:\AI驱动的超级开发团队打造\2026 TSC ppt模版-专场名称-讲者姓名-题目.pptx`
		}
	}
	if _, err := os.Stat(path); err != nil {
		t.Skip(err)
	}
	dst := filepath.Join(os.TempDir(), "tsc-multi-filled.pptx")
	outline := Outline{
		Title:    "大模型 RAG 工程化实践",
		Subtitle: "从 Demo 到生产",
		Slides: []OutlineSlide{
			{Title: "大模型 RAG 工程化实践", Layout: "auto", Bullets: []string{"从 Demo 到生产"}},
			{Title: "目录", Layout: "agenda", Bullets: []string{"为什么需要 RAG", "检索质量", "可信生成", "工程化落地"}},
			{Title: "为什么需要 RAG", Layout: "section"},
			{Title: "Demo 与生产的差距", Layout: "bullets", Bullets: []string{"十万级文档与权限隔离", "检索召回决定上限"}, Tables: []OutlineTable{{Headers: []string{"维度", "Demo", "生产"}, Rows: [][]string{{"文档规模", "10 篇", "10 万+"}, {"权限", "无", "多租户隔离"}}}}},
			{Title: "检索质量决定上限", Layout: "section"},
			{Title: "混合检索显著提升召回", Layout: "bullets", Bullets: []string{"BM25 补齐型号与错误码", "RRF 融合 + 重排"}, Charts: []OutlineChart{{ChartType: "bar", Title: "Recall@10 对比", Categories: []string{"纯向量", "纯BM25", "混合+重排"}, Series: []OutlineChartSeries{{Name: "Recall@10(%)", Values: []float64{68, 62, 89}}}}}},
			{Title: "让生成可信可控", Layout: "section"},
			{Title: "引用溯源与拒答机制", Layout: "bullets", Bullets: []string{"强制附带来源编号", "证据不足时明确拒答"}},
			{Title: "工程化落地路径", Layout: "section"},
			{Title: "四阶段演进路线", Layout: "bullets", Bullets: []string{"单库跑通", "混合检索", "多租户隔离", "Agent 编排"}},
			{Title: "谢谢交流", Layout: "closing"},
		},
	}
	if err := FillImportedDeck(dst, path, tscExemplarSlots(), outline); err != nil {
		t.Fatal(err)
	}
	got := readZip(t, dst)
	slides, _, _, err := slideOrder(got)
	if err != nil {
		t.Fatal(err)
	}
	// Cover + TOC + 4*(Section + Content) + Closing = 11 slides (duplicate cover dropped).
	if len(slides) != 11 {
		t.Fatalf("expected 11 slides, got %d", len(slides))
	}
	// Verify zero shared tag or notesSlide parts across all 11 slides.
	seenTag := map[string]string{}
	seenNotes := map[string]string{}
	for _, s := range slides {
		root, err := documentElement(got[s.rels])
		if err != nil {
			t.Fatalf("%s parse: %v", s.rels, err)
		}
		for _, rel := range root.findAll("Relationship") {
			typ := rel.attr("Type")
			target := resolvePart("ppt/slides", rel.attr("Target"))
			if strings.HasSuffix(typ, "/tags") {
				if prev, dup := seenTag[target]; dup {
					t.Fatalf("tag %s shared by %s and %s", target, prev, s.rels)
				}
				seenTag[target] = s.rels
			}
			if strings.HasSuffix(typ, "/notesSlide") {
				if prev, dup := seenNotes[target]; dup {
					t.Fatalf("notesSlide %s shared by %s and %s", target, prev, s.rels)
				}
				seenNotes[target] = s.rels
			}
		}
	}
	// Verify interleaved order: slide3=Sec01, slide4=Content1, slide5=Sec02, slide6=Content2.
	if !strings.Contains(string(got[slides[2].part]), "为什么需要 RAG") {
		t.Fatalf("slide 3 should be section 1, got %s", clipProbe(string(got[slides[2].part])))
	}
	if !strings.Contains(string(got[slides[3].part]), "Demo 与生产的差距") {
		t.Fatalf("slide 4 should be content 1, got %s", clipProbe(string(got[slides[3].part])))
	}
	if !strings.Contains(string(got[slides[4].part]), "检索质量决定上限") {
		t.Fatalf("slide 5 should be section 2, got %s", clipProbe(string(got[slides[4].part])))
	}
	if !strings.Contains(string(got[slides[5].part]), "混合检索显著提升召回") {
		t.Fatalf("slide 6 should be content 2, got %s", clipProbe(string(got[slides[5].part])))
	}
}
