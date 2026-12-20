package llm

import (
	"errors"
	"strings"
	"testing"
)

// TestParseSSEStreamSurfacesToolOutputMarkerFromErrorType pins the variant
// where a gateway carries the tool-output marker in the error type instead of
// the code. The marker has to reach the message text, or every text-based
// classifier downstream reads the rejection as an ordinary failure.
func TestParseSSEStreamSurfacesToolOutputMarkerFromErrorType(t *testing.T) {
	body := "data: {\"error\":{\"message\":\"tool call rejected\",\"type\":\"invalid_tool_output\"}}\n\n"
	_, err := parseSSEStreamWithReasoning(strings.NewReader(body), nil, nil)
	var upstream *UpstreamModelError
	if !errors.As(err, &upstream) {
		t.Fatalf("error = %v, want an upstream model error", err)
	}
	if !strings.Contains(upstream.Message, "invalid_tool_output") {
		t.Fatalf("message = %q, want the tool-output marker", upstream.Message)
	}
}

// TestParseSSEStreamKeepsOtherErrorTypesUntouched pins the narrow scope of
// the marker promotion: only the tool-output marker is promoted, every other
// error type keeps the message it always had.
func TestParseSSEStreamKeepsOtherErrorTypesUntouched(t *testing.T) {
	body := "data: {\"error\":{\"message\":\"context length exceeded\",\"type\":\"upstream_error\"}}\n\n"
	_, err := parseSSEStreamWithReasoning(strings.NewReader(body), nil, nil)
	var upstream *UpstreamModelError
	if !errors.As(err, &upstream) {
		t.Fatalf("error = %v, want an upstream model error", err)
	}
	if upstream.Message != "context length exceeded" {
		t.Fatalf("message = %q, want the untouched upstream sentence", upstream.Message)
	}
}

// TestParseSSEStreamSurfacesToolOutputMarkerFromTopLevelType pins the
// gateway shape that carries the tool-output marker in the TOP-LEVEL type
// while the error object keeps its own type. The error branch returns first,
// so without the promotion the marker never reached the message and every
// text-based classifier downstream read the rejection as an ordinary failure.
func TestParseSSEStreamSurfacesToolOutputMarkerFromTopLevelType(t *testing.T) {
	body := "data: {\"type\":\"invalid_tool_output\",\"error\":{\"message\":\"tool call rejected\",\"type\":\"invalid_request_error\"}}\n\n"
	_, err := parseSSEStreamWithReasoning(strings.NewReader(body), nil, nil)
	var upstream *UpstreamModelError
	if !errors.As(err, &upstream) {
		t.Fatalf("error = %v, want an upstream model error", err)
	}
	if !strings.Contains(upstream.Message, "invalid_tool_output") {
		t.Fatalf("message = %q, want the tool-output marker", upstream.Message)
	}
}

// TestParseSSEStreamSurfacesToolOutputMarkerWithNullChoices pins the shape
// where the gateway sends an explicit null choices array. "choices":null is
// an absent choices list, not a present one: treating null as present hid
// the rejection entirely.
func TestParseSSEStreamSurfacesToolOutputMarkerWithNullChoices(t *testing.T) {
	body := "data: {\"choices\":null,\"message\":\"tool call rejected\",\"type\":\"invalid_tool_output\"}\n\n"
	_, err := parseSSEStreamWithReasoning(strings.NewReader(body), nil, nil)
	var upstream *UpstreamModelError
	if !errors.As(err, &upstream) {
		t.Fatalf("error = %v, want an upstream model error", err)
	}
	if !strings.Contains(upstream.Message, "invalid_tool_output") {
		t.Fatalf("message = %q, want the tool-output marker", upstream.Message)
	}
}

// TestParseSSEStreamKeepsContentWhenTopLevelTypeIsNotAString pins the
// tolerance the frame-level type needs. A gateway that sends "type" as an
// object must not make the whole chunk fail to unmarshal: the chunk carries
// the model's output, and a dropped frame loses the answer silently.
func TestParseSSEStreamKeepsContentWhenTopLevelTypeIsNotAString(t *testing.T) {
	body := "data: {\"type\":{\"unexpected\":true},\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n"
	var got strings.Builder
	if _, err := parseSSEStreamWithReasoning(strings.NewReader(body), func(delta string) {
		got.WriteString(delta)
	}, nil); err != nil {
		t.Fatalf("stream failed: %v", err)
	}
	if got.String() != "hello" {
		t.Fatalf("content = %q, want the chunk to survive a non-string type", got.String())
	}
}

