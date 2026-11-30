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
	Ack(path, id, periodKey string, at time.Time) (pinnedbanner.Ack, error)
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

// AckPinnedBanner records one press of a pinned banner's action button on
// this computer. periodKey is the local period the press belongs to. The
// same key increments the count. A new key starts again at one. The returned
// row is the count now stored.
func (a *App) AckPinnedBanner(id, periodKey string) (PinnedBannerAck, error) {
	if a == nil {
		return PinnedBannerAck{}, errors.New("app is nil")
	}
	return a.pinnedBannerAckStore().Ack(a.pinnedBannerAckPath(), id, periodKey, time.Now().UTC())
}

// GetPinnedBannerAcks returns every recorded button press. An empty list
// means nothing on this computer has been acknowledged.
func (a *App) GetPinnedBannerAcks() ([]PinnedBannerAck, error) {
	if a == nil {
		return []PinnedBannerAck{}, errors.New("app is nil")
	}
	return a.pinnedBannerAckStore().List(a.pinnedBannerAckPath())
}
