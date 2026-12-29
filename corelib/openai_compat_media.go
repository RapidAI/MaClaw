package corelib

import "strings"

// The compat sanitizers only keep a content block when its type is one they
// handle AND its payload is non-empty enough for the sanitizer to emit a
// normalized block. Recognizing the same condition here avoids keeping a
// message "because it has media" for a block the sanitizer then drops, which
// would leave a text-only block array where the GLM / DeepSeek-Flash paths
// expect a flattened string. Keeping the two in lockstep matters because the
// media check runs before sanitization.
type openAICompatMediaKind int

const (
	openAICompatMediaClient openAICompatMediaKind = iota
	openAICompatMediaForward
)

// OpenAICompatContentBlockIsMedia reports whether one message content block
// is media the corelib/llm request sanitizer keeps (image, audio, file).
// Text and internal text blocks (thinking/reasoning) are not media: the GLM /
// DeepSeek-Flash compat flattening keeps collapsing them to text as before.
func OpenAICompatContentBlockIsMedia(block map[string]interface{}) bool {
	return openAICompatContentBlockIsMedia(block, openAICompatMediaClient)
}

// OpenAICompatForwardContentBlockIsMedia reports whether one forwarded message
// content block is media the forwarding sanitizer keeps.
func OpenAICompatForwardContentBlockIsMedia(block map[string]interface{}) bool {
	return openAICompatContentBlockIsMedia(block, openAICompatMediaForward)
}

func openAICompatContentBlockIsMedia(block map[string]interface{}, kind openAICompatMediaKind) bool {
	if block == nil {
		return false
	}
	typ := strings.TrimSpace(openAICompatMediaString(block["type"]))
	switch typ {
	case "image_url":
		return openAICompatImageURLBlockKept(block, kind)
	case "input_image":
		if kind != openAICompatMediaClient {
			return false
		}
		return openAICompatImageURLBlockKept(block, kind)
	case "image":
		if kind != openAICompatMediaClient {
			return false
		}
		return openAICompatAnthropicImageBlockKept(block)
	case "input_audio":
		audio := openAICompatMediaMap(block["input_audio"])
		if audio == nil {
			return false
		}
		return openAICompatMediaString(audio["data"]) != "" || openAICompatMediaString(audio["format"]) != ""
	case "file":
		file := openAICompatMediaMap(block["file"])
		return openAICompatFileBlockKept(file)
	case "input_file":
		if kind != openAICompatMediaClient {
			return false
		}
		file := openAICompatMediaMap(block["file"])
		if file == nil {
			file = block
		}
		return openAICompatFileBlockKept(file)
	default:
		return false
	}
}

func openAICompatImageURLBlockKept(block map[string]interface{}, kind openAICompatMediaKind) bool {
	if imageURL := openAICompatMediaMap(block["image_url"]); imageURL != nil {
		if openAICompatMediaString(imageURL["url"]) != "" || openAICompatMediaString(imageURL["detail"]) != "" {
			return true
		}
		if kind == openAICompatMediaClient && openAICompatMediaString(block["detail"]) != "" {
			return true
		}
		return false
	}
	// A plain string image_url is normalized to {url: ...} by both sanitizers.
	return openAICompatMediaString(block["image_url"]) != ""
}

func openAICompatAnthropicImageBlockKept(block map[string]interface{}) bool {
	source := openAICompatMediaMap(block["source"])
	if source == nil {
		return false
	}
	switch strings.ToLower(openAICompatMediaString(source["type"])) {
	case "base64":
		return openAICompatMediaString(source["data"]) != ""
	case "url":
		return openAICompatMediaString(source["url"]) != ""
	default:
		return false
	}
}

func openAICompatFileBlockKept(file map[string]interface{}) bool {
	if file == nil {
		return false
	}
	for _, key := range []string{"file_id", "filename", "file_data"} {
		if openAICompatMediaString(file[key]) != "" {
			return true
		}
	}
	return false
}

func openAICompatMediaMap(raw interface{}) map[string]interface{} {
	switch v := raw.(type) {
	case map[string]interface{}:
		return v
	case map[string]string:
		out := make(map[string]interface{}, len(v))
		for key, value := range v {
			out[key] = value
		}
		return out
	default:
		return nil
	}
}

func openAICompatMediaString(raw interface{}) string {
	text, _ := raw.(string)
	return strings.TrimSpace(text)
}
