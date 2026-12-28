package docgen

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"unicode/utf8"
)

// Motifs are the built-in page layouts. A custom style picks one of
// these layouts and supplies its own colors. Colors never invent a new layout.
const (
	MotifMasthead = "masthead"
	MotifRail     = "rail"
	MotifFrame    = "frame"
	MotifBand     = "band"
	MotifLedger   = "ledger"
	MotifSidebar  = "sidebar"
	MotifPlate    = "plate"
	MotifBaseline = "baseline"
	MotifRibbon   = "ribbon"
	MotifApex     = "apex"
	MotifHorizon  = "horizon"
	MotifBotanic  = "botanic"
	MotifArch     = "arch"
)

// Style is one PDF visual system: a layout motif plus the colors that system paints.
type Style struct {
	ID          string
	Label       string
	LabelEn     string
	LabelHant   string
	Summary     string
	SummaryEn   string
	SummaryHant string
	Keywords    []string
	Motif       string
	Builtin     bool
	Colors      StyleColors
}

// StyleColors are 6-digit hex values without a leading '#'.
// The page itself stays white, because the PDF renderer does not paint a page fill.
type StyleColors struct {
	Ink    string `json:"ink"`
	Navy   string `json:"navy"`
	Accent string `json:"accent"`
	Gold   string `json:"gold"`
	Meta   string `json:"meta"`
	Rule   string `json:"rule"`
	Quote  string `json:"quote"`
	Link   string `json:"link"`
	OnDark string `json:"on_dark"`
}

// CustomStyle is a user-authored style saved from settings.
type CustomStyle struct {
	ID       string      `json:"id"`
	Label    string      `json:"label"`
	Summary  string      `json:"summary"`
	Keywords []string    `json:"keywords"`
	Motif    string      `json:"motif"`
	Colors   StyleColors `json:"colors"`
}

// StyleInfo is one row in the PDF style settings list.
type StyleInfo struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	LabelEn     string   `json:"label_en,omitempty"`
	LabelHant   string   `json:"label_hant,omitempty"`
	Summary     string   `json:"summary"`
	SummaryEn   string   `json:"summary_en,omitempty"`
	SummaryHant string   `json:"summary_hant,omitempty"`
	Keywords    []string `json:"keywords,omitempty"`
	Motif       string   `json:"motif"`
	Builtin     bool     `json:"builtin"`
	Active      bool     `json:"active"`
	Navy        string   `json:"navy"`
	Accent      string   `json:"accent"`
	Gold        string   `json:"gold"`
	Ink         string   `json:"ink"`
}

var styleMu sync.Mutex
var customStyles []Style
var activeStyleID string

