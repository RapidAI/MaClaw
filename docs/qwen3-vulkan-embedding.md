# Qwen3 embedding — pure-Go Vulkan backend

Status: implemented, Windows/Linux. macOS keeps the Metal backend.

## Why

The Qwen3-Embedding-0.6B forward pass is memory-bound: one embed streams the
whole 440 MB int8 weight blob. On the CPU that costs ~105 ms of CPU time per
embed spread over 3–4 cores, which on a laptop means fan noise and battery
drain for a latency the user barely notices. Moving the same work to the
integrated GPU drops the CPU cost by ~70–80% at comparable latency.

Measured on Ryzen 7 8745HS + Radeon 780M (iGPU), Qwen3-Embedding-0.6B Q8_0,
6–8 token CJK inputs, median of 3 interleaved rounds:

| backend | CPU time per embed | p50 latency | cores busy |
|---|---|---|---|
| CPU SIMD (Q8P, 4 threads) | 107.6 ms | 29.8 ms | 3.6 |
| Vulkan (780M) | 34.6 ms | 43.6 ms | 0.8 |

For a 27-token input the GPU is ~2x faster than the CPU. For very short inputs
the fixed per-submit cost makes the GPU slightly slower. The startup speed gate
below decides per machine.

## Constraints honoured

- **No cgo.** Every entry point is resolved by `syscall.LoadDLL` (Windows) or
  `purego.Dlopen` (Linux), so `CGO_ENABLED=0` builds keep working.
- **No sidecar process.** The forward runs in-process.
- **Operator fusion.** Five base kernels cover the 28-layer forward, with two
  optional int8-dot matmul kernels on supported devices (see below).

## Layout

| path | role |
|---|---|
| `corelib/vk/vk.go` | ABI structs and constants |
| `corelib/vk/device.go` | instance / physical device / device / queue / memory-type selection |
| `corelib/vk/buffer.go` | host-visible storage buffers, pipelines, descriptor-set caching |
| `corelib/vk/encoder.go` | one-command-buffer recording, barriers, single submit |
| `corelib/vk/shaders/*.comp` | GLSL compute kernels (the actual numerics) |
| `corelib/vk/shaders/gen_shaders.py` | compiles the kernels to SPIR-V and writes `shaders_gen.go` |
| `corelib/vk/shaders_gen.go` | generated: embedded SPIR-V bytes (checked in) |
| `corelib/embedding/qwen3_vulkan.go` | weight repacking, forward orchestration, self-check, speed gate |

## Kernels and fusion

| kernel | replaces | notes |
|---|---|---|
| `matmul` | QKV / Wo / gate+up / down projection | tiled int8 dequant GEMM, optional residual accumulate |
| `quant_act2` | two-term activation quantisation | one dispatch writes initial Q8 and residual Q8 blocks |
| `matmul_i8dot2` | two-pass projections on supported GPUs (default for every projection, single and packed) | one weight load per block, two signed `dotPacked4x8EXT` terms, no runtime branch |
| `matmul_i8dot1` | opt-in single-pass projections (`MACLAW_VK_SINGLE_PASS` mask) | one weight load per block, one `dotPacked4x8EXT` pass per sub-block, explicit `fma`, no residual reads |
| `rmsnorm_rows` | pre-attention and pre-FFN norm | one workgroup per row, cooperative reduction |
| `qk_norm_rope` | per-head Q/K RMSNorm + NeoX RoPE | in place on the packed QKV buffer |
| `attention` | causal GQA attention | one workgroup per (row, head), online softmax, one read of K/V |
| `silu_mul` | SiLU(gate)·up | collapses the concatenated gate/up output |

Q, K, V and gate/up are concatenated into single weight matrices at load, so
each becomes one dispatch instead of two or three. The last-token hidden state
is the only output (`forward` returns it raw; the caller applies the output
norm), matching the Metal backend's contract.

The `wq` int8 weight blob is packed into **32×32 tiles**: for each weight matrix,
each (32-row N-panel, 32-K block) pair owns **1024 contiguous bytes** (`32` rows ×
`32` payload bytes, block order within the row preserved), while `ws` scales stay
row-major. In every `wq`-reading kernel (`matmul`, `matmul_i8dot1`, `matmul_i8dot2`)
the per-block global load therefore reads contiguous cache lines at linear offset
`wPanelBase + blk*256 + t` instead of 32-byte fragments separated by `K` bytes.
Packing stays exact `N×K` bytes (`N` is a multiple of 32 for all Qwen3 projections).

