package guiapp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
	"golang.org/x/crypto/ssh"
)

// localRelayHostKeysMu guards the SSH host keys pinned by lan_copy on this
// computer. The file holds ""host:port"": "SHA256:..." and is trust on
// first use: the first key seen for a host is saved, and a different key
// later is refused until the person removes that host's entry.
var localRelayHostKeysMu sync.Mutex

func localRelayHostKeysPath() string {
	return filepath.Join(maclawpath.DataDir(), "bot_local_access_hostkeys.json")
}

func loadLocalRelayHostKeysLocked() map[string]string {
	out := map[string]string{}
	raw, err := os.ReadFile(localRelayHostKeysPath())
	if err != nil {
		return out
	}
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return map[string]string{}
	}
	return out
}

// rememberLocalRelayHostKey pins the SSH host key of one lan_copy host.
func rememberLocalRelayHostKey(host string, key ssh.PublicKey) error {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" || key == nil {
		return fmt.Errorf("SSH 主机密钥无效")
	}
	got := ssh.FingerprintSHA256(key)
	localRelayHostKeysMu.Lock()
	defer localRelayHostKeysMu.Unlock()
	keys := loadLocalRelayHostKeysLocked()
	if prev := strings.TrimSpace(keys[host]); prev != "" {
		if strings.EqualFold(prev, got) {
			return nil
		}
		return fmt.Errorf("SSH 主机密钥与上次连接时不同（之前 %s，现在 %s）；如果确实更换了主机密钥，请删除 %s 中的 %s 后重试", prev, got, localRelayHostKeysPath(), host)
	}
	keys[host] = got
	raw, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return err
	}
	p := localRelayHostKeysPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