func builtinStyles() []Style {
	return []Style{
		{
			ID: "gazette", Label: "公报", LabelEn: "Gazette", LabelHant: "公報",
			Summary:     "海军蓝顶栏，朱红标题线，适合通报、天气和正式报告。",
			SummaryEn:   "Navy masthead and vermilion rules for briefs and weather reports.",
			SummaryHant: "海軍藍頂欄，朱紅標題線，適合通報、天氣和正式報告。",
			Keywords:    []string{"通报", "天气", "报告", "公文"},
			Motif:       MotifMasthead, Builtin: true,
			Colors: StyleColors{Ink: "1C1917", Navy: "0E2A47", Accent: "C2410C", Gold: "A16207", Meta: "3F3F46", Rule: "C2410C", Quote: "7C2D12", Link: "1D4ED8", OnDark: "F8FAFC"},
		},
		{
			ID: "brief", Label: "简报", LabelEn: "Brief", LabelHant: "簡報",
			Summary:     "左侧青色立柱，墨色标题，适合一页简报。",
			SummaryEn:   "A teal rail and ink titles for a one-page brief.",
			SummaryHant: "左側青色立柱，墨色標題，適合一頁簡報。",
			Keywords:    []string{"简报", "纪要", "摘要"},
			Motif:       MotifRail, Builtin: true,
			Colors: StyleColors{Ink: "1C1917", Navy: "134E4A", Accent: "0F766E", Gold: "B45309", Meta: "44403C", Rule: "0F766E", Quote: "115E59", Link: "0F766E", OnDark: "F0FDFA"},
		},
		{
			ID: "dossier", Label: "案卷", LabelEn: "Dossier", LabelHant: "案卷",
			Summary:     "金线双框，酒红标题居中，适合案卷和会议纪要。",
			SummaryEn:   "A gold double frame and centered burgundy titles for dossiers.",
			SummaryHant: "金線雙框，酒紅標題居中，適合案卷和會議紀要。",
			Keywords:    []string{"案卷", "纪要", "会议", "卷宗"},
			Motif:       MotifFrame, Builtin: true,
			Colors: StyleColors{Ink: "292524", Navy: "44403C", Accent: "7F1D1D", Gold: "A16207", Meta: "57534E", Rule: "A16207", Quote: "7F1D1D", Link: "7F1D1D", OnDark: "FFF7ED"},
		},
		{
			ID: "atlas", Label: "图志", LabelEn: "Atlas", LabelHant: "圖志",
			Summary:     "钴蓝顶带加琥珀短标，适合数据和图表说明。",
			SummaryEn:   "A cobalt band and amber marker for data and figure notes.",
			SummaryHant: "鈷藍頂帶加琥珀短標，適合數據和圖表說明。",
			Keywords:    []string{"数据", "图表", "图志", "统计"},
			Motif:       MotifBand, Builtin: true,
			Colors: StyleColors{Ink: "1E293B", Navy: "1E3A8A", Accent: "C2410C", Gold: "B45309", Meta: "334155", Rule: "1E3A8A", Quote: "9A3412", Link: "1D4ED8", OnDark: "EFF6FF"},
		},
		{
			ID: "ledger", Label: "清册", LabelEn: "Ledger", LabelHant: "清冊",
			Summary:     "粗绿线压题，标题更紧，适合表格清册。",
			SummaryEn:   "A heavy green rule and compact titles for ledgers and tables.",
			SummaryHant: "粗綠線壓題，標題更緊，適合表格清冊。",
			Keywords:    []string{"表格", "清册", "清单", "台账"},
			Motif:       MotifLedger, Builtin: true,
			Colors: StyleColors{Ink: "1C1917", Navy: "14532D", Accent: "166534", Gold: "A16207", Meta: "3F3F46", Rule: "14532D", Quote: "14532D", Link: "166534", OnDark: "F0FDF4"},
		},
		{
			ID: "official", Label: "红头公文", LabelEn: "Official Red", LabelHant: "紅頭公文",
			Summary:     "红头横幅与庄重正文，适合公文、通知与函件。",
			SummaryEn:   "A red masthead and formal body for official letters.",
			SummaryHant: "紅頭橫幅與莊重正文，適合公文、通知與函件。",
			Keywords:    []string{"公文", "红头文件", "通知", "函件", "政务公文"},
			Motif:       MotifMasthead, Builtin: true,
			Colors: StyleColors{Ink: "1F1F1F", Navy: "8C1F28", Accent: "B42B2B", Gold: "8C6B1F", Meta: "555555", Rule: "8C1F28", Quote: "7A1E24", Link: "8C1F28", OnDark: "FFF4E6"},
		},
		{
			ID: "academic", Label: "学术论文", LabelEn: "Academic", LabelHant: "學術論文",
			Summary:     "蓝灰题头与克制正文，适合论文与研究报告。",
			SummaryEn:   "A slate-blue head and restrained body for papers.",
			SummaryHant: "藍灰題頭與克制正文，適合論文與研究報告。",
			Keywords:    []string{"论文", "学术", "研究报告", "期刊", "开题"},
			Motif:       MotifMasthead, Builtin: true,
			Colors: StyleColors{Ink: "111827", Navy: "1E3A5F", Accent: "3E5F8A", Gold: "715D2A", Meta: "4B5563", Rule: "1E3A5F", Quote: "374151", Link: "1D4ED8", OnDark: "F1F5F9"},
		},
		{
			ID: "weekly", Label: "周报月报", LabelEn: "Weekly Report", LabelHant: "週報月報",
			Summary:     "绿色立柱与清爽标题，适合周报月报。",
			SummaryEn:   "A green rail and fresh titles for weekly and monthly reports.",
			SummaryHant: "綠色立柱與清爽標題，適合週報月報。",
			Keywords:    []string{"周报", "月报", "周度总结", "月度汇报", "日报"},
			Motif:       MotifRail, Builtin: true,
			Colors: StyleColors{Ink: "1C1917", Navy: "1A5C3A", Accent: "15803D", Gold: "9A6A0B", Meta: "3F3F46", Rule: "1A5C3A", Quote: "166534", Link: "15803D", OnDark: "F0FDF4"},
		},
		{
			ID: "medical", Label: "医疗健康", LabelEn: "Healthcare", LabelHant: "醫療健康",
			Summary:     "青蓝立柱与冷静正文，适合医疗与健康内容。",
			SummaryEn:   "A teal rail and calm body for healthcare notes.",
			SummaryHant: "青藍立柱與冷靜正文，適合醫療與健康內容。",
			Keywords:    []string{"医疗", "健康", "体检", "义诊", "病例"},
			Motif:       MotifRail, Builtin: true,
			Colors: StyleColors{Ink: "1C1917", Navy: "155E75", Accent: "0E7490", Gold: "A16207", Meta: "44403C", Rule: "0E7490", Quote: "155E75", Link: "0E7490", OnDark: "F0FDFA"},
		},
		{
			ID: "legal", Label: "法律合同", LabelEn: "Legal", LabelHant: "法律合同",
			Summary:     "酒红细框与疏朗正文，适合合同与法律意见。",
			SummaryEn:   "A burgundy frame and airy body for contracts and legal opinions.",
			SummaryHant: "酒紅細框與疏朗正文，適合合同與法律意見。",
			Keywords:    []string{"合同", "法律", "协议", "合规", "律师"},
			Motif:       MotifFrame, Builtin: true,
			Colors: StyleColors{Ink: "292524", Navy: "404040", Accent: "991B1B", Gold: "8A6A1C", Meta: "57534E", Rule: "991B1B", Quote: "7F1D1D", Link: "991B1B", OnDark: "FFF7ED"},
		},
		{
			ID: "tech", Label: "技术文档", LabelEn: "Technical", LabelHant: "技術文檔",
			Summary:     "天蓝顶带与紧凑正文，适合技术文档与接口说明。",
			SummaryEn:   "A sky band and compact body for technical docs.",
			SummaryHant: "天藍頂帶與緊湊正文，適合技術文檔與接口說明。",
			Keywords:    []string{"技术文档", "API", "接口文档", "技术方案", "研发"},
			Motif:       MotifBand, Builtin: true,
			Colors: StyleColors{Ink: "1E293B", Navy: "334155", Accent: "0369A1", Gold: "B45309", Meta: "475569", Rule: "0369A1", Quote: "334155", Link: "0369A1", OnDark: "F0F9FF"},
		},
		{
			ID: "course", Label: "培训讲义", LabelEn: "Training Notes", LabelHant: "培訓講義",
			Summary:     "琥珀标记与友好标题，适合培训讲义与学习资料。",
			SummaryEn:   "Amber markers and friendly titles for training handouts.",
			SummaryHant: "琥珀標記與友好標題，適合培訓講義與學習資料。",
			Keywords:    []string{"讲义", "培训", "课程", "教案", "学习资料"},
			Motif:       MotifBand, Builtin: true,
			Colors: StyleColors{Ink: "1F2937", Navy: "274C77", Accent: "B45309", Gold: "92400E", Meta: "4B5563", Rule: "B45309", Quote: "92400E", Link: "1D4ED8", OnDark: "FFFBEB"},
		},
		{
			ID: "finance", Label: "财务报表", LabelEn: "Financial", LabelHant: "財務報表",
			Summary:     "藏蓝粗线与表格优先，适合财报、审计与预算。",
			SummaryEn:   "A navy rule and table-first layout for finance and budgets.",
			SummaryHant: "藏藍粗線與表格優先，適合財報、審計與預算。",
			Keywords:    []string{"财务", "财报", "报表", "审计", "预算"},
			Motif:       MotifLedger, Builtin: true,
			Colors: StyleColors{Ink: "1C1917", Navy: "0B2545", Accent: "8C6D1F", Gold: "8A6614", Meta: "3F3F46", Rule: "0B2545", Quote: "0B2545", Link: "0B2545", OnDark: "FFF8E7"},
		},
		{
			ID: "plan", Label: "项目方案", LabelEn: "Proposal", LabelHant: "項目方案",
			Summary:     "靛蓝侧栏与分节清晰，适合方案书与立项报告。",
			SummaryEn:   "An indigo sidebar and clear sections for proposals.",
			SummaryHant: "靛藍側欄與分節清晰，適合方案書與立項報告。",
			Keywords:    []string{"方案", "立项", "项目方案", "可行性", "规划书"},
			Motif:       MotifSidebar, Builtin: true,
			Colors: StyleColors{Ink: "1C1917", Navy: "312E81", Accent: "4338CA", Gold: "A16207", Meta: "4B5563", Rule: "312E81", Quote: "3730A3", Link: "4338CA", OnDark: "EEF2FF"},
		},
		{
			ID: "minutes", Label: "会议纪要", LabelEn: "Minutes", LabelHant: "會議紀要",
			Summary:     "蓝灰侧栏与条目排版，适合会议纪要与决议。",
			SummaryEn:   "A blue-gray sidebar and itemized body for minutes.",
			SummaryHant: "藍灰側欄與條目排版，適合會議紀要與決議。",
			Keywords:    []string{"纪要", "会议纪要", "决议", "例会", "议题"},
			Motif:       MotifSidebar, Builtin: true,
			Colors: StyleColors{Ink: "1C1917", Navy: "41546B", Accent: "9A5423", Gold: "8A6B33", Meta: "57534E", Rule: "41546B", Quote: "41546B", Link: "41546B", OnDark: "F4F7FA"},
		},
		{
			ID: "manual", Label: "产品手册", LabelEn: "Product Manual", LabelHant: "產品手冊",
			Summary:     "石墨铭牌与步骤友好，适合手册与使用指南。",
			SummaryEn:   "A graphite plate and step-friendly layout for manuals.",
			SummaryHant: "石墨銘牌與步驟友好，適合手冊與使用指南。",
			Keywords:    []string{"手册", "说明书", "操作手册", "指南", "使用说明"},
			Motif:       MotifPlate, Builtin: true,
			Colors: StyleColors{Ink: "1C1917", Navy: "292524", Accent: "C2410C", Gold: "A16207", Meta: "57534E", Rule: "C2410C", Quote: "431407", Link: "C2410C", OnDark: "FFF7ED"},
		},
		{
			ID: "swiss", Label: "瑞士网格", LabelEn: "Swiss Grid", LabelHant: "瑞士網格",
			Summary:     "黑白基线网格与超大标题，适合设计提案与极简报告。",
			SummaryEn:   "A baseline grid and oversized titles for design proposals.",
			SummaryHant: "黑白基線網格與超大標題，適合設計提案與極簡報告。",
			Keywords:    []string{"设计提案", "极简", "作品集", "版式", "瑞士"},
			Motif:       MotifBaseline, Builtin: true,
			Colors: StyleColors{Ink: "111111", Navy: "1A1A1A", Accent: "D9261C", Gold: "8A6B1F", Meta: "525252", Rule: "1A1A1A", Quote: "525252", Link: "1A1A1A", OnDark: "FAFAFA"},
		},
		{
			ID: "steel", Label: "石墨钢", LabelEn: "Steel Baseline", LabelHant: "石墨鋼",
			Summary:     "钢灰基线与克制正文，适合工程文档与技术规格。",
			SummaryEn:   "Steel-gray baselines and a restrained body for engineering specs.",
			SummaryHant: "鋼灰基線與克制正文，適合工程文檔與技術規格。",
			Keywords:    []string{"工程", "技术规格", "规格书", "工程文档", "设备"},
			Motif:       MotifBaseline, Builtin: true,
			Colors: StyleColors{Ink: "22262B", Navy: "3E4C59", Accent: "52606D", Gold: "8A6B1F", Meta: "52606D", Rule: "9AA5B1", Quote: "3E4C59", Link: "3E4C59", OnDark: "F5F7FA"},
		},
		{
			ID: "violet", Label: "紫峰企划", LabelEn: "Violet Apex", LabelHant: "紫峰企劃",
			Summary:     "紫蓝层叠山峰与大标题，适合品牌企划与潮流方案。",
			SummaryEn:   "Layered violet summits and big titles for brand proposals.",
			SummaryHant: "紫藍層疊山峰與大標題，適合品牌企劃與潮流方案。",
			Keywords:    []string{"品牌企划", "潮流", "创意提案", "品牌焕新", "时尚"},
			Motif:       MotifApex, Builtin: true,
			Colors: StyleColors{Ink: "1E1B2E", Navy: "3E2C8F", Accent: "7C4DDB", Gold: "8A6B1F", Meta: "5E5A78", Rule: "3E2C8F", Quote: "4A3B8C", Link: "6D43D4", OnDark: "F2ECFF"},
		},
		{
			ID: "ember", Label: "暖橙悬带", LabelEn: "Ember Ribbon", LabelHant: "暖橙懸帶",
			Summary:     "深棕悬带折角与暖金收边，适合活动企划与产品介绍。",
			SummaryEn:   "A folded ember ribbon and warm gold edges for campaigns.",
			SummaryHant: "深棕懸帶折角與暖金收邊，適合活動企劃與產品介紹。",
			Keywords:    []string{"活动企划", "产品介绍", "营销策划", "发布会", "促销"},
			Motif:       MotifRibbon, Builtin: true,
			Colors: StyleColors{Ink: "2B1A12", Navy: "7C2D12", Accent: "D9480F", Gold: "A16207", Meta: "5F3A26", Rule: "7C2D12", Quote: "7C2D12", Link: "C2410C", OnDark: "FFF4E6"},
		},
		{
			ID: "summit", Label: "巅峰报告", LabelEn: "Summit Report", LabelHant: "巔峰報告",
			Summary:     "靛蓝层叠山峰与金标记，适合年度总结与战略规划。",
			SummaryEn:   "Indigo summits and gold marks for annual reviews.",
			SummaryHant: "靛藍層疊山峰與金標記，適合年度總結與戰略規劃。",
			Keywords:    []string{"年度总结", "战略规划", "年度回顾", "述职", "总结报告"},
			Motif:       MotifApex, Builtin: true,
			Colors: StyleColors{Ink: "1C2237", Navy: "1C2A4A", Accent: "2F5DB3", Gold: "A16207", Meta: "4A5570", Rule: "1C2A4A", Quote: "2E4170", Link: "2F5DB3", OnDark: "F0F4FF"},
		},
		{
			ID: "dawn", Label: "晨曦画报", LabelEn: "Dawn Horizon", LabelHant: "晨曦畫報",
			Summary:     "柔暖晨光弧线与层叠地平线，适合愿景发布与人文报告。",
			SummaryEn:   "Warm sunrise arcs and layered horizon for vision decks and stories.",
			SummaryHant: "柔暖晨光弧線與層疊地平線，適合願景發布與人文報告。",
			Keywords:    []string{"愿景", "晨曦", "画报", "人文", "展望"},
			Motif:       MotifHorizon, Builtin: true,
			Colors: StyleColors{Ink: "2B2420", Navy: "4A332D", Accent: "B5543A", Gold: "8F6A2E", Meta: "5E5049", Rule: "B5543A", Quote: "7A3E2D", Link: "9E4530", OnDark: "FAF4EE"},
		},
		{
			ID: "sage", Label: "森屿手札", LabelEn: "Sage Botanic", LabelHant: "森嶼手札",
			Summary:     "鼠尾草绿有机色块与流动曲边，适合自然、ESG与品牌手记。",
			SummaryEn:   "Organic sage washes and flowing curves for nature, ESG, and journals.",
			SummaryHant: "鼠尾草綠有機色塊與流動曲邊，適合自然、ESG與品牌手記。",
			Keywords:    []string{"自然", "生态", "环保", "手札", "植物"},
			Motif:       MotifBotanic, Builtin: true,
			Colors: StyleColors{Ink: "262E28", Navy: "2F4A3B", Accent: "527962", Gold: "8C6F38", Meta: "4F5C52", Rule: "3E634D", Quote: "2F4A3B", Link: "355E47", OnDark: "F3F6F1"},
		},
		{
			ID: "gallery", Label: "拱廊策展", LabelEn: "Gallery Arch", LabelHant: "拱廊策展",
			Summary:     "圆拱画廊框景与黄铜细弧，适合策展、画册与精品提案。",
			SummaryEn:   "Rounded gallery arch frame and brass curves for curatorial brochures.",
			SummaryHant: "圓拱畫廊框景與黃銅細弧，適合策展、畫冊與精品提案。",
			Keywords:    []string{"策展", "画册", "艺术", "展览", "精品"},
			Motif:       MotifArch, Builtin: true,
			Colors: StyleColors{Ink: "2B2328", Navy: "463242", Accent: "8F4E5A", Gold: "8A6B32", Meta: "5B4F56", Rule: "463242", Quote: "6E3A44", Link: "463242", OnDark: "FAF5F3"},
		},
	}
}