The int8 activation buffers `aq1`/`aq2` written by `quant_act2` use the **same
32×32 tile panel layout** (per M-panel of 32 rows, block offset `aPanelBase +
blk*256 + t`), with `quant_act2` emitting two `uvec4` stores per block instead of
eight strided scalar `uint` stores (L1 is write-through on RDNA, so fewer, wider
stores cut L2 store transactions). The arena row capacity is rounded up to a
multiple of 32 (`capRows`) so whole panels always fit. Activation and scale values
are bit-for-bit identical to row-major layout, so vectors stay bit-identical.
Measured same-process interleaved `g.forward` A/B on Radeon 780M: `wq` panel
packing improved 16–96-token medians by 1.13x/1.13x/1.18x/1.16x/1.07x; adding
`aq` panel packing then lifted default-mix 64/96/128/192-token medians by another
1.03x/1.04x/1.06x/1.07x (and packed all-two batches by ~1.08–1.09x over pre-aq-pack).

## Numerics

The self-check compares the Vulkan embedding against the CPU path at model load
and refuses the GPU below cosine 0.999. Observed on the reference hardware:

| text | tokens | cos(vulkan, cpu) |
|---|---|---|
| 帮我把这个文件发给张三 | 8 | 0.999962 |
| 查询 api2 服务器状态 | 7 | 0.999991 |
| hello | 2 | 0.999999 |
| what is the weather like today | 7 | 0.999960 |

Batch isolation is exact: the same text embedded alone and packed with others
gives cosine 1.000000, so the causal mask and segment handling are right.

Default activation maths is float32 with int8 weights dequantised in-kernel
(per-32 scale), like the Metal backend. SiLU and softmax use the Schraudolph exp
approximation to stay close to the CPU kernels' `fastExp`. On devices with
`VK_KHR_shader_integer_dot_product`, projections with ≥2 total rows can use
the int8-dot path described below.

## Optional int8 dot matmul

When `vk.Device` finds `VK_KHR_shader_integer_dot_product` (and
`MACLAW_VK_INT8_DOT` is not `0`), it enables both the device extension and its
`shaderIntegerDotProduct` feature. If device creation rejects that extension
chain, creation is retried without it. The three int8-dot pipelines
(`quant_act2`, `matmul_i8dot2`, `matmul_i8dot1`) are only compiled when
`DeviceInfo.Int8Dot` is true.

The int8 path can run one or two activation Q8 terms per projection. Two-term
projections use the residual `quantise(a-q1*d1)` produced in the same
`quant_act2` dispatch and dispatch `matmul_i8dot2`, which loads each 32-K weight
block once per workgroup for both terms. A single-term projection sets
`quant_act2` `p0 != 0` (skipping residual quantisation) and dispatches the
dedicated `matmul_i8dot1` kernel with no residual buffers or runtime branch. Each projection runs on int8-dot only
when the forward has at least 2 total rows (`qwen3VKInt8DotMinRows`, re-measured
after panel-packed weights and activations). Below 20 total rows both single and
packed use the all-two-pass int8 kernel (`matmul_i8dot2`, ~1.2–1.36x faster than
float with cos ~1.0). By default (`qwen3VKSinglePassMask = 0`) **both single
sequences and packed batches use all-two-pass at every length**, so a single
`Embed` and an `EmbedBatch` item run the identical kernel and return bit-identical
vectors. Single-row (`total = 1`) forwards run the original float kernel
bit-for-bit unchanged. Startup self-check still enforces cos ≥ 0.999 before the
backend is adopted.

For **single-sequence forwards** (including single-input `forwardPooled`),
which projections get a single term is controlled by a 4-bit mask: QKV = 1,
Wo = 2, gate/up = 4, FFN-down = 8. **Default is `0` (all four projections
two-pass, matching packed batches bit-for-bit)**. `MACLAW_VK_SINGLE_PASS` opts
into a single-sequence mix at process start (`5` = QKV + gate/up single-pass,
~1.5–1.6x faster than float in the 20–39 row band; `15` = all four single-pass;
values outside 0..15 fall back to `0`). An opt-in mix only applies to single
sequences with `total >= 20` rows (`qwen3VKSinglePassMixMinRows`); **packed
batches (`len(seqs) > 1`) always use all-two-pass**, so opting into a mix trades
single/batch identity away for single-sequence speed (mask 5 vs packed measures
~0.9997, below the default 0.9999 single/batch contract).

Measured same-process A/B on Radeon 780M (interleaved `g.forward`, median):

| input | float path | fused int8 path | speedup |
|---|---:|---:|---:|
| 40-token single | 55.24 ms | 39.01 ms | 1.42x |
| 64-token single | 58.10 ms | 44.39 ms | 1.31x |
| 128-token single | 113.20 ms | 81.17 ms | 1.39x |
| 192-token single | 178.92 ms | 126.84 ms | 1.41x |
| 8 short segments (~64 rows) | 80.12 ms | 52.14 ms | 1.54x |
| 8 segments of 32 rows (256 rows) | 241.53 ms | 152.64 ms | 1.58x |
| pooled last+mean, 96 tokens | 96.65 ms | 73.43 ms | 1.32x |

