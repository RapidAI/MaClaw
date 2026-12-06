import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/voice_engine.dart';
import 'package:mobilebot/core/voice_metrics.dart';
import 'package:mobilebot/features/account/voice_accel_switch.dart';

import 'l10n_test_helper.dart';

/// The switch under test, with the metrics of the test in place.
Widget _host(
  VoiceMetrics metrics, {
  required AsrAccel value,
  ValueChanged<AsrAccel>? onChanged,
  AsrEngine asr = AsrEngine.system,
  TtsEngine tts = TtsEngine.system,
}) =>
    ProviderScope(
      overrides: [voiceMetricsProvider.overrideWithValue(metrics)],
      child: l10nApp(
        child: Scaffold(
          body: Padding(
            padding: const EdgeInsets.all(16),
            child: VoiceAccelSwitch(
              value: value,
              onChanged: onChanged,
              asr: asr,
              tts: tts,
            ),
          ),
        ),
      ),
    );

void main() {
  testWidgets('the switch offers the three choices', (tester) async {
    await tester.pumpWidget(
      _host(VoiceMetrics(), value: AsrAccel.auto, onChanged: (_) {}),
    );
    expect(find.text('硬件加速'), findsOneWidget);
    expect(find.text('自动'), findsOneWidget);
    expect(find.text('CPU'), findsOneWidget);
    expect(find.text('NPU'), findsOneWidget);
  });

  testWidgets('picking a choice hands it over', (tester) async {
    AsrAccel? picked;
    await tester.pumpWidget(
      _host(
        VoiceMetrics(),
        value: AsrAccel.auto,
        onChanged: (v) => picked = v,
      ),
    );
    await tester.tap(find.text('NPU'));
    await tester.pump();
    expect(picked, AsrAccel.npu);
  });

  testWidgets('a disabled switch hands nothing over', (tester) async {
    await tester.pumpWidget(_host(VoiceMetrics(), value: AsrAccel.auto));
    expect(tester.widget<SegmentedButton<AsrAccel>>(
      find.byType(SegmentedButton<AsrAccel>),
    ).onSelectionChanged, isNull);
  });

  testWidgets('the note says when the NPU did not take effect', (tester) async {
    final metrics = VoiceMetrics();
    metrics.recordAsr(
      audioMs: 1000,
      inferMs: 280,
      backend: 'sensevoice',
      accel: 'cpu-i8mm',
    );
    await tester.pumpWidget(
      _host(metrics, value: AsrAccel.npu, onChanged: (_) {}, asr: AsrEngine.local),
    );
    expect(find.byKey(const ValueKey('vs-accel-note')), findsOneWidget);
    expect(find.textContaining('cpu-i8mm'), findsOneWidget);
  });

  testWidgets('the note stays away when the NPU is in use', (tester) async {
    final metrics = VoiceMetrics();
    metrics.recordAsr(
      audioMs: 1000,
      inferMs: 280,
      backend: 'sensevoice',
      accel: 'npu',
    );
    await tester.pumpWidget(
      _host(metrics, value: AsrAccel.npu, onChanged: (_) {}, asr: AsrEngine.local),
    );
    expect(find.byKey(const ValueKey('vs-accel-note')), findsNothing);
  });

  testWidgets('the note holds the voice model to the promise too', (tester) async {
    // The switch speaks for both local engines: the recognition model is on
    // the NPU, the voice model is not — that has to be said.
    final metrics = VoiceMetrics();
    metrics.recordAsr(
      audioMs: 1000,
      inferMs: 280,
      backend: 'sensevoice',
      accel: 'npu',
    );
    metrics.recordTts(
      chars: 60,
      inferMs: 2000,
      readyMs: 420,
      backend: 'kokoro',
      accel: 'neon',
    );
    await tester.pumpWidget(
      _host(
        metrics,
        value: AsrAccel.npu,
        onChanged: (_) {},
        asr: AsrEngine.local,
        tts: TtsEngine.kokoro,
      ),
    );
    expect(find.byKey(const ValueKey('vs-accel-note')), findsOneWidget);
    expect(find.textContaining('neon'), findsOneWidget);
  });

  testWidgets('the note stays away when both engines are on the NPU', (tester) async {
    final metrics = VoiceMetrics();
    metrics.recordAsr(
      audioMs: 1000,
      inferMs: 280,
      backend: 'sensevoice',
      accel: 'npu',
    );
    metrics.recordTts(
      chars: 60,
      inferMs: 2000,
      readyMs: 420,
      backend: 'kokoro',
      accel: 'npu',
    );
    await tester.pumpWidget(
      _host(
        metrics,
        value: AsrAccel.npu,
        onChanged: (_) {},
        asr: AsrEngine.local,
        tts: TtsEngine.kokoro,
      ),
    );
    expect(find.byKey(const ValueKey('vs-accel-note')), findsNothing);
  });

  testWidgets('the system engines are not held to the promise', (tester) async {
    // The platform recognizer has no accelerator, so it cannot break the
    // promise — and a stale sample of an earlier local run must not start
    // an accusation.
    final metrics = VoiceMetrics();
    metrics.recordAsr(
      audioMs: 1000,
      inferMs: 280,
      backend: 'sensevoice',
      accel: 'cpu-i8mm',
    );
    await tester.pumpWidget(
      _host(metrics, value: AsrAccel.npu, onChanged: (_) {}),
    );
    expect(find.byKey(const ValueKey('vs-accel-note')), findsNothing);
  });

  testWidgets('the note says when the graph is compiling', (tester) async {
    // The compile runs in the background now: the phone is working on it
    // and the recognition runs on the CPU meanwhile. The person has to be
    // told that it is working, not left wondering.
    final metrics = VoiceMetrics();
    metrics.setNpuState('compiling');
    await tester.pumpWidget(
      _host(
        metrics,
        value: AsrAccel.auto,
        onChanged: (_) {},
        asr: AsrEngine.local,
      ),
    );
    expect(find.byKey(const ValueKey('vs-npu-compiling')), findsOneWidget);
    expect(find.textContaining('编译'), findsOneWidget);
    // The promise note is not shown at the same time: the graph is not
    // done yet, so it has neither taken effect nor failed.
    expect(find.byKey(const ValueKey('vs-accel-note')), findsNothing);
  });

  testWidgets('the compiling note goes away when the compile is over', (
    tester,
  ) async {
    final metrics = VoiceMetrics();
    metrics.setNpuState('compiling');
    await tester.pumpWidget(
      _host(
        metrics,
        value: AsrAccel.auto,
        onChanged: (_) {},
        asr: AsrEngine.local,
      ),
    );
    expect(find.byKey(const ValueKey('vs-npu-compiling')), findsOneWidget);

    metrics.setNpuState('ready');
    await tester.pump();
    expect(find.byKey(const ValueKey('vs-npu-compiling')), findsNothing);
  });

  testWidgets('the system recognizer has no graph to compile', (tester) async {
    final metrics = VoiceMetrics();
    metrics.setNpuState('compiling');
    await tester.pumpWidget(
      _host(metrics, value: AsrAccel.auto, onChanged: (_) {}),
    );
    expect(find.byKey(const ValueKey('vs-npu-compiling')), findsNothing);
  });

  testWidgets('auto does not promise an NPU', (tester) async {
    final metrics = VoiceMetrics();
    metrics.recordAsr(
      audioMs: 1000,
      inferMs: 280,
      backend: 'sensevoice',
      accel: 'cpu-i8mm',
    );
    await tester.pumpWidget(
      _host(
        metrics,
        value: AsrAccel.auto,
        onChanged: (_) {},
        asr: AsrEngine.local,
      ),
    );
    expect(find.byKey(const ValueKey('vs-accel-note')), findsNothing);
  });
}