// ActiveStyle is the style every PDF uses when the document does not name one.
// An empty selection is the first built-in style.
func ActiveStyle() Style {
	styleMu.Lock()
	id := activeStyleID
	styles := append([]Style(nil), customStyles...)
	styleMu.Unlock()
	if style, ok := findStyle(id, styles); ok {
		return style
	}
	return builtinStyles()[0]
}

// SetActiveStyle selects the style used by later PDF renders.
// An empty id restores the first built-in style.
func SetActiveStyle(id string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		styleMu.Lock()
		activeStyleID = ""
		styleMu.Unlock()
		return nil
	}
	if _, ok := LookupStyle(id); !ok {
		return fmt.Errorf("pdf_style_unknown")
	}
	styleMu.Lock()
	activeStyleID = id
	styleMu.Unlock()
	return nil
}

// LookupStyle returns a built-in or custom style by id.
func LookupStyle(id string) (Style, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		return Style{}, false
	}
	styleMu.Lock()
	styles := append([]Style(nil), customStyles...)
	styleMu.Unlock()
	return findStyle(id, styles)
}

func findStyle(id string, custom []Style) (Style, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		return Style{}, false
	}
	for _, style := range builtinStyles() {
		if style.ID == id {
			return style, true
		}
	}
	for _, style := range custom {
		if style.ID == id {
			return style, true
		}
	}
	return Style{}, false
}