The cosine between float and fused-int8 outputs is **0.9999998–1.0000000** on
these inputs, and repeated int8 forwards are bit-identical. The four
quantisation buffers cost ~3.54 MB on a 512-row arena (~41.3 MB total; the default
1024-row arena is ~82 MB including those buffers). The float fallback also keeps the cache-friendlier X=M/Y=N workgroup
scheduling.

The table above used the all-two-pass baseline (`MACLAW_VK_SINGLE_PASS=0`, the
default; cos vs float 0.9999998–1.0000000). Candidate mixed masks were chosen by
scanning all 16 masks: full single-pass (15) was fast but dropped worst validation
cos to 0.9885, while mask 5 kept 0.99963 and won over masks 1/3/8 on speed.
Measured interleaved speedups **of mask 5 over all-two int8** on Radeon 780M (not
over the float kernel):

| input | all-two int8 | mask-5 mix (opt-in) | speedup vs all-two |
|---|---:|---:|---:|
| 40-token single | 50.06 ms | 42.52 ms | 1.18x |
| 64-token single | 52.53 ms | 45.68 ms | 1.15x |
| 96-token single | 72.97 ms | 63.33 ms | 1.15x |
| 128-token single | 103.18 ms | 88.73 ms | 1.16x |
| 192-token single | 161.26 ms | 138.23 ms | 1.17x |
| pooled last+mean, 96 tokens | 82.44 ms | 74.00 ms | 1.11x |

In that run, mask 5 vs all-two cosines were 0.99980–0.99991 on that fixture, and
in live `Embed`/`EmbedBatch` checks a single 1-pass sequence vs a packed 2-pass
batch measured as low as **0.999705** — failing the 0.9999 single/batch identity
contract (`TestQwen3EmbedBasics`, `TestVulkanDeterministic` bit-equality). That
is why the default is `0` (all two-pass everywhere): single and packed vectors
are bit-identical and determinism holds across batch shapes. Mask 5 stays
available as an explicit opt-in for callers that only care about single-call
latency and repeat-path determinism (determinism within either path stays
bit-exact).

Splitting the single-term path out of `matmul_i8dot2` into dedicated
`matmul_i8dot1` (removing the per-word `single` ternaries and zero residual
terms from the inner loop) and using explicit `fma` in its scale accumulation
gave a further speedup over the earlier branchy mask-5 kernel in interleaved
same-process A/B on Radeon 780M:

| single input | branchy mask-5 | split mask-5 | speedup vs branchy mask-5 |
|---|---:|---:|---:|
| 40 tokens | 36.72 ms | 32.98 ms | 1.11x |
| 64 tokens | 44.08 ms | 40.33 ms | 1.09x |
| 96 tokens | 57.74 ms | 52.06 ms | 1.11x |
| 128 tokens | 74.72 ms | 64.75 ms | 1.15x |
| 192 tokens | 115.54 ms | 96.82 ms | 1.19x |

The explicit `fma` matters numerically: without it the driver JIT's contraction
drifted by 1 ULP per matmul and, after 28 layers, one validation sequence fell
to 0.99866 float cosine. With `fma`, validation cosines vs float are
0.99961–0.99985 (`TestVulkanInt8DotPathMatchesFloat` gate is 0.9995), repeated
int8 forwards remain bit-identical, and packed batches stay bit-identical to
the all-two-pass vectors.

## Pooling

`EmbedPooledWithRole` (last-token + mean, used by the Layer 2 intent heads on
every message) can run on the GPU. The extra dispatch normalises every row
with the output-norm weight and the mean is summed on the CPU, which is the same
value the CPU path builds from a cached prefix sum plus the suffix.

Measured on the reference hardware (Ryzen 7 8745HS / Radeon 780M, `embdoctor`,
median of 12):

| backend | wall per pooled embed | CPU work |
|---|---|---|
| CPU (Q8P, 4 threads, prefix sum cached) | 67 ms | full forward over 4 cores |
| Vulkan (recomputes the instruction prefix) | 100 ms | row sum + normalisation only |

Default policy is **GPU-first** once Vulkan passes the startup gate (default
`cpuDuration/gpuDuration ≥ 0.5`, i.e. GPU speed is at least half of CPU speed):
the point of Vulkan embedding is to leave CPU cores free for other applications,
even where CPU suffix recomputation has slightly lower wall latency.

