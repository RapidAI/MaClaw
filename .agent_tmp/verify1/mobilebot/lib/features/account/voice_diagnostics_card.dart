/// 诊断卡片：本地语音引擎的实测数据。
///
/// 这是「先测再优化」的可见一半：手机不说出一次推理花了多久，所有关于
/// 「本地更快」的说法都只是猜测。数字来自引擎写入的同一个存储，重启之后
/// 还在；没有数据时说清楚没有，而不是显示一个假的零。
library;

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/locale.dart';
import '../../core/theme.dart';
import '../../core/voice_metrics.dart';

class VoiceDiagnosticsCard extends ConsumerWidget {
  const VoiceDiagnosticsCard({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
    final metrics = ref.watch(voiceMetricsProvider);
    return ValueListenableBuilder<int>(
      valueListenable: metrics.revision,
      builder: (context, _, _) {
        final asr = metrics.lastAsr;
        final tts = metrics.lastTts;
        if (asr == null && tts == null) {
          return Card(
            key: const ValueKey('vs-diag-empty-card'),
            child: Padding(
              padding: const EdgeInsets.all(AppSpacing.lg),
              child: Text(
                context.S.vsDiagEmpty,
                key: const ValueKey('vs-diag-empty'),
                style: theme.textTheme.bodySmall?.copyWith(
                  color: theme.colorScheme.onSurfaceVariant,
                ),
              ),
            ),
          );
        }
        return Card(
          key: const ValueKey('vs-diag-card'),
          child: Padding(
            padding: const EdgeInsets.all(AppSpacing.lg),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                if (asr != null)
                  _group(theme, context.S.vsAsr, [
                    _row(
                      theme,
                      context.S.vsDiagRtf,
                      asr.rtf == null ? '—' : asr.rtf!.toStringAsFixed(2),
                    ),
                    _row(theme, context.S.vsDiagInfer, '${asr.inferMs} ms'),
                    _row(
                      theme,
                      context.S.vsDiagBackend,
                      asr.accel.isEmpty
                          ? asr.backend
                          : '${asr.backend} · ${asr.accel}',
                    ),
                  ]),
                if (tts != null)
                  _group(theme, context.S.vsTts, [
                    _row(theme, context.S.vsDiagReady, '${tts.readyMs} ms'),
                    _row(
                      theme,
                      context.S.vsDiagSpeed,
                      tts.charsPerSecond == null
                          ? '—'
                          : tts.charsPerSecond!.toStringAsFixed(1),
                    ),
                    _row(
                      theme,
                      context.S.vsDiagBackend,
                      tts.accel.isEmpty
                          ? tts.backend
                          : '${tts.backend} · ${tts.accel}',
                    ),
                  ]),
                const SizedBox(height: AppSpacing.sm),
                Align(
                  alignment: Alignment.centerRight,
                  child: TextButton(
                    key: const ValueKey('vs-diag-clear'),
                    onPressed: () => metrics.clear(),
                    child: Text(context.S.vsDiagClear),
                  ),
                ),
              ],
            ),
          ),
        );
      },
    );
  }

  /// One group of measurements, under the engine it belongs to.
  Widget _group(ThemeData theme, String title, List<Widget> rows) => Column(
    crossAxisAlignment: CrossAxisAlignment.stretch,
    children: [
      Text(title, style: theme.textTheme.labelMedium),
      const SizedBox(height: AppSpacing.xs),
      ...rows,
      const SizedBox(height: AppSpacing.sm),
    ],
  );

  /// One measurement: what it is on the left, what it measured on the right.
  Widget _row(ThemeData theme, String label, String value) => Padding(
    padding: const EdgeInsets.symmetric(vertical: 2),
    child: Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Expanded(
          child: Text(
            label,
            style: theme.textTheme.bodySmall?.copyWith(
              color: theme.colorScheme.onSurfaceVariant,
            ),
          ),
        ),
        const SizedBox(width: AppSpacing.sm),
        Text(
          value,
          style: theme.textTheme.bodySmall?.copyWith(
            // The numbers line up in a column only with equal-width digits.
            fontFeatures: const [FontFeature.tabularFigures()],
          ),
        ),
      ],
    ),
  );
}