func styleForSpec(spec Spec) Style {
	if spec.boundStyle.ID != "" {
		return spec.boundStyle
	}
	if style, ok := LookupStyle(spec.StyleID); ok {
		return style
	}
	return ActiveStyle()
}

// ListStyleInfo returns built-in styles first, then custom styles.
func ListStyleInfo() []StyleInfo {
	active := ActiveStyle().ID
	out := make([]StyleInfo, 0, 8)
	for _, style := range allStyles() {
		out = append(out, style.info(style.ID == active))
	}
	return out
}

func allStyles() []Style {
	styleMu.Lock()
	custom := append([]Style(nil), customStyles...)
	styleMu.Unlock()
	return append(builtinStyles(), custom...)
}

func (s Style) info(active bool) StyleInfo {
	return StyleInfo{
		ID: s.ID, Label: s.Label, LabelEn: s.LabelEn, LabelHant: s.LabelHant,
		Summary: s.Summary, SummaryEn: s.SummaryEn, SummaryHant: s.SummaryHant,
		Keywords: append([]string(nil), s.Keywords...),
		Motif:    s.Motif, Builtin: s.Builtin, Active: active,
		Navy: s.Colors.Navy, Accent: s.Colors.Accent, Gold: s.Colors.Gold, Ink: s.Colors.Ink,
	}
}

