package guiapp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
)

// LocalRelayCredential is one SSH login saved on this computer for lan_copy.
// The secret stays in the local data folder (0600); only the name ever
// crosses Hub when a bot references it.
type LocalRelayCredential struct {
	Name          string `json:"name"`
	User          string `json:"user"`
	Password      string `json:"password,omitempty"`
	PrivateKey    string `json:"private_key,omitempty"`
	KeyPassphrase string `json:"key_passphrase,omitempty"`
	UpdatedAt     string `json:"updated_at,omitempty"`
}

// LocalRelayCredentialView is the safe summary shown in the settings dialog:
// names and user only, never a password or private key.
type LocalRelayCredentialView struct {
	Name          string `json:"name"`
	User          string `json:"user"`
	HasPassword   bool   `json:"has_password,omitempty"`
	HasPrivateKey bool   `json:"has_private_key,omitempty"`
	UpdatedAt     string `json:"updated_at,omitempty"`
}

var localRelayCredentialMu sync.Mutex

func localRelayCredentialsPath() string {
	return filepath.Join(maclawpath.DataDir(), "bot_local_access_credentials.json")
}

func readLocalRelayCredentialsLocked() []LocalRelayCredential {
	raw, err := os.ReadFile(localRelayCredentialsPath())
	if err != nil {
		return nil
	}
	var out []LocalRelayCredential
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func writeLocalRelayCredentialsLocked(items []LocalRelayCredential) error {
	raw, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return err
	}
	p := localRelayCredentialsPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// saveLocalRelayCredential stores or replaces one named SSH login.
func saveLocalRelayCredential(name, user, password, privateKey, keyPassphrase string) error {
	name = strings.TrimSpace(name)
	user = strings.TrimSpace(user)
	if name == "" {
		return fmt.Errorf("凭据名称不能为空")
	}
	if user == "" {
		return fmt.Errorf("SSH 用户名不能为空")
	}
	if password == "" && strings.TrimSpace(privateKey) == "" {
		return fmt.Errorf("SSH 密码或私钥至少填写一个")
	}
	item := LocalRelayCredential{
		Name: name, User: user, Password: password, PrivateKey: privateKey,
		KeyPassphrase: keyPassphrase, UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	localRelayCredentialMu.Lock()
	defer localRelayCredentialMu.Unlock()
	items := readLocalRelayCredentialsLocked()
	replaced := false
	for i := range items {
		if strings.EqualFold(strings.TrimSpace(items[i].Name), name) {
			items[i] = item
			replaced = true
			break
		}
	}
	if !replaced {
		items = append(items, item)
	}
	return writeLocalRelayCredentialsLocked(items)
}

func deleteLocalRelayCredential(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("凭据名称不能为空")
	}
	localRelayCredentialMu.Lock()
	defer localRelayCredentialMu.Unlock()
	items := readLocalRelayCredentialsLocked()
	out := items[:0]
	changed := false
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item.Name), name) {
			changed = true
			continue
		}
		out = append(out, item)
	}
	if !changed {
		return nil
	}
	return writeLocalRelayCredentialsLocked(out)
}

// resolveLocalRelayCredential turns a credential name from a lan_copy request
// into the SSH login kept on this computer.
func resolveLocalRelayCredential(name string) (localrelay.SSHCredential, error) {
	name = strings.TrimSpace(name)
	localRelayCredentialMu.Lock()
	defer localRelayCredentialMu.Unlock()
	for _, item := range readLocalRelayCredentialsLocked() {
		if strings.EqualFold(strings.TrimSpace(item.Name), name) {
			return localrelay.SSHCredential{
				User: item.User, Password: item.Password, PrivateKey: item.PrivateKey, KeyPassphrase: item.KeyPassphrase,
			}, nil
		}
	}
	return localrelay.SSHCredential{}, &localrelay.Err{
		Code:    localrelay.CodeInvalid,
		Message: "no saved SSH credential named " + name + " on this computer",
	}
}

// listLocalRelayCredentialViews lists saved credential names without secrets.
func listLocalRelayCredentialViews() []LocalRelayCredentialView {
	localRelayCredentialMu.Lock()
	items := append([]LocalRelayCredential(nil), readLocalRelayCredentialsLocked()...)
	localRelayCredentialMu.Unlock()
	out := make([]LocalRelayCredentialView, 0, len(items))
	for _, item := range items {
		out = append(out, LocalRelayCredentialView{
			Name: item.Name, User: item.User,
			HasPassword: item.Password != "", HasPrivateKey: strings.TrimSpace(item.PrivateKey) != "",
			UpdatedAt: item.UpdatedAt,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// SaveBotLocalAccessCredential stores one SSH login for lan_copy and returns
// the refreshed local-access state (names only).
func (a *App) SaveBotLocalAccessCredential(name, user, password, privateKey, keyPassphrase string) (*BotLocalAccessState, error) {
	if err := saveLocalRelayCredential(name, user, password, privateKey, keyPassphrase); err != nil {
		return nil, err
	}
	return localRelaySnapshot(loadLocalRelaySettings()), nil
}

// DeleteBotLocalAccessCredential removes one saved SSH login.
func (a *App) DeleteBotLocalAccessCredential(name string) (*BotLocalAccessState, error) {
	if err := deleteLocalRelayCredential(name); err != nil {
		return nil, err
	}
	return localRelaySnapshot(loadLocalRelaySettings()), nil
}
