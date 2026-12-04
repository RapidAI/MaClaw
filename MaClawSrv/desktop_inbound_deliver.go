package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path"
	"strconv"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// A file the person attached to this message is listed at the end as
// [素材] plus "- ~/素材/…" lines (the GUI contract in withMaterials).
// That file is already on their message. action=deliver attaches it again,
// and a large one is said as its own message ("文件：…"), which the GUI
// draws as an 产出物 card. Bot 6 (2026-12-05) copied such a video onto a
// Mac mini desktop and then delivered the same upload back.
//
// The list is the identity. Wording is not: "send it to the mac mini" still
// names a placement, and a chat-ask scan of that sentence used to let the
// echo through. The download name is only a label: when a path is present,
// the path's base name is the file. Bytes close the remaining hole, a copy
// saved under a new name. The bytes are read once at the start of the turn,
// so a later move or overwrite of ~/素材 does not erase the original. Size
// is compared first; a hash is read only when the sizes match. A line that
// does not resolve to a file under ~/素材 is not an identity. A missing
// channel leaves a renamed copy deliverable, and leaves the stored name as
// the fallback so the original video is not sent back.

const desktopInboundDeliverHint = "Files listed under [素材] in the person's message are files they already attached to this chat. They are inputs, not new artifacts. Do not action=deliver those files back, including a copy saved under another name or a copy placed on another machine; confirm the destination path. action=deliver is for a file this run made. "

const desktopMaterialHead = "[素材]\n"

// desktopTurnMaterialPaths reads the attached-file list from this turn.
// A later wrapper may append text after the list (a resumed goal does);
// the path lines still name the inputs. A block that does not start with
// a ~/素材/ path is not the list.
func desktopTurnMaterialPaths(request string) []string {
	request = strings.ReplaceAll(request, "\r\n", "\n")
	at := strings.LastIndex(request, desktopMaterialHead)
	if at < 0 || (at > 0 && request[at-1] != '\n') {
		return nil
	}
	var paths []string
	for _, line := range strings.Split(request[at+len(desktopMaterialHead):], "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "- ~/素材/") {
			break
		}
		p := strings.TrimSpace(strings.TrimPrefix(line, "- "))
		if p == "" {
			break
		}
		paths = append(paths, p)
	}
	return paths
}