// SetCustomStyles replaces user-authored styles. Nil clears them.
// A colliding or invalid style rejects the whole update.
func SetCustomStyles(styles []CustomStyle) error {
	next := make([]Style, 0, len(styles))
	seen := map[string]bool{}
	for _, style := range styles {
		spec, err := style.spec()
		if err != nil {
			return err
		}
		if seen[spec.ID] {
			return fmt.Errorf("pdf_style_id_taken")
		}
		seen[spec.ID] = true
		next = append(next, spec)
	}
	styleMu.Lock()
	customStyles = next
	if activeStyleID != "" {
		if _, ok := findStyle(activeStyleID, next); !ok {
			activeStyleID = ""
		}
	}
	styleMu.Unlock()
	return nil
}

// ValidateCustomStyle checks a user style without installing it.
func ValidateCustomStyle(style CustomStyle) error {
	_, err := style.spec()
	return err
}

// Normalized returns the style after id, motif, and contrast checks.
func (s CustomStyle) Normalized() (CustomStyle, error) {
	spec, err := s.spec()
	if err != nil {
		return CustomStyle{}, err
	}
	return CustomStyle{
		ID: spec.ID, Label: spec.Label, Summary: spec.Summary,
		Keywords: spec.Keywords, Motif: spec.Motif, Colors: spec.Colors,
	}, nil
}

