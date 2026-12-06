import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/voice_engine.dart';
import 'package:mobilebot/core/voice_metrics.dart';
import 'package:mobilebot/features/assistant/assistant_engine_strip.dart';

import 'l10n_test_helper.dart';

/// The strip under test, with the metrics of the test in place.
Widget _host(VoiceMetrics metrics, {required AsrEngine asr, required TtsEngine tts}) =>
    ProviderScope(
      overrides: [voiceMetricsProvider.overrideWithValue(metrics)],
      child: l10nApp(
        child: Scaffold(body: AssistantEngineStrip(asr: asr, tts: tts)),
      ),
    );

void main() {
  testWidgets('the strip names the local engines', (tester) async {
    await tester.pumpWidget(
      _host(
        VoiceMetrics(),
        asr: AsrEngine.local,
        tts: TtsEngine.kokoro,
      ),
    );
    expect(find.byKey(const ValueKey('assistant-engine-strip')), findsOneWidget);
    expect(find.text('本地识别'), findsOneWidget);
    expect(find.text('Kokoro'), findsOneWidget);
  });

  testWidgets('the strip names the system engines', (tester) async {
    await tester.pumpWidget(
      _host(
        VoiceMetrics(),
        asr: AsrEngine.system,
        tts: TtsEngine.system,
      ),
    );
    expect(find.text('系统识别'), findsOneWidget);
    expect(find.text('系统音色'), findsOneWidget);
    expect(find.text('本地识别'), findsNothing);
  });

  testWidgets('the strip carries the accelerator of the last recognition', (tester) async {
    final metrics = VoiceMetrics();
    metrics.recordAsr(
      audioMs: 1000,
      inferMs: 280,
      backend: 'sensevoice',
      accel: 'npu',
    );
    await tester.pumpWidget(
      _host(metrics, asr: AsrEngine.local, tts: TtsEngine.kokoro),
    );
    expect(find.text('本地识别 · npu'), findsOneWidget);
    expect(find.text('本地识别'), findsNothing);
  });

  testWidgets('the strip carries the path of the last synthesis', (tester) async {
    final metrics = VoiceMetrics();
    metrics.recordTts(
      chars: 60,
      inferMs: 2000,
      readyMs: 420,
      backend: 'kokoro',
      accel: 'npu',
    );
    await tester.pumpWidget(
      _host(metrics, asr: AsrEngine.local, tts: TtsEngine.kokoro),
    );
    expect(find.text('Kokoro · npu'), findsOneWidget);
    expect(find.text('Kokoro'), findsNothing);
  });
}
