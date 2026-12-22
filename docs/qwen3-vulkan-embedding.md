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
| `matmul_i8dot2` | two-pass projections on supported GPUs (Wo / down by default, all four for packed batches) | one weight load per block, two signed `dotPacked4x8EXT` terms, no runtime branch |
| `matmul_i8dot1` | single-pass projections on supported GPUs (QKV / gate+up by default) | one weight load per block, one `dotPacked4x8EXT` pass per sub-block, explicit `fma`, no residual reads |
| `rmsnorm_rows` | pre-attention and pre-FFN norm | one workgroup per row, cooperative reduction |
| `qk_norm_rope` | per-head Q/K RMSNorm + NeoX RoPE | in place on the packed QKV buffer |
| `attention` | causal GQA attention | one workgroup per (row, head), online softmax, one read of K/V |
| `silu_mul` | SiLU(gate)·up | collapses the concatenated gate/up output |

Q, K, V and gate/up are concatenated into single weight matrices at load, so
each becomes one dispatch instead of two or three. The last-token hidden state
is the only output (`forward` returns it raw; the caller applies the output
norm), matching the Metal backend's contract.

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
`VK_KHR_shader_integer_dot_product`, projections with ≥40 total rows can use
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
when the forward has at least 40 total rows (the measured crossover); below 40
rows the original float kernel runs bit-for-bit unchanged. Startup self-check
still enforces cos ≥ 0.999 before the backend is adopted.

For **single-sequence forwards** (including single-input `forwardPooled`),
which projections get a second term is controlled by a 4-bit mask: QKV = 1,
Wo = 2, gate/up = 4, FFN-down = 8. **Default is `5` (QKV + gate/up single-pass;
Wo + down keep two residual terms)**. `MACLAW_VK_SINGLE_PASS` overrides this
single-sequence mask at process start (`0` = all four projections two-pass,
`15` = all four single-pass); values outside 0..15 are ignored. **Packed
batches (`len(seqs) > 1`) always use all-two-pass**, so packed batch
vectors and batch paths stay unchanged.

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
quantisation buffers cost ~3.54 MB on the default 512-row arena (arena total
~41.3 MB). The float fallback also keeps the cache-friendlier X=M/Y=N workgroup
scheduling.

The table above used the all-two-pass baseline (`MACLAW_VK_SINGLE_PASS=0`,
cos vs float 0.9999998–1.0000000). The default mixed mask was chosen by scanning
all 16 masks: full single-pass (15) was fast but dropped worst validation cos
to 0.9885, while mask 5 kept 0.99963 and won over masks 1/3/8 on speed. Measured
interleaved speedups **of mask 5 over all-two int8** on Radeon 780M (not over
the float kernel):

| input | all-two int8 | default mix | speedup vs all-two |
|---|---:|---:|---:|
| 40-token single | 50.06 ms | 42.52 ms | 1.18x |
| 64-token single | 52.53 ms | 45.68 ms | 1.15x |
| 96-token single | 72.97 ms | 63.33 ms | 1.15x |
| 128-token single | 103.18 ms | 88.73 ms | 1.16x |
| 192-token single | 161.26 ms | 138.23 ms | 1.17x |
| pooled last+mean, 96 tokens | 82.44 ms | 74.00 ms | 1.11x |

In that run, mask 5 vs all-two cosines were 0.99980–0.99991. Because only
single-sequence calls use the mix and packed batches always use all-two,
packed batch vectors are unchanged; a single mix vs an all-two vector has
cos ~0.9998–0.9999, and determinism within a path is bit-exact.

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

The GPU path is kept despite being slower in wall time: this runs on every
message, and the point of the backend is to stop pegging four cores for 67 ms
each time. A machine where latency matters more than CPU load can set
`MACLAW_VULKAN=0`.

