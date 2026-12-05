import 'package:flutter/foundation.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/voice_worker.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  tearDown(() async {
    await VoiceWorker.shutdown();
  });

  test('the worker stays up across calls', () async {
    final first = await VoiceWorker.debugGeneration();
    final second = await VoiceWorker.debugGeneration();
    expect(first, 1);
    expect(second, 2);

    await VoiceWorker.shutdown();
    final restarted = await VoiceWorker.debugGeneration();
    expect(restarted, 1);
  });

  test('two calls share one isolate', () async {
    final both = await Future.wait([
      VoiceWorker.debugGeneration(),
      VoiceWorker.debugGeneration(),
    ]);
    expect(both.toSet(), {1, 2});
  });

  // The two roles live on two isolates now: a transcription must not wait
  // behind a synthesis. The counters prove the workers are separate; the
  // ids below prove they are separate ISOLATES and not one isolate with two
  // counters.
  test('the tts and asr sides run on two different isolates', () async {
    final tts = await VoiceWorker.debugTtsWorker();
    final asr = await VoiceWorker.debugAsrWorker();
    expect(tts, startsWith('tts'));
    expect(asr, startsWith('asr'));
    expect(tts, isNot(asr));
  });

  test('each worker keeps its own generation counter', () async {
    expect(await VoiceWorker.debugTtsGeneration(), 1);
    expect(await VoiceWorker.debugTtsGeneration(), 2);
    expect(await VoiceWorker.debugAsrGeneration(), 1);
    expect(await VoiceWorker.debugTtsGeneration(), 3);
  });

  test('a synthesis and a transcription can be in flight at the same time',
      () async {
    // Warm both workers first: the measurement is about the calls, not
    // about the isolate spawn.
    await VoiceWorker.warm();

    const slice = 300; // milliseconds

    // Baseline: one worker serves one call at a time, so two calls on the
    // same worker add up (2 x slice).
    final serial = Stopwatch()..start();
    await VoiceWorker.debugSleepTts(slice);
    await VoiceWorker.debugSleepTts(slice);
    serial.stop();

    // The same two calls, one per worker: they must overlap (1 x slice).
    final concurrent = Stopwatch()..start();
    await Future.wait([
      VoiceWorker.debugSleepTts(slice),
      VoiceWorker.debugSleepAsr(slice),
    ]);
    concurrent.stop();

    final serialMs = serial.elapsedMilliseconds;
    final concurrentMs = concurrent.elapsedMilliseconds;
    debugPrint(
      'voice worker overlap: serial=$serialMs ms concurrent=$concurrentMs ms',
    );

    // Compared against the baseline measured in this same run, so a busy
    // machine inflates both sides and the ratio still holds.
    expect(
      concurrentMs,
      lessThan(serialMs),
      reason: 'the two workers must overlap, not queue up',
    );
    expect(
      serialMs - concurrentMs,
      greaterThan(slice ~/ 4),
      reason: 'the concurrent run must be meaningfully shorter',
    );
  });
}
