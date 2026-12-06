package browser

import (
	"fmt"
	"testing"
)

func TestZZProbeZhihuInlineRows(t *testing.T) {
	addr := startFixtureChrome(t)
	srv, _ := fixtureServer(t, "zhihu_like.html")
	d := fixtureTab(t, addr, srv.URL+"/edit")
	spec := PublishSpec{Title: "Hugging Face Daily Papers 10.18 摘要", Body: fixtureBody}
	p := &publishRun{d: d, spec: spec, rep: &PublishReport{}, doc: parseRichBody(spec.Body, 0, "")}
	rows, err := p.inlineSettingRows()
	fmt.Printf("PROBE rows=%d err=%v\n", len(rows), err)
	for _, r := range rows {
		fmt.Printf("PROBE row i=%d label=%q text=%q\n", r.I, r.Label, r.Text)
	}
	fmt.Printf("PROBE tags=%v\n", p.panelTags())
	sc, serr := p.scanPanel()
	fmt.Printf("PROBE panel=%v err=%v fields=%d\n", sc.Panel, serr, len(sc.Fields))
	for _, f := range sc.Fields {
		fmt.Printf("PROBE field kind=%q label=%q req=%v empty=%v input=%v add=%v\n", f.Kind, f.Label, f.Required, f.Empty, f.Input, f.Add)
	}
}