func (s CustomStyle) spec() (Style, error) {
	id := strings.ToLower(strings.TrimSpace(s.ID))
	if !validPDFStyleID(id) {
		return Style{}, fmt.Errorf("pdf_style_id_invalid")
	}
	if builtinStyleID(id) {
		return Style{}, fmt.Errorf("pdf_style_id_taken")
	}
	label := strings.TrimSpace(s.Label)
	if !plainPDFStyleText(label) || utf8.RuneCountInString(label) > 16 {
		return Style{}, fmt.Errorf("pdf_style_label_invalid")
	}
	summary := strings.TrimSpace(s.Summary)
	if !plainPDFStyleText(summary) || utf8.RuneCountInString(summary) > 80 {
		return Style{}, fmt.Errorf("pdf_style_summary_invalid")
	}
	motif, err := normalizeMotif(s.Motif)
	if err != nil {
		return Style{}, err
	}
	keywords := normalizeKeywords(s.Keywords)
	if len(keywords) == 0 {
		return Style{}, fmt.Errorf("pdf_style_keywords_required")
	}
	colors, err := normalizeStyleColors(s.Colors)
	if err != nil {
		return Style{}, err
	}
	return Style{
		ID: id, Label: label, Summary: summary, Keywords: keywords,
		Motif: motif, Colors: colors,
	}, nil
}

func builtinStyleID(id string) bool {
	for _, style := range builtinStyles() {
		if style.ID == id {
			return true
		}
	}
	return false
}

func validPDFStyleID(id string) bool {
	if len(id) < 2 || len(id) > 32 {
		return false
	}
	for i, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r == '-' && i > 0 && i < len(id)-1:
		default:
			return false
		}
	}
	return true
}

func plainPDFStyleText(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	return !strings.ContainsAny(text, "\r\n\t`")
}

func normalizeKeywords(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, keyword := range in {
		keyword = strings.TrimSpace(keyword)
		if !plainPDFStyleText(keyword) || utf8.RuneCountInString(keyword) < 2 || utf8.RuneCountInString(keyword) > 16 || seen[keyword] {
			continue
		}
		seen[keyword] = true
		out = append(out, keyword)
		if len(out) == 8 {
			break
		}
	}
	return out
}

