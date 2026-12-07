package browser

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// managedExcludedSchemes are external-protocol schemes the managed browser
// must never hand to the OS. Shopping pages auto-fire these (openapp.jdmobile://,
// taobao://, ...) to pull the user into the native app; without an exclusion
// Chromium shows a modal "Open xdg-open?" confirmation that eats every click
// on the page until it is answered, and an unattended bot cannot answer it.
// excluded=true blocks the handoff silently — no dialog at all.
//
// Measured on Chromium 156 (2026-12-08): the "excluded_schemes" pref is dead
// there — the string is not in the binary any more, and a profile that still
// carries it shows the prompt anyway. Chromium has no "block this scheme"
// setting left, so the only ways out are to answer the prompt or to allow
// the scheme (protocol_handler.allowed_origin_protocol_pairs), which hands
// the URL to the OS instead. The Linux desktop cancels the prompt instead;
// see desktopd/image/desktop_supervisor.py (dismiss_external_protocol_dialog).
var managedExcludedSchemes = []string{
	"jdmobile", "openapp.jdmobile", "jd", "jdcaller",
	"taobao", "tbopen", "tmall", "alipay", "alipays", "alipayqr",
	"pinduoduo", "dewu", "poizon", "suning", "vip", "kaola",
	"weixin", "wechat", "mqq", "qq", "tim", "dingtalk", "wxwork",
	"snssdk1128", "snssdk2329", "douyin", "iesdouyin", "kuaishou", "xhsdiscover",
	"meituan", "meituanwaimai", "eleme", "dianping", "imeituan",
	"baiduboxapp", "baidumap", "zhihu", "bilibili", "youku", "iqiyi", "kuaikan",
	"amap", "qqmap", "ctrip", "qunar", "didi", "neteasemusic", "qqmusic",
	"intent", "market",
}

// EnsureManagedProfilePrefs merges the automation prefs into the managed
// browser profile's Default/Preferences. It preserves every existing key and
// only writes when something changes. A running browser overwrites the file
// on exit, so this is most effective before launch; calling it again on every
// launch keeps the keys present after restarts.
func EnsureManagedProfilePrefs(profileDir string) {
	profileDir = strings.TrimSpace(profileDir)
	if profileDir == "" {
		return
	}
	prefsPath := filepath.Join(profileDir, "Default", "Preferences")
	raw, err := os.ReadFile(prefsPath)
	prefs := map[string]any{}
	if err == nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, &prefs); err != nil {
			// A corrupt Preferences file is Chromium's own repair problem;
			// never rewrite it here.
			log.Printf("[browser] preferences unparsable, skipping excluded-schemes merge: %s", prefsPath)
			return
		}
	}
	handler, _ := prefs["protocol_handler"].(map[string]any)
	if handler == nil {
		handler = map[string]any{}
	}
	excluded, _ := handler["excluded_schemes"].(map[string]any)
	if excluded == nil {
		excluded = map[string]any{}
	}
	changed := false
	for _, scheme := range managedExcludedSchemes {
		if blocked, ok := excluded[scheme].(bool); !ok || !blocked {
			excluded[scheme] = true
			changed = true
		}
	}
	if !changed {
		return
	}
	handler["excluded_schemes"] = excluded
	prefs["protocol_handler"] = handler
	if err := os.MkdirAll(filepath.Dir(prefsPath), 0o755); err != nil {
		log.Printf("[browser] preferences dir create failed: %v", err)
		return
	}
	out, err := json.Marshal(prefs)
	if err != nil {
		return
	}
	tmp := prefsPath + ".maclaw-tmp"
	if err := os.WriteFile(tmp, out, 0o644); err != nil {
		log.Printf("[browser] preferences write failed: %v", err)
		return
	}
	if err := os.Rename(tmp, prefsPath); err != nil {
		os.Remove(tmp)
		log.Printf("[browser] preferences replace failed: %v", err)
		return
	}
	log.Printf("[browser] merged %d excluded external-protocol schemes into %s", len(managedExcludedSchemes), prefsPath)
}
