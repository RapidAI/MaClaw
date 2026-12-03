package desktopd

import (
	"context"
	"sync"
	"time"
)

// flightResultTTL is how long a finished wake stays reusable after every
// caller has left. A first open often outlives the caller's deadline; the
// retry must take the session that already came up instead of starting boot
// again. A failure is not kept: the next open has to try again.
const flightResultTTL = 2 * time.Minute

// A wake flight is one in-progress Ensure or OpenSession. Another call for
// the same key waits and takes that result. It does not start a second
// docker start or a second Restore. The key is taken before the user lock,
// which the leader holds for the whole wake.
//
// The flight ends when the leader returns or panics, and the next call for
// that key starts again. Callers are counted under the same lock that
// publishes the flight, so a caller that has already joined cannot be missed.
// The docker context stays alive until every joined caller has cancelled or
// returned. One request disconnecting does not abort a wake that another
// caller still needs. A caller that arrives after the wake has been abandoned
// waits for that attempt to finish, then starts the wake again.

type flightCall struct {
	done      chan struct{}
	err       error
	session   Session
	waiting   int
	missed    int
	recovered any
	live      int
	doomed    bool
	finished  bool

	ctx    context.Context
	cancel context.CancelFunc

	// reusable is set when the wake succeeded and every caller had already
	// left. The next open for this key takes session instead of starting again.
	reusable bool
	readyAt  time.Time
}

func ensureFlightKey(spec Spec) string {
	return "ensure\x00" + spec.TenantID + "\x00" + spec.UserID
}

func sessionFlightKey(spec Spec) string {
	// DesktopType keeps a tablet/phone open from joining a Linux screen
	// flight of the same bot id. Empty stays the historical Linux key.
	return "session\x00" + spec.TenantID + "\x00" + spec.UserID + "\x00" + spec.BotID + "\x00" + spec.DesktopType
}

func (s *Service) flightWaiting(key string) int {
	if s == nil {
		return 0
	}
	s.flightMu.Lock()
	defer s.flightMu.Unlock()
	call := s.flights[key]
	if call == nil {
		return 0
	}
	return call.waiting
}

func (s *Service) beginFlight(key string) (call *flightCall, leader, missed bool) {
	s.flightMu.Lock()
	defer s.flightMu.Unlock()
	if s.flights == nil {
		s.flights = map[string]*flightCall{}
	}
	if existing := s.flights[key]; existing != nil {
		if existing.reusable {
			if time.Since(existing.readyAt) > flightResultTTL {
				delete(s.flights, key)
			} else {
				existing.missed++
				return existing, false, true
			}
		} else if existing.doomed {
			existing.missed++
			return existing, false, true
		} else {
			existing.waiting++
			existing.live++
			return existing, false, false
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	call = &flightCall{done: make(chan struct{}), ctx: ctx, cancel: cancel, live: 1}
	s.flights[key] = call
	return call, true, false
}

func (s *Service) finishFlight(key string, call *flightCall) {
	s.flightMu.Lock()
	// A remembered success is a different entry under the same key. Deleting
	// by key would drop it and the next open would boot again.
	if current := s.flights[key]; current == call {
		delete(s.flights, key)
	}
	s.flightMu.Unlock()
	close(call.done)
	call.cancel()
}

func (s *Service) releaseFlight(call *flightCall) {
	s.flightMu.Lock()
	call.live--
	// Releasing the count after the wake has already returned is the normal
	// exit. That must not mark the flight abandoned, or a caller that arrives
	// in this window would run the wake a second time.
	abort := call.live == 0 && !call.finished
	if abort {
		call.doomed = true
	}
	s.flightMu.Unlock()
	if abort {
		call.cancel()
	}
}

func (s *Service) completeFlight(call *flightCall) {
	s.flightMu.Lock()
	call.finished = true
	s.flightMu.Unlock()
}

func (s *Service) flightMissed(key string) int {
	if s == nil {
		return 0
	}
	s.flightMu.Lock()
	defer s.flightMu.Unlock()
	call := s.flights[key]
	if call == nil {
		return 0
	}
	return call.missed
}

// watchCaller drops this caller's count when its context ends. The count
// itself was taken in beginFlight, before that call returned.
func (s *Service) watchCaller(call *flightCall, ctx context.Context) (leave func()) {
	var once sync.Once
	leave = func() {
		once.Do(func() { s.releaseFlight(call) })
	}
	if ctx.Err() != nil {
		leave()
		return leave
	}
	if ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				leave()
			case <-call.done:
			}
		}()
	}
	return leave
}

func (s *Service) flightSession(key string, ctx context.Context, fn func(context.Context) (Session, error)) (Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		call, leader, missed := s.beginFlight(key)
		if missed {
			if call.reusable {
				return call.session, nil
			}
			select {
			case <-call.done:
			case <-ctx.Done():
				return Session{}, ctx.Err()
			}
			if err := ctx.Err(); err != nil {
				return Session{}, err
			}
			continue
		}
		leave := s.watchCaller(call, ctx)
		if !leader {
			select {
			case <-call.done:
				leave()
				if call.recovered != nil {
					panic(call.recovered)
				}
				return call.session, call.err
			case <-ctx.Done():
				leave()
				return Session{}, ctx.Err()
			}
		}
		return s.leadFlight(key, call, ctx, leave, fn)
	}
}

func (s *Service) leadFlight(key string, call *flightCall, ctx context.Context, leave func(), fn func(context.Context) (Session, error)) (Session, error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			call.recovered = recovered
			s.finishFlight(key, call)
			panic(recovered)
		}
		s.finishFlight(key, call)
	}()
	defer leave()
	call.session, call.err = fn(call.ctx)
	s.completeFlight(call)
	// This caller's request is already done. A waiter still joined to this
	// flight takes the result when done closes. Remembering replaces that
	// entry and closes done early, so a success is kept only when nobody is
	// left. The retry after a deadline then takes the session instead of
	// booting again. A failure is not remembered.
	if ctx.Err() != nil && call.err == nil && !s.flightHasWaiter(call) {
		s.rememberFlightResult(key, call)
		return Session{}, ctx.Err()
	}
	if ctx.Err() != nil {
		return Session{}, ctx.Err()
	}
	return call.session, call.err
}

// flightHasWaiter reports whether another caller is still joined. The count
// includes the leader until leave runs, so more than one means a waiter.
func (s *Service) flightHasWaiter(call *flightCall) bool {
	if s == nil || call == nil {
		return false
	}
	s.flightMu.Lock()
	defer s.flightMu.Unlock()
	return call.live > 1
}

// rememberFlightResult keeps a successful wake after its caller has gone.
// It replaces the in-progress entry before finishFlight runs. finishFlight
// only deletes the entry it led, so this result stays until flightResultTTL.
func (s *Service) rememberFlightResult(key string, call *flightCall) {
	if s == nil || call == nil || call.err != nil {
		return
	}
	kept := &flightCall{
		done:     call.done,
		session:  call.session,
		reusable: true,
		readyAt:  time.Now(),
		ctx:      call.ctx,
		cancel:   func() {},
	}
	s.flightMu.Lock()
	defer s.flightMu.Unlock()
	if s.flights == nil {
		s.flights = map[string]*flightCall{}
	}
	if current := s.flights[key]; current != nil && current != call && !current.reusable {
		return
	}
	s.flights[key] = kept
}

func (s *Service) flightErr(key string, ctx context.Context, fn func(context.Context) error) error {
	_, err := s.flightSession(key, ctx, func(ctx context.Context) (Session, error) {
		return Session{}, fn(ctx)
	})
	return err
}
