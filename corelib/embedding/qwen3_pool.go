package embedding

// qwen3_pool.go — r13 F1 intent features: last-token AND mean pooling from
// one forward pass, for the intent head only. Embed / EmbedWithRole (Layer 2,
// KB retrieval) are untouched: they still run forwardFrom with the last-layer
// prune and return the identical vector.
//
// Mean = L2-normalised average of the final-normed hidden states of every
// token of the prompted sequence (instruct prefix + text + EOS), matching
// HF last_hidden_state masked mean. With the prefix-KV cache the prefix rows
// are not recomputed; their summed final states are cached with the prefix
// (qwen3PrefixKV.rowSum). Metal GPU also runs this pass on GPU once it passes
// the pooled self-check (g.pooledOK; MACLAW_QWEN3_METAL_POOLED=0 opts out to CPU).

import (
	"fmt"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

// PooledEmbedder returns last-token and mean-pooled vectors from one pass.
type PooledEmbedder interface {
	EmbedPooledWithRole(text string, role Role) (last, mean []float32, err error)
}

// finishVector truncates an output-normed hidden vector to the embedder's width
// and L2-normalises it. Every vector the embedder returns goes through here, so
// the MRL truncation and the normalisation cannot diverge between paths.
func (q *Qwen3Embedder) finishVector(h []float32) []float32 {
	out := make([]float32, q.dim)
	copy(out, h[:q.dim])
	tensor.L2Normalize(out)
	return out
}

// pooledGPU runs the pooled embedding on the Vulkan backend. ok=false means the
// caller must use the CPU path (backend failed or was released).
func (q *Qwen3Embedder) pooledGPU(g *qwen3VKGPU, ids []int) (last, mean []float32, ok bool) {
	if len(ids) == 0 || len(ids) > qwen3VKMaxSeqTokens || len(ids) > qwen3VKBatchRows() || !q.vkSeqOnGPU(len(ids)) {
		return nil, nil, false // over token/arena cap (or below floor with opt-in tier route): caller runs CPU
	}
	dim := q.hp.Dim
	hidL := make([]float32, dim)
	hidM := make([]float32, dim)
	if !q.runVulkan("Vulkan pooled forward", g, func() error { return g.forwardPooled(q, ids, hidL, hidM) }) {
		return nil, nil, false
	}
	q.noteEmbedAccelGPU(1, "VULKAN-GPU")
	return q.finishVector(hidL), q.finishVector(hidM), true
}

// EmbedPooledAs is EmbedAs for PooledEmbedder (error when unsupported).
func EmbedPooledAs(emb Embedder, text string, role Role) (last, mean []float32, err error) {
	pe, ok := emb.(PooledEmbedder)
	if !ok || emb == nil || IsNoop(emb) {
		return nil, nil, fmt.Errorf("embedding: %T has no mean pooling", emb)
	}
	return pe.EmbedPooledWithRole(text, role)
}

// SupportsPooling reports whether emb can produce mean-pooled vectors.
func SupportsPooling(emb Embedder) bool {
	_, ok := emb.(PooledEmbedder)
	return ok && emb != nil && !IsNoop(emb)
}

// EmbedPooledWithRole embeds ApplyQwen3Prompt(text, role) once and returns
// the L2-normalised last-token and mean-pooled vectors (full hidden width).
func (q *Qwen3Embedder) EmbedPooledWithRole(text string, role Role) (last, mean []float32, err error) {
	defer func() {
		if r := recover(); r != nil {
			last, mean, err = nil, nil, fmt.Errorf("qwen3: pooled embed panic: %v", r)
		}
	}()
	if q == nil || q.tokenizer == nil {
		return nil, nil, ErrEmbedderClosed
	}
	if !q.inflight.acquire() {
		return nil, nil, ErrEmbedderClosed
	}
	defer q.inflight.release()
	ids := q.Tokenize(ApplyQwen3Prompt(text, role))
	if len(ids) == 0 {
		return nil, nil, fmt.Errorf("qwen3: empty token sequence")
	}
	// GPU-first by default to keep the CPU free; the CPU prefix-cache route for
	// short suffixes only runs when explicitly opted in via
	// MACLAW_QWEN3_PREFIX_CPU_ROUTE=1. Longer sequences and GPU failures still
	// fall back to CPU (warming its prefix cache lazily below).
	maxWorkers := EmbedThreads()
	if q.prefixCPURouteBackendOK() && maxWorkers >= qwen3PrefixCPUMinWorkers {
		q.ensurePrefix(role)
	}
	pre := q.matchPrefix(ids)
	if !q.preferCPUForPrefix(pre, len(ids), maxWorkers) {
		if g := q.vkGPU.Load(); g != nil && len(ids) <= qwen3VKMaxSeqTokens && len(ids) <= qwen3VKBatchRows() {
			if last, mean, ok := q.pooledGPU(g, ids); ok {
				return last, mean, nil
			}
		}
		if g := q.gpu.Load(); g != nil && g.pooledOK {
			if last, mean, ok := q.pooledMetalGPU(g, ids); ok {
				return last, mean, nil
			}
		}
	}
	if pre == nil {
		q.ensurePrefix(role)
		pre = q.matchPrefix(ids)
	}
	if pre != nil && pre.rowSum == nil {
		pre = nil
	}
	s := q.getScratch(len(ids) + 8)
	defer q.putScratch(s)
	dim := q.hp.Dim
	sum := make([]float32, dim)
	h, err := q.forwardPool(ids, pre, nil, s, maxWorkers, sum, nil)
	if err != nil {
		return nil, nil, err
	}
	if pre != nil {
		for i, v := range pre.rowSum {
			sum[i] += v
		}
	}
	inv := 1 / float32(len(ids))
	for i := range sum {
		sum[i] *= inv
	}
	return q.finishVector(h), q.finishVector(sum), nil
}
