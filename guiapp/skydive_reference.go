package guiapp

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strconv"
	"strings"
	"time"
)

// A5: speech-onset reference frame. The previous beat's image, already sent
// to the model, is attached as a referenceOnly frame for the next decision
// when it is still fresh. No second copy of the image is kept: the picture
// lives in globalComputerUse.lastModelImage (the snap/restore mechanism owns
// it), and only a fingerprint and a timestamp are stored on skydiveRT.
// Both are written only when Skydive itself sends an image to the model, so
// a picture another computer_use flow wrote into the shared slot fails the
// fingerprint check and is never attached.

const skydiveReferenceDefaultWindowMs = 1500

const skydiveReferenceMarkerText = "referenceOnly: Past screen near speech onset. Resolve references here, act only on the latest screen."

func skydiveReferenceEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_REFERENCE")), "off")
}

func skydiveReferenceWindow() time.Duration {
	raw := strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_REFERENCE_MS"))
	if raw == "" {
		return skydiveReferenceDefaultWindowMs * time.Millisecond
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return skydiveReferenceDefaultWindowMs * time.Millisecond
	}
	return time.Duration(v) * time.Millisecond
}

// skydiveImageFingerprint hashes a base64 image the same way
// skydiveArgHash hashes arguments: SHA-256, first eight bytes as hex.
func skydiveImageFingerprint(image string) string {
	sum := sha256.Sum256([]byte(image))
	return hex.EncodeToString(sum[:8])
}

// skydiveNoteModelImageSent records that Skydive sent image to the model.
// It is the only writer of the reference-frame metadata.
func skydiveNoteModelImageSent(image string) {
	if strings.TrimSpace(image) == "" {
		return
	}
	skydiveRT.mu.Lock()
	skydiveRT.lastModelImageAt = skydiveNowFn()
	skydiveRT.lastModelImageHash = skydiveImageFingerprint(image)
	skydiveRT.mu.Unlock()
}

// skydiveReferenceFrame returns the previous image only when it is still
// fresh and the shared slot still holds exactly the image Skydive sent.
// Any mismatch falls back to a single image.
func skydiveReferenceFrame(current string) string {
	if !skydiveReferenceEnabled() {
		return ""
	}
	skydiveRT.mu.Lock()
	at, hash := skydiveRT.lastModelImageAt, skydiveRT.lastModelImageHash
	skydiveRT.mu.Unlock()
	if hash == "" || at.IsZero() {
		return ""
	}
	if skydiveNowFn().Sub(at) > skydiveReferenceWindow() {
		return ""
	}
	globalComputerUse.mu.Lock()
	ref := globalComputerUse.lastModelImage
	globalComputerUse.mu.Unlock()
	if ref == "" || ref == current {
		return ""
	}
	if skydiveImageFingerprint(ref) != hash {
		return ""
	}
	return ref
}

// skydiveModelMessagesWithReference appends a reference frame to the
// single-image message set built by skydiveModelMessages. The reference
// rides after the latest image with the referenceOnly marker, and only
// when the latest image was attached and the reference decodes.
func skydiveModelMessagesWithReference(prompt, observeText, image string, visionW, visionH int, reference string) ([]interface{}, string) {
	messages, drop := skydiveModelMessages(prompt, observeText, image, visionW, visionH)
	if drop != "" || reference == "" || reference == image || !computerUseLLMSupportsVision() {
		return messages, drop
	}
	if _, _, ok := decodeImageSizeB64(reference); !ok {
		return messages, drop
	}
	for i := len(messages) - 1; i >= 0; i-- {
		msg, ok := messages[i].(map[string]interface{})
		if !ok {
			continue
		}
		content, ok := msg["content"].([]interface{})
		if !ok {
			continue
		}
		msg["content"] = append(content,
			map[string]interface{}{"type": "text", "text": skydiveReferenceMarkerText},
			map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/png;base64," + reference}},
		)
		return messages, drop
	}
	return messages, drop
}
