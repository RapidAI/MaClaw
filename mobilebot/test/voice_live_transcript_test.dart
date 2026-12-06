import 'package:audioplayers_platform_interface/audioplayers_platform_interface.dart';
import 'package:flutter_test/flutter_test.dart';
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

  test('the live transcript is on by default', () async {
    final engine = VoiceEngine();
    await engine.ensurePrefs();
    expect(engine.liveTranscript, isTrue);
    engine.dispose();
  });

  test('the choice survives a restart', () async {
    final engine = VoiceEngine();
    await engine.ensurePrefs();
    await engine.setLiveTranscript(false);
    expect(engine.liveTranscript, isFalse);

    final p = await SharedPreferences.getInstance();
    expect(p.getBool('voice.asr.liveTranscript'), isFalse);

    // A fresh engine reads it back.
    final other = VoiceEngine();
    await other.ensurePrefs();
    expect(other.liveTranscript, isFalse);

    engine.dispose();
    other.dispose();
  });
}
