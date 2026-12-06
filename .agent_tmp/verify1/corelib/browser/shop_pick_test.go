package browser

import (
	"strconv"
	"strings"
	"testing"
)

func TestPickShopProductPrefersSingleUnit(t *testing.T) {
	candidates := []ShopProductCandidate{
		{Title: "可口可乐经典口味汽水330*6罐", URL: "https://item.jd.com/1.html", Price: "¥11.9", Sales: "500万+条评价", Text: "可口可乐经典口味汽水330*6罐 ¥11.9 500万+条评价", Index: 0},
		{Title: "东方树叶青柑普洱500ml单瓶", URL: "https://item.jd.com/2.html", Price: "¥5.5", Sales: "已售20万+", Text: "东方树叶青柑普洱500ml单瓶 ¥5.5 已售20万+", Index: 1},
	}
	picked, ranked, err := PickShopProduct(candidates, "一瓶饮料 单瓶", "single", 0)
	if err != nil {
		t.Fatal(err)
	}
	if picked.URL != "https://item.jd.com/2.html" || len(ranked) != 2 {
		t.Fatalf("picked=%+v ranked=%+v", picked, ranked)
	}
}

func TestPickShopProductCheapestUsesParsedPrice(t *testing.T) {
	candidates := []ShopProductCandidate{
		{Title: "B 饮料", URL: "https://item.jd.com/2.html", Price: "¥12.00", Index: 0},
		{Title: "A 饮料", URL: "https://item.jd.com/1.html", Price: "¥8.50", Index: 1},
	}
	picked, _, err := PickShopProduct(candidates, "饮料", "cheapest", 0)
	if err != nil || picked.Title != "A 饮料" {
		t.Fatalf("picked=%+v err=%v", picked, err)
	}
}

func TestPickShopProductIndexCanChooseBeyondShownAlternatives(t *testing.T) {
	var candidates []ShopProductCandidate
	for i := 0; i < 8; i++ {
		candidates = append(candidates, ShopProductCandidate{Title: "饮料", URL: "https://item.jd.com/" + strconv.Itoa(i+1) + ".html", Index: i})
	}
	picked, ranked, err := PickShopProduct(candidates, "", "first", 8)
	if err != nil {
		t.Fatal(err)
	}
	if picked.Index != 7 || len(ranked) != 5 {
		t.Fatalf("picked=%+v alternatives=%d", picked, len(ranked))
	}
}

func TestPickShopProductRequiresAProductLink(t *testing.T) {
	if _, _, err := PickShopProduct([]ShopProductCandidate{{Title: "help", URL: "https://help.jd.com/a"}}, "", "", 0); err == nil || !strings.Contains(err.Error(), "no product links") {
		t.Fatalf("err=%v", err)
	}
}
