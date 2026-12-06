package remote

import "time"

// CreatedAtCopy returns the session creation time under the session lock.
func (s *SSHManagedSession) CreatedAtCopy() time.Time {
	if s == nil {
		return time.Time{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.CreatedAt
}
