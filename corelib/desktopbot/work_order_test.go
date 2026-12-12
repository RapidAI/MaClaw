package desktopbot

import "testing"

func TestDetectWorkOrderReadsARequest(t *testing.T) {
	cases := []struct {
		name string
		text string
	}{
		{"the reported case", "需要flutter+3d的native 游戏"},
		{"asked in Chinese", "帮我把安卓编译环境装好"},
		{"object first", "把安卓编译环境装好"},
		{"a named thing", "做个flutter游戏"},
		{"a redirect", "改成重庆"},
		{"a lookup", "查一下北京天气"},
		{"a start", "开始吧"},
		{"in English", "install the android sdk"},
		{"in English, please", "please install the android sdk"},
		{"a greeting with work in it", "你好，顺便查一下北京天气"},
	}
	for _, tc := range cases {
		got, ok := DetectWorkOrder(tc.text)
		if !ok {
			t.Fatalf("%s: DetectWorkOrder(%q) = false, want a work order", tc.name, tc.text)
		}
		if got.Kind != WorkOrderRequest {
			t.Fatalf("%s: kind = %q, want %q", tc.name, got.Kind, WorkOrderRequest)
		}
		if got.Marker == "" {
			t.Fatalf("%s: no marker recorded for %q", tc.name, tc.text)
		}
	}
}

func TestDetectWorkOrderLeavesTheOtherTablesAlone(t *testing.T) {
	cases := []struct {
		name string
		text string
	}{
		{"a greeting", "你好"},
		{"a thank-you", "谢谢"},
		{"a status question", "现在进度怎么样了"},
		{"a done question", "做完了吗"},
		{"a bare agreement", "确认"},
		{"a bare go on", "继续"},
		{"a marker with nothing after it", "需要"},
		{"a marker with nothing after it", "帮我"},
		{"a refusal", "别安装那个"},
		{"a refusal of the whole thing", "我不想要"},
		{"a statement about the person", "我看了一下那个视频"},
		{"a question with no request in it", "今天天气怎么样"},
		{"an empty message", "   "},
	}
	for _, tc := range cases {
		if got, ok := DetectWorkOrder(tc.text); ok {
			t.Fatalf("%s: DetectWorkOrder(%q) = %+v, want no work order", tc.name, tc.text, got)
		}
	}
}

func TestDetectWorkOrderKeepsTheKnownOverMatch(t *testing.T) {
	// 「今天需要开会」 is the person talking about their own day. The
	// marker is there and the words after it name something, so the
	// table reads it as an order. It is the price of a table that cannot
	// time out: a request that is dropped is worse than a request that
	// is started and turned out to be a remark.
	if _, ok := DetectWorkOrder("今天需要开会"); !ok {
		t.Fatal("expected the documented over-match to stay a work order")
	}
}