The asymmetry behind the numbers: the CPU path reuses a cached prefix sum and
only forwards the suffix rows, while the Vulkan forward recomputes the whole
sequence every call. Caching per-layer prefix K/V on the device would close the
gap (roughly 100 → 40 ms at this prefix length) but is not implemented.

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
3. keep the GPU when `cpuTime / gpuTime >= 0.5` (Vulkan may be at most 2x slower
   than the CPU). Otherwise release the device and log why.

Metal uses the same shape of check (`metalSelfCheck`: both probe texts, finite
outputs, worst cosine >= 0.9999) before it is adopted.

`TestVulkanRejectsWrongBackend` exercises the gate with a deliberately corrupt
backend (zeroed, NaN, sign-flipped) and asserts the GPU is refused and the CPU
path still serves requests, so the gate cannot silently rot.

Observed on the reference hardware: `1.57x CPU speed: cpu 106.9ms vs vulkan
68.0ms`, stable across runs. The gate plus the ~450 MB weight upload add about
0.4–0.6 s to the one-time model load (663 ms CPU-only vs ~1.2 s with Vulkan).

The persisted hardware-acceleration preference is honoured before any of this
runs: when it is off, the device is never opened, so no upload or probe cost is
paid. Turning the setting back on re-runs the whole probe.

A low-memory guard runs before the upload: the weight blob (495.7 MB for this
model) lives in host-visible device-local memory, which on an integrated GPU is
ordinary system RAM, so the backend is skipped when available memory cannot
hold it plus a 256 MB margin. `MACLAW_EMBED_MEM_GUARD=0` disables both this and
the CPU-side guard.

## Environment variables

| var | effect |
|---|---|
| `MACLAW_QWEN3_VULKAN=0` | disable the Vulkan backend entirely |
| `MACLAW_QWEN3_VULKAN_MIN_RATIO` | speed gate threshold (default `0.5`; `0` accepts any GPU that passed the numeric check) |
| `MACLAW_QWEN3_VULKAN_MAX_ROWS` | activation arena / batch row cap (default `512`, min `32`) |
| `MACLAW_QWEN3_VULKAN_MAX_TOKENS` | longest single sequence kept on the GPU (default `192`) |

The hardware-acceleration toggle (`embedding.SetHWAccelPreferred`) governs both
GPU backends: off releases the device (waiting for in-flight forwards, and
without ever opening it at load), on re-runs the probe. macOS/Metal behaves the
same way but has no speed gate — Apple GPUs are not the weak-GPU case this was
built for.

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
512 rows by default, ~35 MB) and never reallocated: releasing and recreating
mapped buffers while the driver still referenced them crashed the AMD driver
inside `vkCreateBuffer`, even with `vkDeviceWaitIdle` and correct
destroy-before-free ordering in place. A forward that would need more rows is
rejected and the CPU path serves it, which is why batch packing is capped at
the same row count.

Single sequences above `MACLAW_QWEN3_VULKAN_MAX_TOKENS` (default 192) also run
on the CPU. The GPU loses on long text because the 32-row matmul tile makes
every extra 32 rows re-read the whole weight blob, and attention grows
quadratically. Measured p50 on the reference hardware (4 embed threads):

| tokens | CPU | Vulkan | CPU/GPU |
|---|---|---|---|
| 33 | 96 ms | 36 ms | 2.67x |
| 65 | 207 ms | 169 ms | 1.22x |
| 131 | 481 ms | 452 ms | 1.06x |
| 200 | 730 ms | 756 ms | 0.97x |
| 380 | 1045 ms | 1754 ms | 0.60x |

The cap is the crossover: up to ~190 tokens the GPU is at least as fast and
uses a fraction of the CPU, further out it only costs latency.

In a bulk batch, only the long texts are routed to the CPU; the rest still use
the GPU.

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
- Windows and Linux only; macOS uses Metal (which has no pooled path yet).
- No GPU prefix KV cache: the pooled intent path recomputes the fixed
  instruction prefix on every call, so it trades wall-clock latency for CPU
  (see Pooling).
