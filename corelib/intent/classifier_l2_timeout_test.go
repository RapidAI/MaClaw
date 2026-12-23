package intent

import (
	"context"
	"testing"
	"time"
)

type slowBlockingEmbedder struct {
	release chan struct{}
}

func (e *slowBlockingEmbedder) Embed(string) ([]float32, error) {
	<-e.release
	return []float32{1, 0}, nil
}
func (e *slowBlockingEmbedder) EmbedBatch(texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0}
	}
	return out, nil
}
func (e *slowBlockingEmbedder) Dim() int { return 2 }
func (e *slowBlockingEmbedder) Close()   {}

func TestLayer2TimeoutEscalatesImmediatelyToTree(t *testing.T) {
	oldTimeout := l2EmbedTimeout
	l2EmbedTimeout = 40 * time.Millisecond
	t.Cleanup(func() { l2EmbedTimeout = oldTimeout })

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	emb := &slowBlockingEmbedder{release: release}
	treeCalled := false
	uic := New(Config{
		Embedder: emb,
		LLMFunc: func(systemPrompt, userText string) (string, error) {
			treeCalled = true
			return `{"top":[{"skill":"browser","score":0.95,"reason":"shopping"}]}`, nil
		},
		LLMTimeout: 2 * time.Second,
	})
	waitUICReadyForTest(t, uic)

	start := time.Now()
	res := uic.ClassifyContext(context.Background(), MessageContext{Text: "继续完成京东购物"})
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("ClassifyContext did not escalate past slow Layer 2: took %s", elapsed)
	}
	if !treeCalled {
		t.Fatal("Layer 3 tree was not called after Layer 2 timeout")
	}
	if res.Primary != LabelBrowser {
		t.Fatalf("Primary = %q, want %q", res.Primary, LabelBrowser)
	}
}