// TestParseSSEStreamKeepsErrorMessageWhenErrorTypeIsNotAString pins the same
// tolerance for the error object: a gateway that types the error as an
// object must not make the upstream sentence disappear.
func TestParseSSEStreamKeepsErrorMessageWhenErrorTypeIsNotAString(t *testing.T) {
	body := "data: {\"error\":{\"message\":\"tool call rejected\",\"type\":{\"code\":1}}}\n\n"
	_, err := parseSSEStreamWithReasoning(strings.NewReader(body), nil, nil)
	var upstream *UpstreamModelError
	if !errors.As(err, &upstream) {
		t.Fatalf("error = %v, want an upstream model error", err)
	}
	if !strings.Contains(upstream.Message, "tool call rejected") {
		t.Fatalf("message = %q, want the upstream sentence", upstream.Message)
	}
}

func TestParseSSEStreamSurfacesUpstreamErrorFrame(t *testing.T) {
	body := "data: {\"error\":{\"message\":\"context length exceeded\",\"type\":\"upstream_error\"}}\n\n"
	_, err := parseSSEStreamWithReasoning(strings.NewReader(body), nil, nil)
	var upstream *UpstreamModelError
	if !errors.As(err, &upstream) || !strings.Contains(err.Error(), "context length exceeded") {
		t.Fatalf("error = %v", err)
	}
}

func TestParseSSEToResponseSurfacesQoderCode(t *testing.T) {
	body := []byte("data: {\"code\":\"InvalidParameter\",\"message\":\"tools schema rejected\"}\n\n")
	_, err := ParseSSEToResponse(body)
	if err == nil || !strings.Contains(err.Error(), "tools schema rejected") || !strings.Contains(err.Error(), "InvalidParameter") {
		t.Fatalf("error = %v", err)
	}
}

func TestParseNonStreamOpenAIResponseBodySurfacesErrorObject(t *testing.T) {
	_, err := ParseNonStreamOpenAIResponseBody([]byte(`{"error":{"message":"model overloaded","code":"overloaded"}}`))
	if err == nil || !strings.Contains(err.Error(), "model overloaded") {
		t.Fatalf("error = %v", err)
	}
}

func TestParseSSEStreamKeepsQoderBillingCode(t *testing.T) {
	body := "data: {\"error\":{\"message\":\"Qoder 上游错误 (110): Billing daily count exceeded\",\"code\":\"110\",\"type\":\"upstream_error\"}}\n\n"
	_, err := parseSSEStreamWithReasoning(strings.NewReader(body), nil, nil)
	var upstream *UpstreamModelError
	if !errors.As(err, &upstream) || upstream.Code != "110" {
		t.Fatalf("error = %#v", err)
	}
	if got := UserFacingError(err); got != "Qoder 日调用额度已用尽，请明日再试或切换其他模型提供方。" {
		t.Fatalf("user facing = %q", got)
	}
}

func TestParseSSEStreamKeepsNumericQoderBillingCode(t *testing.T) {
	body := "data: {\"code\":110,\"message\":\"Billing daily count exceeded\"}\n\n"
	_, err := parseSSEStreamWithReasoning(strings.NewReader(body), nil, nil)
	var upstream *UpstreamModelError
	if !errors.As(err, &upstream) || upstream.Code != "110" {
		t.Fatalf("error = %#v", err)
	}
	if got := UserFacingError(err); !strings.Contains(got, "日调用额度已用尽") {
		t.Fatalf("user facing = %q", got)
	}
}

func TestParseNonStreamOpenAIResponseBodySurfacesZhipuMsgEnvelope(t *testing.T) {
	// A Zhipu-shaped gateway answers a wrong-endpoint call with HTTP 200 and
	// {"code","msg","success":false} — no choices, no "message". It must
	// surface as an upstream error rather than parse as zero choices.
	_, err := ParseNonStreamOpenAIResponseBody([]byte(`{"code":1000,"msg":"身份验证失败。","success":false}`))
	var upstream *UpstreamModelError
	if !errors.As(err, &upstream) || !strings.Contains(err.Error(), "身份验证失败") || upstream.Code != "1000" {
		t.Fatalf("error = %#v", err)
	}
}

func TestParseSSEStreamKeepsNormalChunk(t *testing.T) {
	body := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n"
	resp, err := parseSSEStreamWithReasoning(strings.NewReader(body), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp == nil || len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "ok" {
		t.Fatalf("resp = %#v", resp)
	}
}