The asymmetry behind the trade-off: the CPU path reuses a cached prefix sum and
only forwards the suffix rows, while the Vulkan forward recomputes the whole
sequence every call. Caching per-layer prefix K/V on the device is still not
implemented. For operators who explicitly prefer minimum wall-clock latency
over CPU headroom, `MACLAW_QWEN3_PREFIX_CPU_ROUTE=1` opts back into the short
cached-prefix CPU route:

- cached prefix K/V, suffix ≤ 64 computed rows, Q8P weights, ≥ 4 CPU kernel
  workers and startup gate ratio (`cpuDuration/gpuDuration`) ≤ 1.25:
  `Embed`, `EmbedWithRole`, `EmbedWithRoleContext` and `EmbedPooledWithRole`
  run the suffix on CPU instead of submitting the full prompt to Vulkan;
- short role batches whose prefixes are all cached and whose packed segment
  gates pass (`≤ 16` computed rows per segment, total row caps unchanged) run
  `forwardPacked` once on CPU instead of a Vulkan batch.

On Ryzen 7 8745HS + Radeon 780M (interleaved A/B, Q8P two-pass, 12 embed threads),
that opt-in route is 2.6–3.85x faster in wall time for last/mean-pooled suffixes
of 5–34 rows and 2.1–4.3x for 2–32-item short role batches — measured with the
cost of occupying CPU cores. With the variable unset (default), short role
queries and short role batches all go to Vulkan. `MACLAW_QWEN3_VULKAN=0`
disables Vulkan entirely.

## Startup gates: correctness first, then speed

A fast backend that computes the wrong vector is worthless, so the correctness
gate runs first and is absolute: if the candidate backend fails it, the device
is released and the CPU takes over regardless of speed.

One probe serves both gates, so the decision costs two forwards per engine
rather than four:

1. **numeric** — every probe text is compared, not just the first: the GPU packs
   them into one forward, so a broken causal mask or segment base would corrupt
   some sequences while leaving others correct. The *worst* cosine must reach
   0.999, and every output must be finite (NaN/Inf is rejected outright with a
   distinct reason). The failure message names the offending probe text;
2. **speed** — best-of-2 timing of the same two texts on both engines. The CPU
   side calls `EmbedBatch` (the production CPU path: parallel across texts,
   single-threaded kernels); the GPU side packs the same texts into one
   forward. Comparing a packed GPU forward against sequential single-text CPU
   forwards would flatter the GPU by a wide margin;
3. adopt GPU per length bucket, not as a tiny-prompt-only binary: if the short
   probe's `cpuTime / gpuTime` is `< 1.5` (weak or borderline GPU on tiny inputs),
   the startup also times single sequences of ~16, ~64 and ~160 tokens
   (`vulkan_speed_profile.go`, `vkSpeedProfile`; targets deduplicated when
   clamped by a custom token cap, with the short point as fallback for tiny caps
   `< 4`) and sorts them into token-length buckets (boundaries at midpoints
   between measured lengths). A measured bucket passes the speed gate iff its
   measured per-sequence GPU wall time fits an absolute budget
   (`qwen3VKAbsMaxGPUMs`, default `80 + 0.8 * segLen` ms per sequence;
   `MACLAW_QWEN3_VULKAN_ABS_MAX_MS` overrides with a flat ms ceiling). Setting
   `MACLAW_QWEN3_VULKAN_MIN_RATIO` explicitly opts into pure ratio gating
   (`ratio >= minRatio`, `0` = any non-sentinel bucket) and takes precedence
   over the budget; without it, setting `ABS_MAX_MS=0` also falls back to the
   default `minRatio` (`0.5`). Making the absolute budget a
   mandatory ceiling (rather than an OR-branch after ratio) handles both
   failure directions: a fast CPU cannot keep `ratio` below `minRatio` and veto
   a usable GPU, and a slow legacy GPU (e.g. Quadro K1000M at ~0.48s per 13-token
   sequence) cannot slip in with a high `ratio` earned only against a very slow
   CPU (~3.5s) — it is refused up front and stays stably on CPU.
   The absolute path exists because on a machine with a very fast CPU the ratio
   `cpuTime / gpuTime` can stay below `0.5` on every bucket even when the GPU is
   itself fast enough to offload work and free the CPU — CPU cores run
   embeddings in parallel during `EmbedBatch`, while a GPU forward offloads them
   asynchronously. Either way its cosine must clear the context-length floor
   (`0.999` for ≤32 tokens, `0.998` for ≤64, `0.99` above — measured `1.00000`
   with the two-pass softmax kernel). If an optional extra point
   fails (e.g. transient forward timeout at 160 tokens), only that length band
   is pinned to CPU with a negative-ratio sentinel (never passes even at
   `MIN_RATIO=0`) and logged — the rest of the Vulkan profile still serves.
   Strong GPUs with short ratio `>= 1.5` keep one bucket for all lengths at zero
   extra probe cost. Vulkan is adopted as soon as **at least one bucket** passes
   both gates; if none does, the device is released and the refusal reason
   lists every bucket's ratio, GPU ms and cosine. Both speed gates (and the
   `MACLAW_QWEN3_VULKAN_ABS_MAX_MS` override) are part of `vulkanModelKey`, so
   cached verdicts never mix different thresholds.

