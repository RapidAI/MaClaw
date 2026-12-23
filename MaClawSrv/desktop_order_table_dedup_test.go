package main

import "testing"

func TestDesktopDropRedundantOrderTable(t *testing.T) {
	hostTable := "\n订单核对：\n| 项目 | 内容 |\n| --- | --- |\n| 订单号 | 3721476002125379 |\n| 商品 | 财运猫矿泉水 ¥1.79 |\n"
	results := []string{"支付结果：成功", hostTable}
	modelReport := "已下单并支付成功。\n\n| 项目 | 内容 |\n| --- | --- |\n| 订单号 | 3721476002125379 |\n| 合计 | ¥1.79 |\n"

	got := desktopDropRedundantOrderTable(results, modelReport)
	if len(got) != 1 || got[0] != "支付结果：成功" {
		t.Fatalf("redundant host table was not dropped: %#v", got)
	}
	// If the model report does NOT contain the verified order ID, keep the host table.
	kept := desktopDropRedundantOrderTable(results, "已下单成功。\n\n| 项目 | 内容 |\n| --- | --- |\n| 合计 | ¥1.79 |\n")
	if len(kept) != 2 {
		t.Fatalf("host table dropped even though order ID was missing from report: %#v", kept)
	}
}
