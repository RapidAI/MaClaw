package desktopd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// specKey is the supervisor key of the desktop this spec names: the owner's
// user key, or the bot key for an isolated bot.
func specKey(spec Spec) (string, error) {
	if spec.BotID != "" {
		return desktop.BotKey(spec.TenantID, spec.UserID, spec.BotID)
	}
	return desktop.UserKey(spec.TenantID, spec.UserID)
}

// specDisplay is the X display a request acts on. For the owner's desktop it
// is the display the caller sent (MaClawSrv got it from its session). For a
// bot it is always derived here from that bot's key, so one bot can never
// reach another bot's or the owner's display by naming it.
func (s *Service) specDisplay(ctx context.Context, spec Spec, requested string) (string, error) {
	if spec.BotID == "" {
		return requested, nil
	}
	display, err := s.readBotDisplay(ctx, spec)
	if err != nil {
		// The model opens this display with action=open_screen. A click,
		// screenshot, or app does not start it on its own.
		return "", botScreenClosedErr()
	}
	return display, nil
}

// botScreenClosedErr is the stable 400. The code travels in the JSON body
// and in the sentence, so a caller can match BOT_SCREEN_CLOSED without
// depending on the surrounding words.
func botScreenClosedErr() error {
	return fmt.Errorf("%w: %s: this bot's desktop is not open yet", ErrInvalid, desktopbot.CodeBotScreenClosed)
}

// readBotDisplay is the display of a bot's screen, and only while that
// screen runs: a click, a screenshot or an app acts on the picture.
func (s *Service) readBotDisplay(ctx context.Context, spec Spec) (string, error) {
	display, running, err := s.botDisplay(ctx, spec)
	if err != nil {
		return "", err
	}
	if !running {
		// A recorded display whose screen is not running is not a display.
		// An older supervisor that omits the flag is left as it was.
		return "", fmt.Errorf("%w: bot screen is not running", ErrDocker)
	}
	return display, nil
}

// recordedBotDisplay is the display a bot's screen was on, running or not.
// The takeover and the view hold live on the bot's key, not on its picture,
// so a stopped screen must not keep the person from handing the desktop
// back: the takeover marker would survive and keep the bot yielding
// 「用户正在接管」 until the takeover ceiling (2026-12-05).
func (s *Service) recordedBotDisplay(ctx context.Context, spec Spec) (string, error) {
	display, _, err := s.botDisplay(ctx, spec)
	return display, err
}

// botDisplay reads the supervisor's record of one bot's display and whether
// that screen is running.
func (s *Service) botDisplay(ctx context.Context, spec Spec) (string, bool, error) {
	key, err := specKey(spec)
	if err != nil {
		return "", false, err
	}
	out, err := s.docker(ctx, "exec", containerName(spec.TenantID, spec.UserID), "python3", "/desktop_supervisor.py", "display", key)
	if err != nil {
		return "", false, err
	}
	line := statusLine(out)
	var raw map[string]json.RawMessage
	var status struct {
		Display string `json:"display"`
		Running bool   `json:"running"`
	}
	if line == "" || json.Unmarshal([]byte(line), &raw) != nil || json.Unmarshal([]byte(line), &status) != nil || !desktop.ValidDisplay(status.Display) || status.Display == desktop.DefaultDisplay {
		return "", false, fmt.Errorf("%w: desktop supervisor returned no bot display", ErrDocker)
	}
	running := true
	if v, ok := raw["running"]; ok {
		if json.Unmarshal(v, &running) != nil {
			running = true // an older supervisor that omits the flag is left as it was
		}
	}
	// A recorded display whose screen is not running is not a display.
	// An older supervisor that omits the flag is left as it was.
	if _, ok := raw["running"]; ok && !status.Running {
		return "", fmt.Errorf("%w: bot screen is not running", ErrDocker)
	}
	s.noteComputerScreen(spec, status.Display)
	return status.Display, running, nil
}

// How long a just-started container may take before its supervisor accepts
// "ensure". The ensure command itself blocks until the screen is up; this
// wait is only for docker exec failing while pid 1 is still coming up.
var (
	botScreenOpenWait = 8 * time.Second
	botScreenOpenGap  = 200 * time.Millisecond
)

// ensureBotScreen opens one bot's screen inside an already running container.
// Callers of the same bot share one flight, so three bots starting together
// open three screens and two callers of one bot open it once.
func (s *Service) ensureBotScreen(ctx context.Context, spec Spec) error {
	key, err := specKey(spec)
	if err != nil {
		return err
	}
	return s.flightErr("botscreen\x00"+key, ctx, func(ctx context.Context) error {
		name := containerName(spec.TenantID, spec.UserID)
		deadline := time.Now().Add(botScreenOpenWait)
		timer := time.NewTimer(botScreenOpenGap)
		defer timer.Stop()
		var last error
		for {
			// A bot that shares its owner's container needs a proxy of
			// its own: the URL is handed over with the screen, so that
			// browser leaves the machine by the bot's route.
			args := s.botEnsureArgs(name, key, spec)
			out, execErr := s.docker(ctx, args...)
			if execErr == nil {
				if _, parseErr := desktop.ParseEnsure(out); parseErr != nil {
					return parseErr
				}
				s.noteBotOwner(spec)
				log.Printf("[desktopd] bot screen ensured tenant=%s user=%s bot=%s", spec.TenantID, spec.UserID, spec.BotID)
				return nil
			}
			last = execErr
			if botScreenOpenWait <= 0 || time.Now().After(deadline) || ctx.Err() != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return last
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(botScreenOpenGap)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
		}
	})
}

