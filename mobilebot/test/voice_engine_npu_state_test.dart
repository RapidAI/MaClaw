import 'dart:async';

import 'package:audioplayers_platform_interface/audioplayers_platform_interface.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/voice_engine.dart';
import 'package:mobilebot/core/voice_metrics.dart';
import 'package:path_provider_platform_interface/path_provider_platform_interface.dart';

import 'voice_engine_isolate_test.dart'
    show FakeGlobal, FakePathProvider, FakePlayers;

/// The watch of the accelerator compile.
///
/// The compile runs in the background now, so the phone has to be able to
/// say that it is still working on it. The watch is what carries that state
/// from the engine to the pages.
void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late VoiceEngine engine;
  late VoiceMetrics metrics;

  setUp(() {
    PathProviderPlatform.instance = FakePathProvider();
    AudioplayersPlatformInterface.instance = FakePlayers();
    GlobalAudioplayersPlatformInterface.instance = FakeGlobal();
    engine = VoiceEngine();
    metrics = VoiceMetrics();
    engine.metrics = metrics;
    VoiceEngine.npuStatePoll = const Duration(milliseconds: 20);
    VoiceEngine.npuStateWatchLimit = 120;
  });

  tearDown(() {
    engine.dispose();
    VoiceEngine.debugNpuState = null;
    VoiceEngine.npuStatePoll = const Duration(seconds: 3);
    VoiceEngine.npuStateWatchLimit = 120;
  });

  test('the watch records the state of the compile', () async {
    var reads = 0;
    VoiceEngine.debugNpuState = () async {
      reads++;
      return reads < 3 ? 'compiling' : 'ready';
    };

    engine.debugWatchNpuState();
    await Future<void>.delayed(const Duration(milliseconds: 10));
    expect(metrics.npuState, 'compiling');

    // The watch keeps reading while the compile runs.
    await Future<void>.delayed(const Duration(milliseconds: 120));
    expect(metrics.npuState, 'ready');

    // And it stops when there is nothing left to watch.
    final readsAtReady = reads;
    await Future<void>.delayed(const Duration(milliseconds: 80));
    expect(reads, readsAtReady);
  });

  test('only one compile-state read is on its way at a time', () async {
    // The state goes through the ASR worker, so a read that is still
    // waiting for the worker must not be followed by another one: the
    // queue would grow while a recognition runs.
    var reads = 0;
    final gate = Completer<String>();
    VoiceEngine.debugNpuState = () {
      reads++;
      return gate.future;
    };

    engine.debugWatchNpuState();
    await Future<void>.delayed(const Duration(milliseconds: 10));
    expect(reads, 1);

    // The poll comes round again while the first read is still waiting.
    await Future<void>.delayed(const Duration(milliseconds: 80));
    expect(reads, 1);

    // The read lands: the watch may ask again.
    gate.complete('compiling');
    await Future<void>.delayed(const Duration(milliseconds: 60));
    expect(reads, greaterThan(1));
  });

  test('a disposed engine stops watching', () async {
    var reads = 0;
    VoiceEngine.debugNpuState = () async {
      reads++;
      return 'compiling';
    };

    // Its own engine: disposing the shared one would dispose the player
    // twice.
    final local = VoiceEngine();
    local.metrics = metrics;
    local.debugWatchNpuState();
    await Future<void>.delayed(const Duration(milliseconds: 10));
    expect(reads, greaterThan(0));

    local.dispose();
    final after = reads;
    await Future<void>.delayed(const Duration(milliseconds: 80));
    expect(reads, after);
    expect(metrics.npuState, isEmpty);
  });

  test('the watch gives up when the compile never comes', () async {
    // A driver that hangs must not keep the phone asking forever, and
    // the phone must stop claiming that it is still compiling.
    VoiceEngine.npuStateWatchLimit = 2;
    var reads = 0;
    VoiceEngine.debugNpuState = () async {
      reads++;
      return 'compiling';
    };

    engine.debugWatchNpuState();
    await Future<void>.delayed(const Duration(milliseconds: 120));

    expect(metrics.npuState, isEmpty);
    final after = reads;
    await Future<void>.delayed(const Duration(milliseconds: 80));
    expect(reads, after);
  });

  test('an engine without metrics watches nothing', () async {

    var reads = 0;
    VoiceEngine.debugNpuState = () async {
      reads++;
      return 'compiling';
    };
    final bare = VoiceEngine();

    bare.debugWatchNpuState();
    await Future<void>.delayed(const Duration(milliseconds: 60));

    // Nobody is listening, so nobody is asked.
    expect(reads, 0);
    bare.dispose();
  });
}