func desktopMaterialBase(name string) string {
	name = strings.TrimSpace(name)
	name = strings.Trim(name, `"'`)
	name = strings.ReplaceAll(name, `\`, "/")
	base := path.Base(name)
	if base == "" || base == "." || base == "/" || base == "~" {
		return ""
	}
	return base
}

// desktopMaterialContainerPath resolves one [素材] entry and keeps it under
// the materials root. path.Clean would otherwise let "~/素材/../../…" leave
// that root, and this comparison must not stat an arbitrary container path.
func desktopMaterialContainerPath(raw string) (string, error) {
	resolved, err := desktop.ContainerPath(raw)
	if err != nil {
		return "", err
	}
	root := desktop.MaterialsRoot
	if resolved != root && !strings.HasPrefix(resolved, root+"/") {
		return "", errDesktopMaterialPath
	}
	if resolved == root || strings.HasSuffix(strings.TrimSpace(raw), "/") {
		return "", errDesktopMaterialPath
	}
	return resolved, nil
}

var errDesktopMaterialPath = errors.New("not a material file")

// desktopIsTurnMaterial reports that this deliver names a file the message
// already attached. A path is the file; its download name is a label and
// does not count. With no path, the name is the only identity. The stored
// base name is only a fallback for when the bytes could not be measured:
// a file that keeps the name but has different bytes is new work.
func desktopIsTurnMaterial(request, name, filePath string) bool {
	materials := desktopTurnMaterialPaths(request)
	if len(materials) == 0 {
		return false
	}
	target := strings.TrimSpace(filePath)
	if target == "" {
		target = name
	}
	base := desktopMaterialBase(target)
	if base == "" {
		return false
	}
	for _, material := range materials {
		if _, err := desktopMaterialContainerPath(material); err != nil {
			continue
		}
		if desktopMaterialBase(material) == base {
			return true
		}
	}
	return false
}

// desktopSkipInboundEcho reports that deliver must not attach this file.
// A turn with no [素材] list is left alone: an older file the person asked
// to receive is not this message's attachment.
func desktopSkipInboundEcho(ctx context.Context, name, filePath string) (string, bool) {
	request := strings.TrimSpace(desktopTurnRequest(ctx))
	if request == "" || !desktopIsTurnMaterial(request, name, filePath) {
		return "", false
	}
	shown := desktopMaterialBase(filePath)
	if shown == "" {
		shown = desktopMaterialBase(name)
	}
	return desktopInboundNotAttached(shown), true
}

func desktopInboundNotAttached(shown string) string {
	return "NOT ATTACHED: " + shown + " is a file the person already attached to this message. It was not sent back into this chat, and it is not an artifact. Do not call deliver on it again, including under another name, and do not tell the person you sent them another copy. If you placed it on another machine, confirm that path, size, and check in the reply. A file this run newly made is still delivered with action=deliver."
}

// desktopSkipInboundDeliver decides whether this deliver repeats an
// attachment. Matching bytes are the authority. A measured size or hash
// difference delivers the file even when the stored name was reused. The
// name is used only when the desktop could not be measured, so a failed
// stat does not put the original video back into the chat.
func desktopSkipInboundDeliver(ctx context.Context, scope agentruntime.Scope, name, filePath string, raw []byte, haveRaw bool) (string, bool) {
	if text, skip := desktopSkipInboundBytes(ctx, scope, filePath, raw, haveRaw); skip {
		return text, true
	}
	if desktopInboundMeasuredDifferent(ctx, scope, name, filePath, raw, haveRaw) {
		return "", false
	}
	return desktopSkipInboundEcho(ctx, name, filePath)
}

// desktopInboundMeasuredDifferent reports that the file was compared with
// the same-named attachment and the bytes are not those bytes. The
// attachment path itself counts only against the snapshot from the start
// of the turn: an in-place overwrite is new work, and the current bytes
// are not compared with themselves. A missing size or hash is not a
// difference. A list line that is not a file under ~/素材 is ignored.
func desktopInboundMeasuredDifferent(ctx context.Context, scope agentruntime.Scope, name, filePath string, raw []byte, haveRaw bool) bool {
	base := desktopInboundIdentityBase(name, filePath)
	if base == "" {
		return false
	}
	candidateResolved := ""
	if strings.TrimSpace(filePath) != "" {
		if resolved, err := desktop.ContainerPath(filePath); err == nil {
			candidateResolved = resolved
		}
	}
	var matches []string
	for _, material := range desktopTurnMaterialPaths(desktopTurnRequest(ctx)) {
		if desktopMaterialBase(material) != base {
			continue
		}
		resolved, err := desktopMaterialContainerPath(material)
		if err != nil {
			continue
		}
		if candidateResolved != "" && resolved == candidateResolved {
			if desktopSamePathVerdict(ctx, scope, resolved, raw, haveRaw) == desktopSamePathRewritten {
				return true
			}
			continue
		}
		matches = append(matches, resolved)
	}
	if len(matches) == 0 {
		return false
	}
	var size int64
	var sizeOK bool
	if haveRaw {
		size = int64(len(raw))
		sizeOK = true
	} else if candidateResolved != "" {
		size, sizeOK = desktopCachedFileSize(ctx, scope, candidateResolved)
	}
	if !sizeOK {
		return false
	}
	var rawHash string
	var rawHashed bool
	for _, resolved := range matches {
		msize, ok := desktopMaterialSize(ctx, scope, resolved)
		if !ok {
			return false
		}
		if msize != size {
			continue
		}
		mhash, ok := desktopMaterialHash(ctx, scope, resolved)
		if !ok || mhash == "" {
			return false
		}
		var chash string
		var cok bool
		if haveRaw {
			if !rawHashed {
				sum := sha256.Sum256(raw)
				rawHash = hex.EncodeToString(sum[:])
				rawHashed = true
			}
			chash, cok = rawHash, true
		} else {
			chash, cok = desktopCachedFileHash(ctx, scope, candidateResolved)
		}
		if !cok || chash == "" || chash == mhash {
			return false
		}
	}
	return true
}

func desktopInboundIdentityBase(name, filePath string) string {
	target := strings.TrimSpace(filePath)
	if target == "" {
		target = name
	}
	return desktopMaterialBase(target)
}

// desktopSkipInboundBytes reports that raw, or the file at candidate, is
// byte-for-byte a material listed on this turn. The candidate path is
// measured only after the list resolves to a real material file. Hashing
// waits until a size matches, so a small new file does not read a video.
// haveRaw distinguishes bytes already in hand (including empty) from a
// path that still has to be measured.
func desktopSkipInboundBytes(ctx context.Context, scope agentruntime.Scope, candidate string, raw []byte, haveRaw bool) (string, bool) {
	materials := desktopTurnMaterialPaths(desktopTurnRequest(ctx))
	if len(materials) == 0 {
		return "", false
	}
	candidateResolved := ""
	if strings.TrimSpace(candidate) != "" {
		if resolved, err := desktop.ContainerPath(candidate); err == nil {
			candidateResolved = resolved
		}
	}
	type materialFile struct {
		shown    string
		resolved string
	}
	var targets []materialFile
	for _, material := range materials {
		resolved, err := desktopMaterialContainerPath(material)
		if err != nil {
			continue
		}
		if candidateResolved != "" && resolved == candidateResolved {
			switch desktopSamePathVerdict(ctx, scope, resolved, raw, haveRaw) {
			case desktopSamePathOriginal:
				return desktopInboundNotAttached(desktopMaterialBase(material)), true
			default:
				// Rewritten in place is new work. Without a snapshot the
				// current bytes have nothing older to differ from, and the
				// stored name remains the fallback.
				continue
			}
		}
		targets = append(targets, materialFile{shown: desktopMaterialBase(material), resolved: resolved})
	}
	if len(targets) == 0 {
		return "", false
	}
	var size int64
	var sizeOK bool
	if haveRaw {
		size = int64(len(raw))
		sizeOK = true
	} else if candidateResolved != "" {
		size, sizeOK = desktopCachedFileSize(ctx, scope, candidateResolved)
	}
	if !sizeOK {
		return "", false
	}
	var rawHash string
	var rawHashed bool
	for _, target := range targets {
		msize, ok := desktopMaterialSize(ctx, scope, target.resolved)
		if !ok || msize != size {
			continue
		}
		mhash, ok := desktopMaterialHash(ctx, scope, target.resolved)
		if !ok || mhash == "" {
			continue
		}
		var chash string
		var cok bool
		if haveRaw {
			if !rawHashed {
				sum := sha256.Sum256(raw)
				rawHash = hex.EncodeToString(sum[:])
				rawHashed = true
			}
			chash, cok = rawHash, true
		} else if candidateResolved != "" {
			chash, cok = desktopCachedFileHash(ctx, scope, candidateResolved)
		}
		if cok && chash != "" && chash == mhash {
			shown := target.shown
			if shown == "" {
				shown = desktopMaterialBase(candidateResolved)
			}
			return desktopInboundNotAttached(shown), true
		}
	}
	return "", false
}

func desktopTurnRequest(ctx context.Context) string {
	slot := desktopShotSlotFrom(ctx)
	if slot == nil {
		return ""
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	return slot.request
}

// desktopMeasuredFile is one container file this turn already measured
// while deciding whether a deliver repeats an attachment.
type desktopMeasuredFile struct {
	size       int64
	hash       string
	sizeOK     bool
	hashOK     bool
	failed     bool
	hashFailed bool
}

// desktopFileSizeFn and desktopFileHashFn measure a container file.
// Tests replace them. The live pair no-ops unless this process can run a
// command on the desktop, and a failed measure stays failed for the turn.
var (
	desktopFileSizeFn = desktopFileSizeLive
	desktopFileHashFn = desktopFileHashLive
)

// desktopMaterialProbeReady reports that a size or hash can be read.
// Tests have no container. A cloud desktop with no client has nowhere to
// look. Either case leaves the deliver alone instead of calling bash.
func desktopMaterialProbeReady(ctx context.Context) bool {
	if desktopRemoteBash != nil {
		return true
	}
	// A test has no container. Measuring would run bash on the host.
	if testing.Testing() {
		return false
	}
	return desktopMaterialChannelReady(ctx)
}

// desktopMaterialChannelReady reports that production can run a command on
// the desktop. A cloud bot with no hub client cannot, and must not fall
// through to the local docker path.
func desktopMaterialChannelReady(ctx context.Context) bool {
	if desktopHubClientFromEnv() != nil {
		return true
	}
	if refuseLocalDesktop(ctx) != nil {
		return false
	}
	return true
}

func desktopFileSizeLive(ctx context.Context, scope agentruntime.Scope, resolved string) (int64, bool) {
	if !desktopMaterialProbeReady(ctx) {
		return 0, false
	}
	// The command is fixed. desktopContainerBash would refuse this bot's own
	// material folder when the folder name is the display name rather than
	// the bot id, and the check would then fail open for every renamed copy.
	text, err := desktopRunContainerBash(ctx, scope, "stat -c %s -- "+bashSingleQuote(resolved))
	if err != nil {
		return 0, false
	}
	return parseStatSize(text)
}

func desktopFileHashLive(ctx context.Context, scope agentruntime.Scope, resolved string) (string, bool) {
	if !desktopMaterialProbeReady(ctx) {
		return "", false
	}
	text, err := desktopRunContainerBash(ctx, scope, "sha256sum -- "+bashSingleQuote(resolved))
	if err != nil {
		return "", false
	}
	return parseSHA256(text)
}

func parseStatSize(text string) (int64, bool) {
	for _, field := range strings.Fields(text) {
		n, err := strconv.ParseInt(field, 10, 64)
		if err == nil && n >= 0 {
			return n, true
		}
	}
	return 0, false
}

func parseSHA256(text string) (string, bool) {
	for _, field := range strings.Fields(text) {
		if desktopSHA256Hex(field) {
			return strings.ToLower(field), true
		}
	}
	return "", false
}

func desktopSHA256Hex(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
		case c >= 'a' && c <= 'f':
		case c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}

func desktopCachedFileSize(ctx context.Context, scope agentruntime.Scope, resolved string) (int64, bool) {
	if slot := desktopShotSlotFrom(ctx); slot != nil {
		slot.mu.Lock()
		rec, ok := slot.measures[resolved]
		slot.mu.Unlock()
		if ok && rec.failed {
			return 0, false
		}
		if ok && rec.sizeOK {
			return rec.size, true
		}
	}
	size, ok := desktopFileSizeFn(ctx, scope, resolved)
	desktopRememberMeasure(ctx, resolved, desktopMeasuredFile{size: size, sizeOK: ok, failed: !ok})
	return size, ok
}

func desktopCachedFileHash(ctx context.Context, scope agentruntime.Scope, resolved string) (string, bool) {
	if slot := desktopShotSlotFrom(ctx); slot != nil {
		slot.mu.Lock()
		rec, ok := slot.measures[resolved]
		slot.mu.Unlock()
		if ok && (rec.failed || rec.hashFailed) {
			return "", false
		}
		if ok && rec.hashOK {
			return rec.hash, rec.hash != ""
		}
	}
	hash, ok := desktopFileHashFn(ctx, scope, resolved)
	desktopRememberMeasure(ctx, resolved, desktopMeasuredFile{hash: hash, hashOK: ok && hash != "", hashFailed: !ok || hash == ""})
	return hash, ok && hash != ""
}

func desktopRememberMeasure(ctx context.Context, resolved string, rec desktopMeasuredFile) {
	slot := desktopShotSlotFrom(ctx)
	if slot == nil || resolved == "" {
		return
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.measures == nil {
		slot.measures = map[string]desktopMeasuredFile{}
	}
	prev := slot.measures[resolved]
	if rec.sizeOK {
		prev.size = rec.size
		prev.sizeOK = true
		prev.failed = false
	}
	if rec.hashOK {
		prev.hash = rec.hash
		prev.hashOK = true
		prev.hashFailed = false
	}
	if rec.hashFailed && !prev.hashOK {
		prev.hashFailed = true
	}
	if rec.failed && !prev.sizeOK {
		prev.failed = true
	}
	slot.measures[resolved] = prev
}

// A same-path deliver is compared with the turn-start snapshot, never with
// the bytes sitting there now. No snapshot keeps the old behavior: the
// stored name is the fallback, and the path is not measured against itself.
const (
	desktopSamePathUnknown = iota
	desktopSamePathOriginal
	desktopSamePathRewritten
)

// desktopMaterialOriginHashMax is the largest attachment hashed when the
// turn starts. The incident video is well under it. A larger file keeps
// its size only: a different size is still a new file, and hashing
// multi-gigabyte media would stall the turn.
const desktopMaterialOriginHashMax int64 = 32 << 20

func desktopSamePathVerdict(ctx context.Context, scope agentruntime.Scope, resolved string, raw []byte, haveRaw bool) int {
	origin, ok := desktopOriginRecord(ctx, resolved)
	if !ok || !origin.sizeOK {
		return desktopSamePathUnknown
	}
	var size int64
	var sizeOK bool
	if haveRaw {
		size = int64(len(raw))
		sizeOK = true
	} else {
		size, sizeOK = desktopCachedFileSize(ctx, scope, resolved)
	}
	if !sizeOK {
		return desktopSamePathUnknown
	}
	if size != origin.size {
		return desktopSamePathRewritten
	}
	if !origin.hashOK || origin.hash == "" {
		return desktopSamePathUnknown
	}
	var hash string
	var hashOK bool
	if haveRaw {
		sum := sha256.Sum256(raw)
		hash = hex.EncodeToString(sum[:])
		hashOK = true
	} else {
		hash, hashOK = desktopCachedFileHash(ctx, scope, resolved)
	}
	if !hashOK || hash == "" {
		return desktopSamePathUnknown
	}
	if hash == origin.hash {
		return desktopSamePathOriginal
	}
	return desktopSamePathRewritten
}

func desktopOriginRecord(ctx context.Context, resolved string) (desktopMeasuredFile, bool) {
	slot := desktopShotSlotFrom(ctx)
	if slot == nil || resolved == "" {
		return desktopMeasuredFile{}, false
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	rec, ok := slot.origins[resolved]
	if !ok || !rec.sizeOK {
		return desktopMeasuredFile{}, false
	}
	return rec, true
}

func desktopRememberOrigin(ctx context.Context, resolved string, rec desktopMeasuredFile) {
	if resolved == "" || !rec.sizeOK {
		return
	}
	slot := desktopShotSlotFrom(ctx)
	if slot == nil {
		return
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.origins == nil {
		slot.origins = map[string]desktopMeasuredFile{}
	}
	slot.origins[resolved] = rec
}

// desktopMaterialSize and desktopMaterialHash read the turn-start snapshot
// when one exists. A later overwrite of ~/素材 must not become the
// original. A snapshot whose hash failed does not fall through to a live
// hash of the file as it is now.
func desktopMaterialSize(ctx context.Context, scope agentruntime.Scope, resolved string) (int64, bool) {
	if rec, ok := desktopOriginRecord(ctx, resolved); ok {
		return rec.size, true
	}
	return desktopCachedFileSize(ctx, scope, resolved)
}

func desktopMaterialHash(ctx context.Context, scope agentruntime.Scope, resolved string) (string, bool) {
	if rec, ok := desktopOriginRecord(ctx, resolved); ok {
		if rec.hashOK && rec.hash != "" {
			return rec.hash, true
		}
		return "", false
	}
	return desktopCachedFileHash(ctx, scope, resolved)
}

// desktopSnapshotTurnMaterials records each [素材] file before tools run.
// The slot's request must already be stored. A missing channel returns
// without marking the snapshot done, so a test never bashes and a later
// real channel can still measure. A failed read is not stored: only a
// size that was actually read overrides the live file.
func desktopSnapshotTurnMaterials(ctx context.Context, scope agentruntime.Scope) {
	if !desktopMaterialProbeReady(ctx) {
		return
	}
	slot := desktopShotSlotFrom(ctx)
	if slot == nil {
		return
	}
	slot.mu.Lock()
	if slot.originsReady {
		slot.mu.Unlock()
		return
	}
	request := slot.request
	slot.originsReady = true
	slot.mu.Unlock()
	for _, material := range desktopTurnMaterialPaths(request) {
		resolved, err := desktopMaterialContainerPath(material)
		if err != nil {
			continue
		}
		size, ok := desktopFileSizeFn(ctx, scope, resolved)
		if !ok {
			continue
		}
		rec := desktopMeasuredFile{size: size, sizeOK: true}
		if size <= desktopMaterialOriginHashMax {
			hash, hashOK := desktopFileHashFn(ctx, scope, resolved)
			if hashOK && hash != "" {
				rec.hash = hash
				rec.hashOK = true
			}
		}
		desktopRememberOrigin(ctx, resolved, rec)
	}
}

// desktopArmInboundTurn stores the person's message and, when this turn
// has a desktop, snapshots [素材] on the context that holds the slot.
func desktopArmInboundTurn(ctx context.Context, slot *desktopShotSlot, request string, scope agentruntime.Scope, withDesktop bool) {
	noteDesktopRequest(slot, request)
	if !withDesktop {
		return
	}
	desktopSnapshotTurnMaterials(ctx, scope)
}