// How long a just-started container may take before its supervisor accepts
// "ensure". The ensure command itself blocks until the screen is up; this
// wait is only for docker exec failing while pid 1 is still coming up.
var (
	botScreenOpenWait = 8 * time.Second
	botScreenOpenGap  = 200 * time.Millisecond
)

// ensureBotScreen opens one bot's screen inside an already running container.
// Callers of the same bot share one flight, so three bots starting together
// open three screens and two callers of one bot open it once.
func (s *Service) ensureBotScreen(ctx context.Context, spec Spec) error {
	key, err := specKey(spec)
	if err != nil {
		return err
	}
	return s.flightErr("botscreen\x00"+key, ctx, func(ctx context.Context) error {
		name := containerName(spec.TenantID, spec.UserID)
		deadline := time.Now().Add(botScreenOpenWait)
		timer := time.NewTimer(botScreenOpenGap)
		defer timer.Stop()
		var last error
		for {
			out, execErr := s.docker(ctx, "exec", name, "python3", "/desktop_supervisor.py", "ensure", key)
			if execErr == nil {
				if _, parseErr := desktop.ParseEnsure(out); parseErr != nil {
					return parseErr
				}
				s.noteBotOwner(spec)
				log.Printf("[desktopd] bot screen ensured tenant=%s user=%s bot=%s", spec.TenantID, spec.UserID, spec.BotID)
				return nil
			}
			last = execErr
			if botScreenOpenWait <= 0 || time.Now().After(deadline) || ctx.Err() != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return last
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(botScreenOpenGap)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
		}
	})
}

// stopOwnerOnlyWhileBotsBusy stops only the owner's own display when an
// isolated bot of this owner is working or has a person on it. docker stop
// would end that bot's task. It reports whether it handled the stop.
// botOwners are owners whose isolated bots opened a display since desktopd
// started. Only their stop asks the supervisor about busy bots; everyone
// else's stop is exactly as before.
func ownerID(spec Spec) string { return spec.TenantID + "\x00" + spec.UserID }

func (s *Service) noteBotOwner(spec Spec) { s.botOwners.Store(ownerID(spec), true) }

func (s *Service) stopOwnerOnlyWhileBotsBusy(ctx context.Context, name string, spec Spec) (bool, error) {
	if _, ok := s.botOwners.Load(ownerID(spec)); !ok {
		return false, nil
	}
	busy, err := s.busyBots(ctx, name)
	if err != nil {
		if missingObject(err) || strings.Contains(strings.ToLower(err.Error()), "is not running") {
			return false, nil
		}
		return false, err
	}
	if len(busy) == 0 {
		return false, nil
	}
	key, err := desktop.UserKey(spec.TenantID, spec.UserID)
	if err != nil {
		return false, err
	}
	writeCtx, cancel := loginWriteContext(ctx)
	defer cancel()
	if _, err := s.docker(writeCtx, "exec", name, "python3", "/desktop_supervisor.py", "stop", key); err != nil {
		return false, err
	}
	return true, nil
}

// withBotID lets every /v1/desktops/* request name an isolated bot with a
// bot_id field (JSON body) or query parameter. It is folded into user_id as
// the bot's desktop user, which normalize splits again. No bot_id is the
// owner's own desktop, exactly as before.
func withBotID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/v1/desktops") {
			next.ServeHTTP(w, r)
			return
		}
		if q := r.URL.Query(); strings.TrimSpace(q.Get("bot_id")) != "" {
			user, err := botDesktopUser(q.Get("user_id"), q.Get("bot_id"))
			if err != nil {
				writeErr(w, http.StatusBadRequest, desktopbot.MissingIdentityNextStep("bot"))
				return
			}
			q.Set("user_id", user)
			q.Del("bot_id")
			r.URL.RawQuery = q.Encode()
		}
		// An upload body is file bytes, not JSON; its bot rides in the query.
		if r.Method == http.MethodPost && r.Body != nil && r.URL.Path != "/v1/desktops/upload" {
			raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBotRewriteBody))
			if err != nil {
				writeErr(w, http.StatusBadRequest, "invalid desktop request")
				return
			}
			raw, err = rewriteBotBody(raw)
			if err != nil {
				writeErr(w, http.StatusBadRequest, desktopbot.MissingIdentityNextStep("bot"))
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
			r.ContentLength = int64(len(raw))
		}
		next.ServeHTTP(w, r)
	})
}

// maxBotRewriteBody matches the largest JSON body accepted by the file route.
const maxBotRewriteBody = 1 << 20

func rewriteBotBody(raw []byte) ([]byte, error) {
	if !bytes.Contains(raw, []byte(`"bot_id"`)) {
		return raw, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return raw, nil // the handler reports the bad body
	}
	var botID, userID string
	if v, ok := fields["bot_id"]; ok {
		if json.Unmarshal(v, &botID) != nil {
			return nil, fmt.Errorf("%w: %s", ErrInvalid, desktopbot.MissingIdentityNextStep("bot"))
		}
	}
	delete(fields, "bot_id")
	if strings.TrimSpace(botID) == "" {
		return json.Marshal(fields)
	}
	if v, ok := fields["user_id"]; ok {
		_ = json.Unmarshal(v, &userID)
	}
	user, err := botDesktopUser(userID, botID)
	if err != nil {
		return nil, err
	}
	encoded, _ := json.Marshal(user)
	fields["user_id"] = encoded
	return json.Marshal(fields)
}

func botDesktopUser(userID, botID string) (string, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return userID, nil
	}
	if !desktop.ValidBotID(botID) {
		return "", fmt.Errorf("%w: %s", ErrInvalid, desktopbot.MissingIdentityNextStep("bot"))
	}
	return desktop.BotDesktopUser(userID, botID), nil
}
