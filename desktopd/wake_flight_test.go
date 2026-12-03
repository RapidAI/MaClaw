package desktopd

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestFlightRemembersSuccessAfterCallerDeadline(t *testing.T) {
	svc := &Service{}
	key := "session\x00tenant\x00alice\x00bot\x00android_tablet"
	started := make(chan struct{})
	release := make(chan struct{})
	opens := 0
	want := Session{Container: "maclaw-redroid-bot", Display: "127.0.0.1:20001"}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := svc.flightSession(key, ctx, func(context.Context) (Session, error) {
			opens++
			close(started)
			<-release
			return want, nil
		})
		done <- err
	}()
	<-started
	cancel()
	close(release)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("first open err=%v, want caller cancel", err)
	}

	again, err := svc.flightSession(key, context.Background(), func(context.Context) (Session, error) {
		opens++
		t.Fatal("retry started another open")
		return Session{}, errors.New("booted again")
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.Container != want.Container || again.Display != want.Display {
		t.Fatalf("retry session %+v, want %+v", again, want)
	}
	if opens != 1 {
		t.Fatalf("opens=%d, a remembered success must not boot again", opens)
	}
}

func TestFlightDoesNotRememberAFailedWake(t *testing.T) {
	svc := &Service{}
	key := "session\x00tenant\x00alice\x00bot\x00android_phone"
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	release := make(chan struct{})
	opens := 0
	done := make(chan error, 1)
	go func() {
		_, err := svc.flightSession(key, ctx, func(context.Context) (Session, error) {
			opens++
			close(started)
			<-release
			return Session{}, errors.New("adb not ready")
		})
		done <- err
	}()
	<-started
	cancel()
	close(release)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("first open err=%v", err)
	}

	_, err := svc.flightSession(key, context.Background(), func(context.Context) (Session, error) {
		opens++
		return Session{Container: "retried"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if opens != 2 {
		t.Fatalf("opens=%d, a failed wake must be tried again", opens)
	}
}

func TestFlightDropsRememberedSuccessAfterTTL(t *testing.T) {
	svc := &Service{}
	key := "session\x00tenant\x00alice\x00bot\x00android_tablet"
	kept := &flightCall{
		done:     make(chan struct{}),
		session:  Session{Container: "stale"},
		reusable: true,
		readyAt:  time.Now().Add(-flightResultTTL - time.Second),
		cancel:   func() {},
	}
	close(kept.done)
	svc.flights = map[string]*flightCall{key: kept}

	opens := 0
	got, err := svc.flightSession(key, context.Background(), func(context.Context) (Session, error) {
		opens++
		return Session{Container: "fresh"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if opens != 1 || got.Container != "fresh" {
		t.Fatalf("opens=%d session=%+v, an expired result must not be reused", opens, got)
	}
}
