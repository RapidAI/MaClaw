package remotecontrol

import (
	"context"
	"strings"
)

// ActiveGrantForController returns the active grant identified by grantID only
// when it belongs to the specified controller user and machine.
func (s *Service) ActiveGrantForController(ctx context.Context, userID, machineID, grantID string) (Grant, error) {
	grant, err := s.load(ctx, strings.TrimSpace(grantID))
	if err != nil {
		return Grant{}, ErrNotFound
	}
	if grant.Status != StatusActive {
		return Grant{}, ErrNotFound
	}
	if strings.TrimSpace(grant.ControllerUserID) != strings.TrimSpace(userID) {
		return Grant{}, ErrDenied
	}
	if strings.TrimSpace(grant.ControllerMachineID) != strings.TrimSpace(machineID) {
		return Grant{}, ErrDenied
	}
	return grant, nil
}
