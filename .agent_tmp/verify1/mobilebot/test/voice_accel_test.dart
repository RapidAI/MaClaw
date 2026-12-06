import 'dart:io';

import 'package:audioplayers_platform_interface/audioplayers_platform_interface.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/voice_assets.dart';
import 'package:mobilebot/core/voice_engine.dart';
import 'package:path_provider_platform_interface/path_provider_platform_interface.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'voice_engine_isolate_test.dart'
    show FakeGlobal, FakePathProvider, FakePlayers;

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() {
    SharedPreferences.setMockInitialValues({});
    PathProviderPlatform.instance = FakePathProvider();
    AudioplayersPlatformInterface.instance = FakePlayers();
    GlobalAudioplayersPlatformInterface.instance = FakeGlobal();
  });

  test('the preference travels next to both models', () async {
    final ok = await VoiceAssets.writeAccelPref('cpu');
    expect(ok, isTrue);

    final asr = await VoiceAssets.asrPath();
    final asrPref = File('$asr${VoiceAssets.accelPrefSuffix}');
    expect(asrPref.existsSync(), isTrue);
    expect(asrPref.readAsStringSync().trim(), 'cpu');

    // The voice model reads the same preference when it loads.
    final tts = await VoiceAssets.kokoroPath();
    final ttsPref = File('$tts${VoiceAssets.accelPrefSuffix}');
    expect(ttsPref.existsSync(), isTrue);
    expect(ttsPref.readAsStringSync().trim(), 'cpu');
  });

  test('the engine remembers the preference', () async {
    final engine = VoiceEngine();
    await engine.ensurePrefs();
    expect(engine.asrAccel, AsrAccel.auto);

    await engine.setAsrAccel(AsrAccel.npu);
    expect(engine.asrAccel, AsrAccel.npu);

    final p = await SharedPreferences.getInstance();
    expect(p.getString('voice.asr.hwaccel'), 'npu');

    // The engine on the Go side cannot read the app's preferences, so the
    // same choice has to be in the file next to the model.
    final model = await VoiceAssets.asrPath();
    final f = File('$model${VoiceAssets.accelPrefSuffix}');
    expect(f.readAsStringSync().trim(), 'npu');

    // A fresh engine reads it back.
    final other = VoiceEngine();
    await other.ensurePrefs();
    expect(other.asrAccel, AsrAccel.npu);

    engine.dispose();
    other.dispose();
  });

  test('a preference that cannot be stored changes nothing', () async {
    // A directory where the file should be: the write cannot succeed.
    final model = await VoiceAssets.asrPath();
    final path = '$model${VoiceAssets.accelPrefSuffix}';
    final old = File(path);
    if (old.existsSync()) old.deleteSync();
    final blocker = Directory(path);
    if (blocker.existsSync()) blocker.deleteSync();
    blocker.createSync(recursive: true);
    // The assets dir is cached for the whole process: leaving the blocker
    // behind would make every later write fail.
    addTearDown(() {
      if (blocker.existsSync()) blocker.deleteSync();
    });

    final engine = VoiceEngine();
    await engine.ensurePrefs();
    final before = engine.asrAccel;

    final ok = await engine.setAsrAccel(AsrAccel.cpu);
    expect(ok, isFalse);
    // Nothing changed: the switch must not show a choice the engine never
    // got.
    expect(engine.asrAccel, before);
    final p = await SharedPreferences.getInstance();
    expect(p.getString('voice.asr.hwaccel'), isNull);

    engine.dispose();
  });

  test('a preference that reaches one model only changes nothing', () async {
    // The voice model's preference file is a directory: that write fails.
    // The recognition model's file was written first, and it has to be put
    // back — a choice that reached one engine but not the other is a choice
    // the app never got.
    final asr = await VoiceAssets.asrPath();
    final asrPref = File('$asr${VoiceAssets.accelPrefSuffix}');
    if (asrPref.existsSync()) asrPref.deleteSync();

    final tts = await VoiceAssets.kokoroPath();
    final ttsPref = File('$tts${VoiceAssets.accelPrefSuffix}');
    // The path holds a preference file from an earlier test: a directory
    // cannot take the place of a file.
    if (ttsPref.existsSync()) ttsPref.deleteSync();
    final blocker = Directory('$tts${VoiceAssets.accelPrefSuffix}');
    if (blocker.existsSync()) blocker.deleteSync(recursive: true);
    blocker.createSync(recursive: true);
    addTearDown(() {
      if (blocker.existsSync()) blocker.deleteSync();
    });

    final ok = await VoiceAssets.writeAccelPref('cpu');
    expect(ok, isFalse);
    // The recognition model's file was put back the way it was.
    expect(asrPref.existsSync(), isFalse);
  });

  test('a failed write puts the old choice back', () async {
    // The voice model's preference file is a directory: that write fails.
    // The recognition model's file held a choice already, and it has to keep
    // holding it — not be overwritten with the one that never arrived.
    final asr = await VoiceAssets.asrPath();
    final asrPref = File('$asr${VoiceAssets.accelPrefSuffix}');
    await asrPref.writeAsString('auto', flush: true);

    final tts = await VoiceAssets.kokoroPath();
    final ttsPref = File('$tts${VoiceAssets.accelPrefSuffix}');
    if (ttsPref.existsSync()) ttsPref.deleteSync();
    final blocker = Directory('$tts${VoiceAssets.accelPrefSuffix}');
    if (blocker.existsSync()) blocker.deleteSync(recursive: true);
    blocker.createSync(recursive: true);
    addTearDown(() {
      if (blocker.existsSync()) blocker.deleteSync();
    });

    final ok = await VoiceAssets.writeAccelPref('cpu');
    expect(ok, isFalse);
    expect(asrPref.readAsStringSync().trim(), 'auto');
  });

  test('a new accelerator choice makes the voice model load again', () async {
    final engine = VoiceEngine();
    await engine.ensurePrefs();
    engine.debugMarkTtsLoaded();
    expect(engine.ttsLoaded, isTrue);

    final ok = await engine.setAsrAccel(AsrAccel.cpu);
    expect(ok, isTrue);
    // The voice model reads the preference when it loads, so a model that
    // stays loaded keeps running on the old setting — "CPU" would be a lie
    // for the readback.
    expect(engine.ttsLoaded, isFalse);

    engine.dispose();
  });

  test('the file name matches what the engine looks for', () {
    // The Go side appends the same suffix to the model path.
    expect(VoiceAssets.accelPrefSuffix, '.hwaccel');
  });
}