Runtime routing by sequence length (`vkSeqOnGPU` in `embedGPU`, `pooledGPU` and
`embedBatchGPU`): **once Vulkan is adopted at startup, every sequence within the
token cap runs on GPU by default** — including very short prompts whose raw GPU
wall latency is higher than CPU, because the goal is keeping the CPU free for
other applications rather than minimising single-short-query latency. Set
`MACLAW_QWEN3_TIER_CPU_ROUTE=1` to opt back into per-bucket routing by each
sequence's **own token count** (never its batch neighbours): only buckets passing
the speed gate (relative 0.5x or absolute GPU ms budget) and cosine floor run on
GPU, and below-floor sequences run on a bounded CPU worker pool that overlaps
the GPU chunks. The per-sequence token cap (`MACLAW_QWEN3_VULKAN_MAX_TOKENS`,
default `min(arenaRows, 1024)` = `1024` with the default 1024-row arena) and arena row cap still apply in both modes. Attention uses two-pass global-max softmax
(`attention.comp`) rather than online rescaling: Schraudolph `fast_exp` is not
multiplicative, so online `corr = fast_exp(m - mNew)` chains broke
`exp(a)*exp(b) == exp(a+b)` and drove long-context drift (old online shader cos on
Radeon 780M: 0.9990 at 64, 0.9976 at 128, 0.9878 at 192, 0.933 at 384). Two-pass
softmax computes `fast_exp(sc - globalMax)` once per key on both CPU and GPU, so
those errors cancel identically: measured cos is **1.0000000 from 32 through 512
tokens**, with GPU still 1.15x-1.63x faster than CPU. Over-cap sequences simply
run on CPU and never retire the healthy backend (`errVKRouteLimit` in `runVulkan`
skips retirement for length/arena refusals; only real forward errors/panics retire
it). When a real runtime failure retires Vulkan, `runVulkan` also caches a
process-lifetime **refusal** verdict in `vkProbeCache` for that `vulkanModelKey`,
so later embedder rebuilds (such as `LazyEmbedder` reloading after the 30-minute
idle unload) decline from cache without re-uploading 472 MB weights or re-running
the probe — CPU fallback stays stable for the process. An explicit off -> on
toggle (`ApplyAccel` -> `ResetVulkanProbe`) clears the refusal and re-probes once.

On a Ryzen 7 8745HS + Radeon 780M measured with this profile (default 0.5
threshold), a typical cold probe yielded roughly: `~17 tokens: 0.36x CPU`,
`~75 tokens: 0.96x`, `~165 tokens: 1.13x`. The startup **adoption gate** still
uses those bucket measurements (at least one bucket must pass relative 0.5x or
its absolute GPU ms budget, plus cosine), so weak GPUs that are slow in absolute
terms everywhere are still refused rather than adopted and then overloaded. The measured profile is stored in the cached `vulkanVerdict`
alongside the acceptance so reloads reuse both the verdict and the profile
without probing.

Metal uses the same shape of check (`metalSelfCheck`: both probe texts, finite
outputs, worst cosine >= 0.9999) before it is adopted. Metal is on by default
(`embed_hw_accel` on) and used for every `Embed`/`EmbedBatch`/pooled call once
adopted — it has a deliberately lenient absolute speed gate that refuses only
very slow GPUs: per-sequence GPU ms must fit `150 + 1.5 * segLen` ms on the
probe texts (`MACLAW_QWEN3_METAL_MAX_MS` overrides with a flat ms ceiling,
`0` disables the speed gate entirely so any numeric-passing Metal GPU is used).
Refusal logs `Metal disabled — very slow metal gpu ...` with measured ms/seq and
cpu/gpu ratio, and a timing line `Metal speed check: ...` is logged on pass. It then also runs `metalPooledSelfCheck` on
`forwardPooled` last+mean vectors against the CPU pooled reference (cos >= 0.999, mean != last guard); if only
that pooled check fails, plain Metal `Embed` stays on GPU and only pooled calls
fall back to CPU. `MACLAW_QWEN3_METAL_POOLED=0` disables Metal pooled.

`TestVulkanRejectsWrongBackend` exercises the gate with a deliberately corrupt
backend (zeroed, NaN, sign-flipped) and asserts the GPU is refused and the CPU
path still serves requests, so the gate cannot silently rot.

