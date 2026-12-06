/// 语音设置页的「硬件加速」开关。
///
/// 这一段独立出来，是因为它在有本地引擎的设备上才有意义——没有引擎的
/// 设备上它只会给一个不存在的东西起名字。
library;

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/locale.dart';
import '../../core/theme.dart';
import '../../core/voice_engine.dart';
import '../../core/voice_metrics.dart';

class VoiceAccelSwitch extends ConsumerWidget {
  const VoiceAccelSwitch({
    super.key,
    required this.value,
    this.onChanged,
    this.asr = AsrEngine.system,
    this.tts = TtsEngine.system,
  });

  /// The choice right now.
  final AsrAccel value;

  /// Applies a new choice. Null disables the switch.
  final ValueChanged<AsrAccel>? onChanged;

  /// The engines in play.
  ///
  /// Only the local ones have an accelerator to promise, so only they are
  /// held to the "NPU" choice.
  final AsrEngine asr;
  final TtsEngine tts;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
    final metrics = ref.watch(voiceMetricsProvider);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text(context.S.vsAccelTitle, style: theme.textTheme.labelMedium),
        const SizedBox(height: AppSpacing.xs),
        SegmentedButton<AsrAccel>(
          segments: [
            ButtonSegment(
              value: AsrAccel.auto,
              label: Text(context.S.vsAccelAuto),
            ),
            ButtonSegment(
              value: AsrAccel.cpu,
              label: Text(context.S.vsAccelCpu),
            ),
            ButtonSegment(
              value: AsrAccel.npu,
              label: Text(context.S.vsAccelNpu),
            ),
          ],
          selected: {value},
          onSelectionChanged: onChanged == null
              ? null
              : (v) => onChanged!(v.first),
        ),
        _note(context, theme, metrics),
      ],
    );
  }

  /// The line under the switch.
  ///
  /// Two things can be said here: the graph is still compiling in the
  /// background, or the accelerator did not take effect even though the
  /// person asked for it. "NPU" is a promise: when it does not take
  /// effect, the person has to be told, or the switch is a lie. The
  /// backend the engine really used comes from the last measurement.
  Widget _note(BuildContext context, ThemeData theme, VoiceMetrics metrics) {
    return ValueListenableBuilder<int>(
      valueListenable: metrics.revision,
      builder: (context, _, _) {
        // The graph is compiling in the background: the phone is working on
        // it and the recognition runs on the CPU meanwhile. Nothing is
        // asked of the person here.
        if (metrics.npuState == 'compiling' && asr == AsrEngine.local) {
          return Padding(
            padding: const EdgeInsets.only(top: AppSpacing.xs),
            child: Text(
              context.S.vsNpuCompiling,
              key: const ValueKey('vs-npu-compiling'),
              style: theme.textTheme.bodySmall?.copyWith(
                color: theme.colorScheme.onSurfaceVariant,
              ),
            ),
          );
        }
        if (value != AsrAccel.npu) return const SizedBox.shrink();
        // The switch speaks for both local engines, so both are held to it:
        // the recognition model and the voice model each name the path they
        // really ran on.
        final backends = <String>[];
        if (asr == AsrEngine.local) {
          final a = metrics.lastAsr?.accel ?? '';
          if (a.isNotEmpty && a != 'npu') backends.add(a);
        }
        if (tts == TtsEngine.kokoro) {
          final t = metrics.lastTts?.accel ?? '';
          if (t.isNotEmpty && t != 'npu') backends.add(t);
        }
        if (backends.isEmpty) return const SizedBox.shrink();
        return Padding(
          padding: const EdgeInsets.only(top: AppSpacing.xs),
          child: Text(
            context.S.vsAccelNpuNotActive(backends.join(', ')),
            key: const ValueKey('vs-accel-note'),
            style: theme.textTheme.bodySmall?.copyWith(
              color: theme.colorScheme.error,
            ),
          ),
        );
      },
    );
  }
}