func normalizeMotif(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case MotifMasthead, "顶栏", "公报":
		return MotifMasthead, nil
	case MotifRail, "立柱", "简报":
		return MotifRail, nil
	case MotifFrame, "双框", "案卷":
		return MotifFrame, nil
	case MotifBand, "色带", "图志":
		return MotifBand, nil
	case MotifLedger, "粗线", "清册":
		return MotifLedger, nil
	case MotifSidebar, "侧栏", "方案":
		return MotifSidebar, nil
	case MotifPlate, "铭牌", "手册":
		return MotifPlate, nil
	case MotifBaseline, "基线", "瑞士":
		return MotifBaseline, nil
	case MotifRibbon, "悬带", "飘带":
		return MotifRibbon, nil
	case MotifApex, "折角", "山峰":
		return MotifApex, nil
	case MotifHorizon, "地平线", "晨光":
		return MotifHorizon, nil
	case MotifBotanic, "植物", "自然", "森屿":
		return MotifBotanic, nil
	case MotifArch, "拱门", "画廊", "拱廊":
		return MotifArch, nil
	default:
		return "", fmt.Errorf("pdf_style_motif_invalid")
	}
}

func normalizeStyleColors(in StyleColors) (StyleColors, error) {
	fields := []*string{&in.Ink, &in.Navy, &in.Accent, &in.Gold, &in.Meta, &in.Rule, &in.Quote, &in.Link, &in.OnDark}
	for _, field := range fields {
		hex, ok := normalizeHex(*field)
		if !ok {
			return StyleColors{}, fmt.Errorf("pdf_style_color_invalid")
		}
		*field = hex
	}
	white := [3]uint8{255, 255, 255}
	// Accent, gold, and rule are 9pt title text and rule glyphs, not only page bars.
	in.Ink = darkenForContrast(in.Ink, white, 4.5)
	in.Navy = darkenForContrast(in.Navy, white, 4.5)
	in.Meta = darkenForContrast(in.Meta, white, 4.5)
	in.Quote = darkenForContrast(in.Quote, white, 4.5)
	in.Link = darkenForContrast(in.Link, white, 4.5)
	in.Accent = darkenForContrast(in.Accent, white, 4.5)
	in.Gold = darkenForContrast(in.Gold, white, 4.5)
	in.Rule = darkenForContrast(in.Rule, white, 4.5)
	navy := mustRGB(in.Navy)
	in.OnDark = lightenForContrast(in.OnDark, navy, 4.5)
	return in, nil
}

func normalizeHex(raw string) (string, bool) {
	hex := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if len(hex) != 6 {
		return "", false
	}
	for _, r := range hex {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
		default:
			return "", false
		}
	}
	return strings.ToUpper(hex), true
}

func cssHex(hex string) string {
	hex, ok := normalizeHex(hex)
	if !ok {
		return "#1C1917"
	}
	return "#" + hex
}

func mustRGB(hex string) [3]uint8 {
	rgb, ok := parseHex(hex)
	if !ok {
		return [3]uint8{28, 25, 23}
	}
	return rgb
}

func parseHex(hex string) ([3]uint8, bool) {
	norm, ok := normalizeHex(hex)
	if !ok {
		return [3]uint8{}, false
	}
	var rgb [3]uint8
	for i := 0; i < 3; i++ {
		var v byte
		for _, r := range norm[i*2 : i*2+2] {
			v *= 16
			switch {
			case r >= '0' && r <= '9':
				v += byte(r - '0')
			case r >= 'A' && r <= 'F':
				v += byte(r-'A') + 10
			}
		}
		rgb[i] = v
	}
	return rgb, true
}

func darkenForContrast(hex string, against [3]uint8, min float64) string {
	rgb := mustRGB(hex)
	for i := 0; i < 8 && contrastRatio(rgb, against) < min; i++ {
		rgb[0] = uint8(float64(rgb[0]) * 0.82)
		rgb[1] = uint8(float64(rgb[1]) * 0.82)
		rgb[2] = uint8(float64(rgb[2]) * 0.82)
	}
	if contrastRatio(rgb, against) < min {
		return "142033"
	}
	return formatHex(rgb)
}

func lightenForContrast(hex string, against [3]uint8, min float64) string {
	rgb := mustRGB(hex)
	for i := 0; i < 8 && contrastRatio(rgb, against) < min; i++ {
		rgb[0] = uint8(math.Min(255, float64(rgb[0])+28))
		rgb[1] = uint8(math.Min(255, float64(rgb[1])+28))
		rgb[2] = uint8(math.Min(255, float64(rgb[2])+28))
	}
	if contrastRatio(rgb, against) < min {
		return "F8FAFC"
	}
	return formatHex(rgb)
}

func formatHex(rgb [3]uint8) string {
	return fmt.Sprintf("%02X%02X%02X", rgb[0], rgb[1], rgb[2])
}