Observed on the reference hardware: `1.57x CPU speed: cpu 106.9ms vs vulkan
68.0ms`, stable across runs. The gate plus the ~450 MB weight upload add about
0.4–0.6 s to the one-time model load (663 ms CPU-only vs ~1.2 s with Vulkan).

The gate **verdict** (both refusals and acceptances) is cached per process for
one model + speed threshold (`vulkan_probe.go`, `vkProbeCache`). Later embedders
reuse a cached refusal without opening the device, and reuse a cached acceptance
without re-running the timed/numeric rounds — but still build their own Vulkan
device, weight arena and pipelines. Reusing the acceptance matters for idle
reloads of `LazyEmbedder`: previously every reload re-measured the machine, so a
noisy second probe dipping below 0.5 could silently drop a working GPU to CPU.
A runtime failure on an adopted backend evicts its cached acceptance
(`runVulkan`), so the next embedder probes fresh once; `ResetVulkanProbe()` and
an off→on toggle clear the whole cache. Low-memory, `MACLAW_QWEN3_VULKAN=0` and
hardware-acceleration-off checks run before cache lookup, so a cached acceptance
never overrides a current memory/preference refusal.

The persisted hardware-acceleration preference is honoured before any of this
runs: when it is off, the device is never opened, so no upload or probe cost is
paid. Turning the setting back on re-runs the whole probe.

A runtime failure or panic inside a Vulkan forward (`runVulkan` in
`qwen3_vk_fallback.go`, shared by `embedGPU` and `pooledGPU`) retires the backend
for that embedder via CAS and immediately serves the call on CPU. Synchronously
it records `GPUReason` (also surfaced in `GPUGate.Reason` and `Accel().Reason`)
and evicts any cached acceptance for the model; the actual release of weight
buffers, activation arena, pipelines and Vulkan device (`vg.shutdown()`) runs on
a background goroutine with panic recovery — so a sick driver inside
`vkDeviceWaitIdle` never stalls the user's CPU fallback result, while a caller
that still holds the old `vg` pointer safely fails `ensureRows` after release.
`GPUGate.Backend` stays set so `GPUAvailable` remains true and the settings
switch can retry. Off→on `ApplyAccel` also clears `vkSpeedProf` before re-probing
so a refusal never leaves a stale profile on the instance. `vulkanModelKey`
includes token/row caps, `MACLAW_VK_INT8_DOT`, `qwen3VKSinglePassMask`,
`tensor.Q8PISAName()` and `qwen3Q8PTwoPass` alongside model dims and
`MIN_RATIO`, so cached verdicts/profiles are never reused across different
kernel or CPU-ISA configurations in one process.

Across an idle unload of `LazyEmbedder` (default 30 min), `Accel()` now returns
the last observed instance pin rather than falling back to the NPU-only process
detect cache — which used to report `GPUAvailable: false` and disable the
hardware-acceleration switch in Settings on Vulkan-only machines once weights
were paged out. Toggling acceleration off while unloaded updates that cached pin
to CPU; the next load re-applies the preference.

A low-memory guard runs before the upload: the weight blob (495.7 MB for this
model) lives in host-visible device-local memory, which on an integrated GPU is
ordinary system RAM, so the backend is skipped when available memory cannot
hold it plus a 256 MB margin. `MACLAW_EMBED_MEM_GUARD=0` disables both this and
the CPU-side guard.

## Environment variables

| var | effect |
|---|---|
| `MACLAW_QWEN3_VULKAN=0` | disable the Vulkan backend entirely |
| `MACLAW_QWEN3_VULKAN_MIN_RATIO` | explicit speed-gate ratio override (unset by default: measured buckets use the absolute GPU ms budget `MACLAW_QWEN3_VULKAN_ABS_MAX_MS`; set explicitly to e.g. `0.5` for pure `cpu/gpu` ratio gating, `0` accepts any non-sentinel GPU that passed the numeric check, `999` forces refusal) |
| `MACLAW_QWEN3_VULKAN_ABS_MAX_MS` | per-sequence absolute GPU ms ceiling used to adopt measured speed buckets (default formula `80 + 0.8 * segLen` ms; `>0` = flat ms ceiling; `0` = disable budget and use `MACLAW_QWEN3_VULKAN_MIN_RATIO` only) |
| `MACLAW_QWEN3_VULKAN_MAX_ROWS` | activation arena / batch row cap (default `1024`, min `32`) |
| `MACLAW_QWEN3_VULKAN_MAX_TOKENS` | longest single sequence kept on the GPU (default = `min(MACLAW_QWEN3_VULKAN_MAX_ROWS, 1024)` = `1024` for the default `1024`-row arena; sequences above either cap run on CPU without retiring Vulkan) |
| `MACLAW_QWEN3_PREFIX_CPU_ROUTE=1` | opt into the latency-first cached-prefix CPU route for short role queries (default off: GPU-first to keep CPU free) |
| `MACLAW_VK_INT8_DOT=0` | do not enable `VK_KHR_shader_integer_dot_product` (use float matmul) |
| `MACLAW_VK_SINGLE_PASS` | opt-in single-sequence single-pass bitmask (QKV=1, Wo=2, GU=4, down=8; default `0` = all two-pass so single and packed vectors are bit-identical; e.g. `5` for single sequences >=20 rows; packed batches ignore it) |
| `MACLAW_QWEN3_TIER_CPU_ROUTE=1` | opt into per-bucket CPU offload of below-floor short sequences (default off: every sequence within `MACLAW_QWEN3_VULKAN_MAX_TOKENS` runs on GPU once Vulkan is adopted) |

