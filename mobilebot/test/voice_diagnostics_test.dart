import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/voice_engine.dart';
import 'package:mobilebot/core/voice_metrics.dart';
import 'package:mobilebot/features/account/voice_diagnostics_card.dart';

import 'l10n_test_helper.dart';

/// The card under test, with the metrics of the test in place.
Widget _host(VoiceMetrics metrics) => ProviderScope(
  overrides: [voiceMetricsProvider.overrideWithValue(metrics)],
  child: l10nApp(child: const Scaffold(body: VoiceDiagnosticsCard())),
);

void main() {
  testWidgets('without samples the card says so', (tester) async {
    await tester.pumpWidget(_host(VoiceMetrics()));
    expect(find.byKey(const ValueKey('vs-diag-empty')), findsOneWidget);
    expect(find.byKey(const ValueKey('vs-diag-card')), findsNothing);
  });

  testWidgets('the card shows what the engine measured', (tester) async {
    final metrics = VoiceMetrics();
    metrics.recordAsr(audioMs: 1000, inferMs: 280, backend: 'sensevoice');
    metrics.recordTts(
      chars: 60,
      inferMs: 2000,
      readyMs: 420,
      backend: 'kokoro',
      accel: 'neon',
    );
    await tester.pumpWidget(_host(metrics));
    expect(find.byKey(const ValueKey('vs-diag-card')), findsOneWidget);
    expect(find.byKey(const ValueKey('vs-diag-empty')), findsNothing);
    // The real-time factor, the inference and the first clip.
    expect(find.text('0.28'), findsOneWidget);
    expect(find.text('280 ms'), findsOneWidget);
    expect(find.text('420 ms'), findsOneWidget);
    // The synthesis speed: 60 characters in 2 seconds.
    expect(find.text('30.0'), findsOneWidget);
    expect(find.text('sensevoice'), findsOneWidget);
    // The synthesis names its own path too.
    expect(find.text('kokoro · neon'), findsOneWidget);
  });

  testWidgets('the clear button forgets the samples', (tester) async {
    final metrics = VoiceMetrics();
    metrics.recordAsr(audioMs: 1000, inferMs: 280, backend: 'sensevoice');
    await tester.pumpWidget(_host(metrics));
    expect(find.byKey(const ValueKey('vs-diag-card')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('vs-diag-clear')));
    await tester.pump();
    expect(find.byKey(const ValueKey('vs-diag-empty')), findsOneWidget);
    expect(metrics.samples, isEmpty);
  });

  test('the strip names the engine that is live', () {
    expect(
      voiceEngineLabels(
        asr: AsrEngine.system,
        tts: TtsEngine.system,
        asrSystem: '系统识别',
        asrLocal: '本地识别',
        ttsSystem: '系统音色',
      ),
      (asr: '系统识别', tts: '系统音色'),
    );
    expect(
      voiceEngineLabels(
        asr: AsrEngine.local,
        tts: TtsEngine.kokoro,
        asrSystem: '系统识别',
        asrLocal: '本地识别',
        ttsSystem: '系统音色',
      ),
      (asr: '本地识别', tts: 'Kokoro'),
    );
  });

  test('the strip carries the accelerator of the last recognition', () {
    expect(
      voiceEngineLabels(
        asr: AsrEngine.local,
        tts: TtsEngine.kokoro,
        asrSystem: '系统识别',
        asrLocal: '本地识别',
        ttsSystem: '系统音色',
        accel: 'npu',
      ),
      (asr: '本地识别 · npu', tts: 'Kokoro'),
    );
  });

  test('the strip carries the path of the last synthesis', () {
    expect(
      voiceEngineLabels(
        asr: AsrEngine.local,
        tts: TtsEngine.kokoro,
        asrSystem: '系统识别',
        asrLocal: '本地识别',
        ttsSystem: '系统音色',
        accel: 'npu',
        ttsAccel: 'neon',
      ),
      (asr: '本地识别 · npu', tts: 'Kokoro · neon'),
    );
  });
}
