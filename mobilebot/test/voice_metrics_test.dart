import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/voice_metrics.dart';
import 'package:shared_preferences/shared_preferences.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() {
    SharedPreferences.setMockInitialValues({});
  });

  group('VoiceMetricSample', () {
    test('the real-time factor is the inference against the audio', () {
      final s = VoiceMetricSample(
        kind: 'asr',
        inferMs: 280,
        audioMs: 1000,
        at: DateTime(2026, 12, 5),
      );
      expect(s.rtf, closeTo(0.28, 1e-9));
    });

    test('without audio there is no real-time factor', () {
      final s = VoiceMetricSample(
        kind: 'asr',
        inferMs: 280,
        at: DateTime(2026, 12, 5),
      );
      expect(s.rtf, isNull);
    });

    test('the synthesis speed is the characters against the inference', () {
      final s = VoiceMetricSample(
        kind: 'tts',
        inferMs: 2000,
        chars: 60,
        at: DateTime(2026, 12, 5),
      );
      expect(s.charsPerSecond, closeTo(30, 1e-9));
    });

    test('a sample keeps the accelerator', () {
      final s = VoiceMetricSample(
        kind: 'asr',
        inferMs: 280,
        audioMs: 1000,
        backend: 'sensevoice',
        accel: 'npu',
        at: DateTime(2026, 12, 5),
      );
      final back = VoiceMetricSample.fromJson(s.toJson());
      expect(back.accel, 'npu');
    });

    test('a record from before the accelerator still loads', () {
      final back = VoiceMetricSample.fromJson({
        'kind': 'asr',
        'infer_ms': 280,
        'at': '2026-12-05T00:00:00.000',
      });
      expect(back.accel, '');
    });

    test('a sample survives the json round trip', () {
      final s = VoiceMetricSample(
        kind: 'asr',
        inferMs: 280,
        audioMs: 1000,
        backend: 'sensevoice',
        at: DateTime(2026, 12, 5, 10, 30),
      );
      final back = VoiceMetricSample.fromJson(s.toJson());
      expect(back.kind, 'asr');
      expect(back.inferMs, 280);
      expect(back.audioMs, 1000);
      expect(back.backend, 'sensevoice');
      expect(back.at, s.at);
    });
  });

  group('VoiceMetrics', () {
    test('the list is bounded', () {
      final m = VoiceMetrics(maxSamples: 40);
      for (var i = 0; i < 50; i++) {
        m.recordAsr(audioMs: 1000, inferMs: 100, backend: 'sensevoice');
      }
      expect(m.samples.length, 40);
    });

    test('the newest sample of each kind is the one on top', () {
      final m = VoiceMetrics();
      m.recordAsr(audioMs: 1000, inferMs: 100, backend: 'sensevoice');
      m.recordTts(chars: 10, inferMs: 100, readyMs: 50, backend: 'kokoro');
      m.recordAsr(audioMs: 2000, inferMs: 200, backend: 'sensevoice');
      expect(m.lastAsr!.inferMs, 200);
      expect(m.lastTts!.backend, 'kokoro');
      expect(m.lastTts!.readyMs, 50);
    });

    test('the samples survive a restart', () async {
      final m = VoiceMetrics();
      m.recordAsr(audioMs: 1000, inferMs: 280, backend: 'sensevoice');
      await m.save();

      final restored = VoiceMetrics();
      await restored.load();
      expect(restored.samples.length, 1);
      expect(restored.lastAsr!.inferMs, 280);
      expect(restored.lastAsr!.rtf, closeTo(0.28, 1e-9));
    });

    test('a cleared list stays cleared', () async {
      final m = VoiceMetrics();
      m.recordAsr(audioMs: 1000, inferMs: 280, backend: 'sensevoice');
      await m.save();
      // The sheet reads the store when it opens, before anything is cleared.
      await m.load();
      m.clear();
      expect(m.samples, isEmpty);
      // The write of the empty list is not awaited by clear() itself.
      await Future<void>.delayed(const Duration(milliseconds: 20));

      final restored = VoiceMetrics();
      await restored.load();
      expect(restored.samples, isEmpty);
    });

    test('restoring keeps a sample taken in the meantime', () async {
      final m = VoiceMetrics();
      m.recordAsr(audioMs: 1000, inferMs: 280, backend: 'sensevoice');
      await m.save();

      final restored = VoiceMetrics();
      // A sample taken while the store was being read.
      await Future<void>.delayed(const Duration(milliseconds: 2));
      restored.recordAsr(audioMs: 500, inferMs: 90, backend: 'sensevoice');
      await restored.load();
      expect(restored.samples.length, 2);
    });

    test('the revision tells the sheet that something changed', () {
      final m = VoiceMetrics();
      final before = m.revision.value;
      m.recordAsr(audioMs: 1000, inferMs: 100, backend: 'sensevoice');
      expect(m.revision.value, greaterThan(before));
      m.clear();
      expect(m.revision.value, greaterThan(before + 1));
    });

    test('a broken store does not take the voice down', () async {
      SharedPreferences.setMockInitialValues({'mobilebot.voice.metrics': '{oops'});
      final m = VoiceMetrics();
      await m.load();
      expect(m.samples, isEmpty);
    });
  });
}