The hardware-acceleration toggle (`embedding.SetHWAccelPreferred`) governs both
GPU backends: off releases the device (waiting for in-flight forwards, and
without ever opening it at load), and a real off→on transition on
`ApplyAccel(true)` drops the cached verdicts and re-runs the probe. Repeated
`ApplyAccel(true)` calls without an intervening off are idempotent: each
`NewQwen3Embedder` already ran `initBackends()` with the current
`HWAccelPreferred()`, so the redundant `ApplyAccel(true)` in GUI's `Load`
closure must not clear a fresh refusal and upload the weights to probe a second
time on every cold load and idle reload. Pinning a GPU on the wrong OS
(`MACLAW_EMBED_DEVICE=metal` off macOS, or `vulkan` outside Windows/Linux)
records an explicit platform reason in `GPUReason()` / `Accel().Reason` instead
of silently falling back to bare CPU SIMD. macOS/Metal behaves the same way but
has no speed gate — Apple GPUs are not the weak-GPU case this was built for.

CPU-side controls (unchanged): `MACLAW_EMBED_THREADS` caps the CPU worker count,
`MACLAW_Q8P_ISA` / `MACLAW_Q8P` select the int8 kernel.

## On-machine diagnostics

`embdoctor` prints everything needed to judge the backend on a specific
machine — cores and thread budget, ISA, the gate verdict with its measured
numbers, CPU-vs-GPU latency at several input lengths, and the memory footprint:

```bash
go run ./corelib/embedding/cmd/embdoctor -model ~/.maclaw/models/Qwen3-Embedding-0.6B-Q8_0.gguf
go run ./corelib/embedding/cmd/embdoctor -model … -json      # machine-readable
```

It measures the GPU first and then releases it with the hardware-acceleration
toggle, so both columns come from one process and one model load.

## Regenerating the shaders

SPIR-V is embedded so the shipped binary needs no shader compiler. After
editing a `.comp` file:

```bash
cd corelib/vk/shaders
python gen_shaders.py              # finds glslang on PATH
python gen_shaders.py /path/to/glslang   # or pass it explicitly
```

`glslang` (not `glslangValidator`) is required: the kernels use
`GL_EXT_shader_explicit_arithmetic_types_int8`, and Vulkan 1.1 SPIR-V is
emitted with `-V --target-env vulkan1.1`.

## Performance notes (things that actually mattered)

Three fixes account for almost the entire speedup (145 ms → 27 ms per forward):

1. **Shared-memory bank conflicts.** The weight tile was `shared float
   Wt[32][32]`: a 128-byte row stride, so every lane reading column `k` hit the
   same bank (32-way conflict). Padding to `[32][33]` fixed it.
2. **Weight offsets are absolute.** `wOff`/`sOff` are element offsets into the
   packed blob, not row indices. Multiplying them by `K` again read past the
   buffer and produced zeros.
3. **Descriptor sets are per buffer combination.** Vulkan reads descriptor
   contents at submit time, not at record time. Rebinding one set between
   recorded dispatches made every dispatch see the final binding (the whole
   forward produced zeros). `Pipeline.Bind` now caches one descriptor set per
   distinct buffer tuple.

Device selection requires the host-visible heap to hold the weight blob:
`NewDeviceWithMinHeap` skips any physical device whose heap is too small, so a
hybrid laptop falls back to the integrated GPU instead of failing on a discrete
GPU's small BAR heap.

