/// 助手页顶部的后端标签条：这一页正在用哪些引擎。
///
/// 本地引擎是端侧加速的落点，所以页面要说清楚用的是哪一个。这条标签只
/// 在设备真的能跑本地引擎时出现——没有本地引擎的设备上，它只是在给一个
/// 不存在的东西起名字。
///
/// 加速器（NPU / Metal / cpu-i8mm…）来自最近一次本地识别：新旧库都在跑
/// 的时候，老的那份只是不知道，而「不知道」不是「没有」。
library;

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/locale.dart';
import '../../core/theme.dart';
import '../../core/ui_kit.dart';
import '../../core/voice_engine.dart';
import '../../core/voice_metrics.dart';

class AssistantEngineStrip extends ConsumerWidget {
  const AssistantEngineStrip({super.key, required this.asr, required this.tts});

  /// The engine that recognizes the speech.
  final AsrEngine asr;

  /// The engine that reads the reply out.
  final TtsEngine tts;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final metrics = ref.watch(voiceMetricsProvider);
    return ValueListenableBuilder<int>(
      valueListenable: metrics.revision,
      builder: (context, _, _) {
        final accel = metrics.lastAsr?.accel ?? '';
        final ttsAccel = metrics.lastTts?.accel ?? '';
        final labels = voiceEngineLabels(
          asr: asr,
          tts: tts,
          asrSystem: context.S.vsAsrSystem,
          asrLocal: context.S.asstEngineLocal,
          ttsSystem: context.S.vsTtsSystem,
          accel: accel,
          ttsAccel: ttsAccel,
        );
        final local = asr == AsrEngine.local;
        final kokoro = tts == TtsEngine.kokoro;
        return Padding(
          key: const ValueKey('assistant-engine-strip'),
          padding: const EdgeInsets.fromLTRB(12, 8, 12, 0),
          child: Row(
            children: [
              AppBadge(
                key: const ValueKey('assistant-asr-badge'),
                label: labels.asr,
                icon: local
                    ? Icons.memory_rounded
                    : Icons.settings_voice_rounded,
                color: local ? scheme.primary : scheme.onSurfaceVariant,
              ),
              const SizedBox(width: AppSpacing.sm),
              AppBadge(
                key: const ValueKey('assistant-tts-badge'),
                label: labels.tts,
                icon: Icons.graphic_eq_rounded,
                color: kokoro ? scheme.primary : scheme.onSurfaceVariant,
              ),
            ],
          ),
        );
      },
    );
  }
}
