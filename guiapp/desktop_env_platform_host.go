package guiapp

import (
	"context"
	"errors"
	"strings"
)

// refusingHost never invents a second interactive console. It is the fallback
// when the OS session API is missing, so occupancy stays on the one seat.
type refusingHost struct {
	reason string
}

func (h refusingHost) List(context.Context) ([]osSession, error) {
	return nil, nil
}

func (h refusingHost) Launch(context.Context, string) (osSession, error) {
	reason := strings.TrimSpace(h.reason)
	if reason == "" {
		reason = "this host cannot launch a separate interactive session"
	}
	return osSession{}, errors.New(reason)
}

func (h refusingHost) Attach(context.Context, osSession) error { return nil }

func (h refusingHost) CanLaunchSeparateUsers() bool { return false }

func platformSessionHost() osSessionHost {
	return newPlatformSessionHost()
}
