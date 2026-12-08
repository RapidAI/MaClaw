package desktopbot

import "testing"

// The opening words of a failure receipt are the contract between MaClawSrv
// (which writes the receipt) and the Hub (which reads it back to know the
// sentence already carries it). A receipt must be recognized; the model's
// own prose must not be.
func TestIsFailureLeadSentenceReadsTheOpeningOfALine(t *testing.T) {
	receipts := []string{
		"登录这关卡住了。你在这个桌面完成登录或验证，我就从这一页接着做。",
		"登录这关我过不去：同一个卡点反复出现，需要你接手。",
		"购物失败：页面证据显示支付失败或订单已取消。",
		"你确认过支付后，我没能从页面机械核验这次支付结果。",
		"这笔支付已按你的取消停止，没有继续提交订单或付款。",
		"支付这一步还没有完成。请先点「人类接管」。",
		"就差你确认一下。你确认之后我马上继续。",
		"还差个信息：收货地址。你告诉我，我马上继续。",
		"还差些信息。你补给我，我马上继续。",
		"卡在账号上。你告诉我用哪个账号，我再继续。",
		"这台电脑我打不开：同一个卡点反复出现，需要你接手。",
		"这台 Bot 的电脑没能打开：连接被拒绝。",
		"这台 Bot 的电脑现在不可用。",
		"条件还不具备。我自己换个做法再试，你不用管。",
		"我自己试过处理还是没成。要么换个做法，要么你接手这一步。",
		"卡在登录。",
		"这一步没能推进。",
	}
	for _, receipt := range receipts {
		if !IsFailureLeadSentence(receipt) {
			t.Fatalf("receipt not recognized: %q", receipt)
		}
	}
	// The lead is not always the first line: a payment that went through
	// puts 「购物成功。」 in front of it.
	multi := "购物成功。\n支付结果：成功\n但整个任务最后没能完成。\n登录这关卡住了。你在这个桌面完成登录或验证。"
	if !IsFailureLeadSentence(multi) {
		t.Fatalf("receipt behind another line not recognized: %q", multi)
	}
	// The model's own prose is not a receipt, however short it is.
	for _, prose := range []string{
		"首页没打开。",
		"已经全部发好了！",
		"我马上继续。",
		"你告诉我卡在哪一步，我再继续。",
		"还差一步就做完了。",
	} {
		if IsFailureLeadSentence(prose) {
			t.Fatalf("model prose taken for a receipt: %q", prose)
		}
	}
}
