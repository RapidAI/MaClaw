package guiapp

import (
	"sync"
	"time"
)

// A cold companion-only launch has no main-window Hub websocket. BindDesktop
// keeps one connection per machine id, so the companion pulls its unread cache
// over HTTP until full main startup takes over websocket notifications.

const (
	fileCompanionNotificationWatchInterval    = 10 * time.Second
	fileCompanionNotificationWatchMaxInterval = 30 * time.Second
)

var fileCompanionNotificationWatch struct {
	mu      sync.Mutex
	stop    chan struct{}
	running bool
}

// startFileCompanionNotificationWatch begins the unread pull with adaptive
// backoff: starts at 10s when active, backs off to 30s on consecutive
// unchanged/304 responses, and snaps back to 10s as soon as a change lands.
// Calling it twice keeps the watcher that is already running.
func (a *App) startFileCompanionNotificationWatch() {
	if a == nil {
		return
	}
	fileCompanionNotificationWatch.mu.Lock()
	if fileCompanionNotificationWatch.running {
		fileCompanionNotificationWatch.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	fileCompanionNotificationWatch.stop = stop
	fileCompanionNotificationWatch.running = true
	fileCompanionNotificationWatch.mu.Unlock()

	go func() {
		logFileCompanion("notification watch started")
		// A share that arrived while this window was closed is waiting on the
		// first pull. Later pulls use adaptive backoff to cut idle HTTP load.
		changed := a.syncFileCompanionNotificationsChanged()
		interval := fileCompanionNotificationWatchInterval
		idleStreak := 0
		if !changed {
			idleStreak = 1
		}
		timer := time.NewTimer(interval)
		defer timer.Stop()
		for {
			select {
			case <-stop:
				return
			case <-timer.C:
				if a.syncFileCompanionNotificationsChanged() {
					idleStreak = 0
					interval = fileCompanionNotificationWatchInterval
				} else {
					idleStreak++
					if idleStreak >= 3 && interval < fileCompanionNotificationWatchMaxInterval {
						interval = fileCompanionNotificationWatchMaxInterval
					}
				}
				timer.Reset(interval)
			}
		}
	}()
}

// stopFileCompanionNotificationWatch ends the pull on process shutdown.
func (a *App) stopFileCompanionNotificationWatch() {
	fileCompanionNotificationWatch.mu.Lock()
	defer fileCompanionNotificationWatch.mu.Unlock()
	if !fileCompanionNotificationWatch.running {
		return
	}
	fileCompanionNotificationWatch.running = false
	if fileCompanionNotificationWatch.stop != nil {
		close(fileCompanionNotificationWatch.stop)
		fileCompanionNotificationWatch.stop = nil
	}
}

func fileCompanionNotificationWatchRunning() bool {
	fileCompanionNotificationWatch.mu.Lock()
	defer fileCompanionNotificationWatch.mu.Unlock()
	return fileCompanionNotificationWatch.running
}

// syncFileCompanionNotifications pulls the unread list into this process's
// cache and emits notification:sync. A failed pull leaves the cache as it is.
// Failures are not logged: a machine that has not linked a Hub identity would
// otherwise write a line every tick. The pull does not announce.
//
// The list is merged. A full replace, which is what the main window does once
// on reconnect, would run here every tick: a row the person just opened would
// become unread again when the Hub's unread response was already in flight,
// and a row they had read would leave the panel.
func (a *App) syncFileCompanionNotifications() {
	_ = a.syncFileCompanionNotificationsChanged()
}

func (a *App) syncFileCompanionNotificationsChanged() bool {
	if a == nil || a.notifCache == nil {
		return false
	}
	items, err := fileCompanionUnreadNotifications(a)
	if err != nil {
		return false
	}
	out, readGen, changed := a.notifCache.mergePulledUnread(items)
	if !changed {
		return false
	}
	// A click can land after the merge copy. If it did, send the cache from
	// that moment and its newer generation. A copy that lost the race keeps
	// the older generation, and the bell ignores it.
	payload, gen := a.notifCache.syncPayload(readGen, out)
	a.emitNotificationSync(payload, gen)
	return true
}

// mergePulledUnread folds a Hub unread list into the cache. Ids this process
// has marked read stay read. Read rows the Hub no longer returns stay in the
// cache, so the open panel keeps them the way the main window does between
// reconnects. Unread rows the Hub no longer returns are removed.
func (nc *notificationCache) mergePulledUnread(pulled []ClientNotification) (out []ClientNotification, readGen uint64, changed bool) {
	if nc == nil {
		return nil, 0, false
	}
	nc.mu.Lock()
	defer nc.mu.Unlock()
	merged := mergeCompanionNotificationPull(nc.items, cappedNotificationList(pulled), nc.readMark)
	readGen = nc.readGen
	if notificationListsEqual(nc.items, merged) {
		return nil, readGen, false
	}
	nc.items = append([]ClientNotification(nil), merged...)
	return append([]ClientNotification(nil), nc.items...), readGen, true
}

// syncPayload returns fallback when no mark landed after it was built.
// Otherwise it returns the cache and the generation of that mark.
func (nc *notificationCache) syncPayload(readGen uint64, fallback []ClientNotification) ([]ClientNotification, uint64) {
	if nc == nil {
		return fallback, readGen
	}
	nc.mu.Lock()
	defer nc.mu.Unlock()
	if nc.readGen == readGen {
		return fallback, readGen
	}
	return copyNotifications(nc.items), nc.readGen
}

// mergeCompanionNotificationPull places Hub rows that are not already cached
// at the front and keeps the previous order for everything else.
func mergeCompanionNotificationPull(local, pulled []ClientNotification, keepRead map[string]struct{}) []ClientNotification {
	pulledByID := make(map[string]ClientNotification, len(pulled))
	for _, item := range pulled {
		if item.ID == "" {
			continue
		}
		if _, ok := keepRead[item.ID]; ok {
			item.IsRead = true
		}
		pulledByID[item.ID] = item
	}
	localIDs := make(map[string]struct{}, len(local))
	for _, item := range local {
		if item.ID != "" {
			localIDs[item.ID] = struct{}{}
		}
	}
	out := make([]ClientNotification, 0, len(local)+len(pulled))
	seen := make(map[string]struct{}, len(local)+len(pulled))
	for _, item := range pulled {
		if item.ID == "" {
			continue
		}
		if _, exists := localIDs[item.ID]; exists {
			continue
		}
		if _, ok := seen[item.ID]; ok {
			continue
		}
		out = append(out, pulledByID[item.ID])
		seen[item.ID] = struct{}{}
	}
	for _, item := range local {
		if item.ID == "" {
			continue
		}
		if _, ok := seen[item.ID]; ok {
			continue
		}
		if pulledItem, ok := pulledByID[item.ID]; ok {
			out = append(out, pulledItem)
			seen[item.ID] = struct{}{}
			continue
		}
		if item.IsRead {
			out = append(out, item)
		}
	}
	return cappedNotificationList(out)
}
