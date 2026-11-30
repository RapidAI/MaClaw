package guiapp

import (
	"errors"
	"path/filepath"
	"time"

	"github.com/RapidAI/CodeClaw/guiapp/pinnedbanner"
)

// pinnedBannerAckDB is the local record of pinned-banner button presses.
// The field on App uses this interface so the struct file does not import
// the store package.
type pinnedBannerAckDB interface {
	Ack(path, id string, at time.Time) error
	List(path string) ([]pinnedbanner.Ack, error)
	Close()
}

// PinnedBannerAck is one button press returned to the floating banner.
type PinnedBannerAck = pinnedbanner.Ack

func (a *App) pinnedBannerAckPath() string {
	if a == nil {
		return ""
	}
	return filepath.Join(a.GetDataDir(), "pinned_banner_acks.db")
}

func (a *App) pinnedBannerAckStore() pinnedBannerAckDB {
	if a == nil {
		return nil
	}
	a.pinnedBannerAckOnce.Do(func() {
		a.pinnedBannerAcks = pinnedbanner.New()
	})
	return a.pinnedBannerAcks
}

func (a *App) closePinnedBannerAcks() {
	if a == nil || a.pinnedBannerAcks == nil {
		return
	}
	a.pinnedBannerAcks.Close()
}

// AckPinnedBanner records that the person pressed the action button of a
// pinned floating banner on this computer. A later press replaces the time.
func (a *App) AckPinnedBanner(id string) error {
	if a == nil {
		return errors.New("app is nil")
	}
	return a.pinnedBannerAckStore().Ack(a.pinnedBannerAckPath(), id, time.Now().UTC())
}

// GetPinnedBannerAcks returns every recorded button press. An empty list
// means nothing on this computer has been acknowledged.
func (a *App) GetPinnedBannerAcks() ([]PinnedBannerAck, error) {
	if a == nil {
		return []PinnedBannerAck{}, errors.New("app is nil")
	}
	return a.pinnedBannerAckStore().List(a.pinnedBannerAckPath())
}