The activation arena is allocated once at load (`MACLAW_QWEN3_VULKAN_MAX_ROWS`,
1024 rows by default, ~82 MB including quantisation buffers and never reallocated: releasing and recreating
mapped buffers while the driver still referenced them crashed the AMD driver
inside `vkCreateBuffer`, even with `vkDeviceWaitIdle` and correct
destroy-before-free ordering in place. A forward that would need more rows is
rejected and the CPU path serves it, which is why batch packing is capped at
the same row count.

Single sequences above `MACLAW_QWEN3_VULKAN_MAX_TOKENS` (default
`min(MACLAW_QWEN3_VULKAN_MAX_ROWS, 1024)` — 512 with the default arena — or the
arena row cap itself if smaller) run on the CPU. With the
two-pass global-max softmax kernel, measured GPU/CPU cosine on the reference
machine is 1.0000000 at 64, 192, 384 and 512 tokens (the earlier 192 cap existed
to bound online-softmax `corr` rescaling drift, which two-pass softmax removed).
Raising `MACLAW_QWEN3_VULKAN_MAX_TOKENS` past the arena row count without also
raising `MACLAW_QWEN3_VULKAN_MAX_ROWS` cannot run those longer sequences on GPU:
the arena bound routes them back to CPU cleanly.

The Vulkan attention kernel now computes each Q·K dot once per 16-key tile
instead of once per output thread (which repeated the whole 128-d dot 128
times), and reduces shared-memory barriers to two per 16-key tile. Pure
`g.forward` medians on Ryzen 7 8745HS + Radeon 780M (interleaved measurement
without CPU-matmul worker spin):

| tokens | before | after | speedup |
|---|---:|---:|---:|
| 8 | 31.95 ms | 32.43 ms | 0.99x |
| 32 | 45.16 ms | 34.97 ms | 1.29x |
| 64 | 99.95 ms | 59.55 ms | 1.68x |
| 128 | 255.10 ms | 118.40 ms | 2.15x |
| 192 | 483.46 ms | 178.51 ms | 2.71x |

An 8-segment packed forward (80 rows total) moved from 92.17 to 86.50 ms on
the same run, so short packed batches are not regressed by the extra barriers.

In a bulk batch, sequences that exceed `MACLAW_QWEN3_VULKAN_MAX_TOKENS` run on
CPU (and, only with `MACLAW_QWEN3_TIER_CPU_ROUTE=1`, so do sequences in a
below-floor bucket); the rest run on GPU in packed arena-sized chunks. CPU and GPU work overlap. CPU-bound items are handled
by `computeCPUBatchItems` (`qwen3_metal.go`) on two concurrent tracks inside a
bounded share of `EmbedThreads()`:

- **Short computed suffixes (`seq ≤ 16`, `MACLAW_QWEN3_PACKED_BATCH` on and Q8P
  weights)** are grouped into packed CPU forwards (`forwardPacked`, group caps
  `totalRows ≤ 256`, `sumLen ≤ 512`, pooled scratch). One weight stream per layer
  serves many short segments instead of each item streaming the 472 MB weights
  alone (`planCPUBatchItems` guarantees disjoint, exact-once index coverage; a
  single-item group goes to the worker pool). Per-item results are identical to
  single `Embed` (verified cos = 1.00000000). Any packed error/panic falls back
  per item to `embedLongCPUTokens`.
- **Longer CPU suffixes and leftover single items** run `embedLongCPUTokens` on a
  bounded worker pool using the already-tokenised `ids` (no second BPE pass and
  no per-item `inflight`/failed-GPU detour), with per-item panic isolation.

Before any model is loaded, hosts' `GetEmbedAccelInfo` fallback also reports
`GPUAvailable: true` on machines with a usable Vulkan physical device
(`ProbeVulkanHardware`: opens a minimal device with ≥512 MB host-visible heap
once per process and closes it immediately, cached until `ResetVulkanProbe`;
macOS reports true for Metal). `Backend` still stays `cpu-simd` until a live
model actually adopts Vulkan.

Also required: `vkGetDeviceProcAddr` (not `vkGetInstanceProcAddr`) for device
commands — the AMD loader returns NULL for `vkCreateComputePipeline` through the
instance path — and `vkCreateComputePipelines` (plural) as the primary entry
point.

Tried and rejected, with measurements on the reference hardware:

- a 64-wide N tile — register pressure made it ~30% slower;
- packing two M-tiles per workgroup so one dequantised weight tile serves 64
  rows — 512 rows took 525 ms vs 428 ms for one tile; the extra accumulators
  and the second barrier per K block cost more than the halved weight traffic;
- electing a non-device-local host-visible memory type — no measurable gain on
  UMA.

Per-row forward cost is ~0.85 ms from 32 rows upward, so the kernel is not
purely weight-bandwidth-bound: issue rate and the per-K-block barriers
dominate once the grid is large enough to fill the GPU.

## Known limits


- Head dim is fixed at 128 and the model must be Qwen3-Embedding; anything else
  falls back to the CPU.
- Windows and Linux only; macOS uses Metal (which also supports pooled last+mean via `forwardPooled` once its pooled self-check passes).
- No GPU prefix KV cache: role prompts outside the CPU prefix route's length /
  worker gates still recompute the instruction prefix on Vulkan (see Pooling).
