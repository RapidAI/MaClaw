import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/asr_fallback.dart';
import 'package:mobilebot/core/voice_engine.dart';

void main() {
  group('decideAsrFallback', () {
    test('system start failed and local ready → local', () {
      expect(
        decideAsrFallback(
          systemStarted: false,
          localReady: true,
          alreadyFellBack: false,
          engine: AsrEngine.system,
        ),
        AsrFallbackChoice.local,
      );
    });

    test('system start failed and local not ready → retryLater', () {
      expect(
        decideAsrFallback(
          systemStarted: false,
          localReady: false,
          alreadyFellBack: false,
          engine: AsrEngine.system,
        ),
        AsrFallbackChoice.retryLater,
      );
    });

    test('already fell back once → retryLater', () {
      expect(
        decideAsrFallback(
          systemStarted: false,
          localReady: true,
          alreadyFellBack: true,
          engine: AsrEngine.system,
        ),
        AsrFallbackChoice.retryLater,
      );
      expect(
        decideAsrFallback(
          systemStarted: false,
          localReady: true,
          alreadyFellBack: true,
          engine: AsrEngine.local,
        ),
        AsrFallbackChoice.retryLater,
      );
    });

    test('selected local engine and local ready → local', () {
      expect(
        decideAsrFallback(
          systemStarted: false,
          localReady: true,
          alreadyFellBack: false,
          engine: AsrEngine.local,
        ),
        AsrFallbackChoice.local,
      );
    });

    test('system listen asks for partials and a real pause window', () {
      final params = SystemListenParams(localeId: 'zh_CN');
      expect(params.partialResults, isTrue);
      expect(params.listenFor, kSystemListenFor);
      expect(params.pauseFor, kSystemPauseFor);
      expect(params.listenFor, greaterThan(const Duration(seconds: 10)));
      expect(params.pauseFor, greaterThan(const Duration(seconds: 1)));
      expect(params.dictation, isTrue);
      expect(params.localeId, 'zh_CN');
    });

    test('on-device recognition is opt-in and defaults off', () {
      // The first system attempt asks for the on-device recognizer; the
      // retry keeps the default one. A phone without an on-device model
      // otherwise never hears anything when the cloud recognizer is absent.
      expect(const SystemListenParams().onDevice, isFalse);
      expect(
        const SystemListenParams(localeId: 'zh_CN', onDevice: true).onDevice,
        isTrue,
      );
    });

    test('an on-device refusal is told apart from an empty turn', () {
      expect(systemListenOnDeviceUnsupported('error_language_not_supported'),
          isTrue);
      expect(systemListenOnDeviceUnsupported('recognizerNotAvailable'),
          isFalse);
      expect(systemListenOnDeviceUnsupported('error_no_match'), isFalse);
      expect(systemListenOnDeviceUnsupported(''), isFalse);
    });

    test('probe reason names why the system path could not start', () {
      expect(
        systemListenProbeReason(
          const SystemListenProbe(permissionGranted: false, localeCount: 2),
        ),
        'mic permission denied',
      );
      expect(
        systemListenProbeReason(
          const SystemListenProbe(
            permissionGranted: true,
            localeCount: 0,
            timedOut: true,
          ),
        ),
        'recognizer did not answer',
      );
      expect(
        systemListenProbeReason(
          const SystemListenProbe(permissionGranted: true, localeCount: 0),
        ),
        'no languages offered',
      );
      expect(
        systemListenProbeReason(
          const SystemListenProbe(
            permissionGranted: true,
            localeCount: 1,
            errorCode: 'recognizerNotAvailable',
          ),
        ),
        'recognizerNotAvailable',
      );
      // A healthy probe reports nothing; the caller then uses its own wording.
      expect(
        systemListenProbeReason(
          const SystemListenProbe(permissionGranted: true, localeCount: 1),
        ),
        '',
      );
    });

    test('partial hypotheses replace each other in the composer', () {
      expect(applyRecognitionHypothesis('', '你'), '你');
      expect(applyRecognitionHypothesis('', '你好'), '你好');
      expect(applyRecognitionHypothesis('已有', '你好'), '已有 你好');
      expect(applyRecognitionHypothesis('已有', '  '), '已有');
      expect(applyRecognitionHypothesis('', '  你好  '), '你好');
    });

    test('voice turn end keeps text typed after the hypothesis', () {
      expect(
        restoreComposerAfterHypothesis(
          prefix: '草稿',
          recognizedWords: '你好',
          draft: '草稿 你好',
        ),
        '草稿',
      );
      expect(
        restoreComposerAfterHypothesis(
          prefix: '草稿',
          recognizedWords: '你好',
          draft: '草稿 你好补充',
        ),
        '草稿补充',
      );
      expect(
        restoreComposerAfterHypothesis(
          prefix: '草稿',
          recognizedWords: '你好',
          draft: '改过预览',
        ),
        '改过预览',
      );
      expect(
        restoreComposerAfterHypothesis(
          prefix: '草稿',
          recognizedWords: '',
          draft: '草稿手打',
        ),
        '草稿手打',
      );
    });

    test('sound level does not retire the watchdog generation', () {
      expect(
        listenWatchdogStillOwns(armedGen: 3, currentGen: 3, listening: true),
        isTrue,
      );
      expect(
        listenWatchdogStillOwns(armedGen: 3, currentGen: 4, listening: true),
        isFalse,
      );
      // UI already dropped the listening chrome, but nobody bumped the
      // generation: the silent-session watchdog must still fire.
      expect(
        listenWatchdogStillOwns(
          armedGen: 3,
          currentGen: 3,
          listening: false,
          uiReset: true,
        ),
        isTrue,
      );
      // User cancel / dispose bumps the generation. UI reset cannot revive it.
      expect(
        listenWatchdogStillOwns(
          armedGen: 3,
          currentGen: 4,
          listening: false,
          uiReset: true,
        ),
        isFalse,
      );
      // listening=false without an early UI reset is a retired session.
      expect(
        listenWatchdogStillOwns(armedGen: 3, currentGen: 3, listening: false),
        isFalse,
      );
    });

    test('a late stop callback cannot clear the next listen turn', () {
      expect(
        listenCallbackStillCurrent(
          callbackGen: 2,
          currentGen: 2,
          listening: true,
        ),
        isTrue,
      );
      expect(
        listenCallbackStillCurrent(
          callbackGen: 2,
          currentGen: 3,
          listening: true,
        ),
        isFalse,
      );
      // Composer already reset, same generation: the result still lands.
      expect(
        listenCallbackStillCurrent(
          callbackGen: 2,
          currentGen: 2,
          listening: false,
          uiReset: true,
        ),
        isTrue,
      );
      // Next turn already started. A late stop must not clear it.
      expect(
        listenCallbackStillCurrent(
          callbackGen: 2,
          currentGen: 3,
          listening: false,
          uiReset: true,
        ),
        isFalse,
      );
      expect(
        listenCallbackStillCurrent(
          callbackGen: 2,
          currentGen: 2,
          listening: false,
        ),
        isFalse,
      );
    });

    test('missing recognizer is unavailable before the watchdog', () {
      expect(
        systemListenUnavailable(
          const SystemListenProbe(
            permissionGranted: true,
            localeCount: 0,
          ),
        ),
        isTrue,
      );
      expect(
        systemListenUnavailable(
          const SystemListenProbe(
            permissionGranted: false,
            localeCount: 2,
          ),
        ),
        isTrue,
      );
      expect(
        systemListenUnavailable(
          const SystemListenProbe(
            permissionGranted: true,
            localeCount: 1,
            errorCode: 'recognizerNotAvailable',
          ),
        ),
        isTrue,
      );
      expect(
        systemListenUnavailable(
          const SystemListenProbe(
            permissionGranted: true,
            localeCount: 1,
            permanentError: true,
            errorCode: 'error_client',
          ),
        ),
        isTrue,
      );
      // A healthy probe, including an empty-result code, must not abort.
      expect(
        systemListenUnavailable(
          const SystemListenProbe(
            permissionGranted: true,
            localeCount: 1,
          ),
        ),
        isFalse,
      );
      expect(
        systemListenUnavailable(
          const SystemListenProbe(
            permissionGranted: true,
            localeCount: 3,
            errorCode: 'error_no_match',
          ),
        ),
        isFalse,
      );
      expect(
        systemListenUnavailable(
          const SystemListenProbe(
            permissionGranted: true,
            localeCount: 1,
            errorCode: 'error_speech_timeout',
          ),
        ),
        isFalse,
      );
      // locales() that never returns is a missing recognizer, not a slow one.
      expect(kSystemListenProbeTimeout, const Duration(milliseconds: 800));
      expect(
        systemListenUnavailable(
          const SystemListenProbe(
            permissionGranted: true,
            localeCount: 2,
            timedOut: true,
          ),
        ),
        isTrue,
      );
      expect(systemListenErrorRequiresFallback('error_network'), isTrue);
      expect(systemListenErrorRequiresFallback('error_server'), isTrue);
      expect(systemListenErrorRequiresFallback('error_audio'), isTrue);
      expect(systemListenErrorRequiresFallback('error_no_match'), isFalse);
      expect(systemListenErrorRequiresFallback('error_speech_timeout'), isFalse);
      expect(systemListenErrorRequiresFallback(''), isFalse);
    });

    test('only done and notListening end the listen turn', () {
      expect(listenStatusEndsTurn('done'), isTrue);
      expect(listenStatusEndsTurn('notListening'), isTrue);
      expect(listenStatusEndsTurn('listening'), isFalse);
      expect(listenStatusEndsTurn(''), isFalse);
    });

    test('PCM RMS maps onto 0..1 and a missing level stays null', () {
      expect(normalizeListenLevel(null), isNull);
      expect(normalizeListenLevel(0), 0);
      expect(normalizeListenLevel(-1), 0);
      expect(normalizeListenLevel(kPcmRmsFullScale / 2), closeTo(0.5, 1e-9));
      expect(normalizeListenLevel(kPcmRmsFullScale * 3), 1);
    });

    test('listen level publishes at most once per throttle window', () {
      expect(kListenLevelThrottle, const Duration(milliseconds: 70));
      expect(kListenLevelFlushHold, const Duration(milliseconds: 16));
      expect(kListenLevelFlushHold, lessThan(kListenLevelThrottle));
      expect(
        kListenLevelThrottle,
        greaterThanOrEqualTo(const Duration(milliseconds: 60)),
      );
      expect(
        kListenLevelThrottle,
        lessThanOrEqualTo(const Duration(milliseconds: 80)),
      );

      final t0 = DateTime.utc(2026, 1, 1);
      // First chunk always publishes; a 32ms PCM tick inside the window does not.
      expect(
        shouldPublishListenLevel(now: t0, lastPublish: null),
        isTrue,
      );
      expect(
        shouldPublishListenLevel(
          now: t0.add(const Duration(milliseconds: 32)),
          lastPublish: t0,
        ),
        isFalse,
      );
      expect(
        shouldPublishListenLevel(
          now: t0.add(const Duration(milliseconds: 69)),
          lastPublish: t0,
        ),
        isFalse,
      );
      // The next window opens at the threshold, so that value still applies.
      expect(
        shouldPublishListenLevel(
          now: t0.add(kListenLevelThrottle),
          lastPublish: t0,
        ),
        isTrue,
      );
      expect(
        shouldPublishListenLevel(
          now: t0.add(const Duration(milliseconds: 96)),
          lastPublish: t0,
        ),
        isTrue,
      );
    });

    test('system init timeout gives permission prompts enough room', () {
      expect(kSystemInitTimeout, greaterThanOrEqualTo(const Duration(seconds: 10)));
      expect(kSystemStopFinalWait, greaterThanOrEqualTo(const Duration(milliseconds: 200)));
      expect(kLocalMinPcmBytes, lessThanOrEqualTo(16000));
    });

    test('system sound level dB maps Android and iOS ranges onto 0..1', () {
      expect(normalizeSystemSoundLevel(double.nan), 0);
      expect(normalizeSystemSoundLevel(-2, isIos: false), closeTo(0.0, 1e-9));
      expect(normalizeSystemSoundLevel(4, isIos: false), closeTo(0.5, 1e-9));
      expect(normalizeSystemSoundLevel(10, isIos: false), closeTo(1.0, 1e-9));
      expect(normalizeSystemSoundLevel(-50, isIos: true), closeTo(0.0, 1e-9));
      expect(normalizeSystemSoundLevel(-25, isIos: true), closeTo(0.5, 1e-9));
      // Loud iOS speech (-11..0 dB) must stay high instead of dropping to 0.
      expect(normalizeSystemSoundLevel(-5, isIos: true), closeTo(0.9, 1e-9));
      expect(normalizeSystemSoundLevel(-8), closeTo(0.84, 1e-9));
    });

    test('cleanAsrTranscript strips SenseVoice tags and keeps short commands', () {
      expect(
        cleanAsrTranscript('<|zh|><|NEUTRAL|><|Speech|><|woitn|>好的'),
        '好的',
      );
      expect(isUsableAsrTranscript('好'), isTrue);
      expect(isUsableAsrTranscript('停'), isTrue);
      expect(isUsableAsrTranscript('1'), isTrue);
      expect(isUsableAsrTranscript('<|zh|>好。'), isTrue);
      expect(isUsableAsrTranscript('OK'), isTrue);
      expect(isUsableAsrTranscript('   。。。  '), isFalse);
      expect(isUsableAsrTranscript('<|zh|><|NEUTRAL|>'), isFalse);
    });
  });
}