func contrastRatio(a, b [3]uint8) float64 {
	l1 := relativeLuminance(a)
	l2 := relativeLuminance(b)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func relativeLuminance(rgb [3]uint8) float64 {
	ch := func(v uint8) float64 {
		c := float64(v) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(rgb[0]) + 0.7152*ch(rgb[1]) + 0.0722*ch(rgb[2])
}

// headingLook is the styled heading size, color, and alignment.
// align is empty or "center". size and color are empty when no style is active.
func (s Style) headingLook(prefix string) (size, color, align string) {
	if s.ID == "" {
		return "", "", ""
	}
	navy := cssHex(s.Colors.Navy)
	accent := cssHex(s.Colors.Accent)
	gold := cssHex(s.Colors.Gold)
	ink := cssHex(s.Colors.Ink)
	switch s.Motif {
	case MotifLedger:
		switch prefix {
		case "##### ":
			return "8.5pt", gold, ""
		case "#### ":
			return "9.5pt", accent, ""
		case "### ":
			return "11pt", navy, ""
		case "## ":
			return "12.5pt", navy, ""
		default:
			return "14.5pt", navy, ""
		}
	case MotifFrame:
		switch prefix {
		case "##### ":
			return "8.5pt", gold, "center"
		case "#### ":
			return "9.5pt", accent, "center"
		case "### ":
			return "11.5pt", navy, ""
		case "## ":
			return "14pt", accent, "center"
		default:
			return "17pt", accent, "center"
		}
	case MotifRail:
		switch prefix {
		case "##### ":
			return "8.5pt", gold, ""
		case "#### ":
			return "9.5pt", navy, ""
		case "### ":
			return "11.5pt", navy, ""
		case "## ":
			return "14.5pt", accent, ""
		default:
			return "17.5pt", ink, ""
		}
	case MotifBand:
		switch prefix {
		case "##### ":
			return "8.5pt", gold, ""
		case "#### ":
			return "9.5pt", gold, ""
		case "### ":
			return "11.5pt", accent, ""
		case "## ":
			return "14.5pt", accent, ""
		default:
			return "17.5pt", navy, ""
		}
	case MotifSidebar:
		switch prefix {
		case "##### ":
			return "8.5pt", gold, ""
		case "#### ":
			return "9.5pt", navy, ""
		case "### ":
			return "11.5pt", navy, ""
		case "## ":
			return "15pt", accent, ""
		default:
			return "18pt", navy, ""
		}
	case MotifPlate:
		switch prefix {
		case "##### ":
			return "8.5pt", gold, ""
		case "#### ":
			return "9.5pt", accent, ""
		case "### ":
			return "11.5pt", navy, ""
		case "## ":
			return "15pt", navy, ""
		default:
			return "18pt", ink, ""
		}
	case MotifBaseline:
		switch prefix {
		case "##### ":
			return "8pt", gold, ""
		case "#### ":
			return "9pt", accent, ""
		case "### ":
			return "10.5pt", navy, ""
		case "## ":
			return "13.5pt", ink, ""
		default:
			return "16pt", ink, ""
		}
	case MotifRibbon:
		switch prefix {
		case "##### ":
			return "8.5pt", gold, ""
		case "#### ":
			return "9.5pt", accent, ""
		case "### ":
			return "11.5pt", accent, ""
		case "## ":
			return "14.5pt", navy, ""
		default:
			return "18pt", navy, ""
		}
	case MotifApex:
		switch prefix {
		case "##### ":
			return "8.5pt", gold, ""
		case "#### ":
			return "9.5pt", accent, ""
		case "### ":
			return "11.5pt", navy, ""
		case "## ":
			return "15pt", accent, ""
		default:
			return "18pt", navy, ""
		}
	case MotifHorizon:
		switch prefix {
		case "##### ":
			return "8.5pt", gold, ""
		case "#### ":
			return "9.5pt", accent, ""
		case "### ":
			return "11.5pt", navy, ""
		case "## ":
			return "14.5pt", accent, ""
		default:
			return "18pt", navy, ""
		}
	case MotifBotanic:
		switch prefix {
		case "##### ":
			return "8.5pt", gold, ""
		case "#### ":
			return "9.5pt", accent, ""
		case "### ":
			return "11.5pt", navy, ""
		case "## ":
			return "14.5pt", navy, ""
		default:
			return "17.5pt", ink, ""
		}
	case MotifArch:
		switch prefix {
		case "##### ":
			return "8.5pt", gold, "center"
		case "#### ":
			return "9.5pt", accent, "center"
		case "### ":
			return "11.5pt", navy, ""
		case "## ":
			return "14.5pt", navy, "center"
		default:
			return "18pt", navy, "center"
		}
	default:
		switch prefix {
		case "##### ":
			return "8.5pt", gold, ""
		case "#### ":
			return "9.5pt", accent, ""
		case "### ":
			return "11.5pt", accent, ""
		case "## ":
			return "15pt", navy, ""
		default:
			return "18pt", navy, ""
		}
	}
}
