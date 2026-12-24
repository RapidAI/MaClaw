/// One voice session, shared by every chat surface.
///
/// The assistant page, the bot chat page and the remote task page each used
/// to carry their own copy of this logic (system recognition first, local
/// SenseVoice fallback, a silent-session watchdog, a PCM meter). Three
/// copies drifting apart is how a page ends up "listening" with no text.
/// [VoiceSessionController] owns the session; a page supplies a sink, the
/// engine and a toast.
///
/// Session generation rules (learned the hard way on the other two pages):
/// - A callback belongs to the session it was started for. UI reset
///   (notListening, an error) must NOT bump the generation: results and
///   terminal states arrive after it, and the watchdog still owns that
///   generation until something retires it.
/// - A sound-level callback only keeps the watchdog alive. Bumping the
///   generation on every level would make the watchdog never fire on a dead
///   session.
///
/// The two modes differ in what ends a turn, and in what an empty turn
/// means.
/// - [VoiceSessionMode.dictation] streams partial hypotheses into the
///   composer and ends the turn on `finalResult`, terminal status, or
///   explicit stop. An empty turn is reported with a toast.
/// - [VoiceSessionMode.talk] ends the turn on the final result or on the
///   terminal status, so a partial hypothesis never gets sent on its own.
///   An empty turn is not a failure: the page listens again, silently.
library;

import 'dart:async';
import 'dart:math' as math;
import 'dart:typed_data';

import 'package:flutter/foundation.dart';
import 'package:flutter/widgets.dart';
import 'package:record/record.dart';
import 'package:speech_to_text/speech_to_text.dart' as stt;

import 'asr_fallback.dart';
import 'mic_recorder.dart';
import 'voice_engine.dart';

/// What a finished voice turn does with its text.
enum VoiceSessionMode {
  /// Words land in the composer; the person edits and sends.
  dictation,

  /// Words are the turn: the page acts on them without asking.
  talk,
}

/// Where a voice session's text goes.
///
/// [onPreview] is the composer preview written while the turn runs. Only the
/// system recognizer produces one; the local path transcribes after the
/// capture is over.
///
/// [onTurnText] fires once when the turn is over. [words] is the recognized
/// text (empty means nothing usable was heard) and [previewed] says those
/// words are already shown in the composer as a preview.
abstract class VoiceSessionSink {
  const VoiceSessionSink();

  /// A live hypothesis, already composed with the draft the turn started on.
  void onPreview(String preview) {}

  /// The turn finished. [words] is empty when nothing usable was heard.
  /// [previewed] says the words are already in the composer as a preview.
  /// [audioMs] is the length of the captured audio, 0 for the system path.
  void onTurnText(
    String words, {
    required bool previewed,
    required int audioMs,
  }) {}

  /// The turn ended with nothing usable. [audioMs] is the length of the
  /// captured audio: above 0 means the capture was too short to transcribe,
  /// 0 means the recognizer produced nothing.
  ///
  /// Dictation mode already told the user; talk mode stays quiet and lets
  /// the page open the next turn.
  void onEmptyTurn({required int audioMs}) {}

  /// The turn cannot produce any text: no usable engine, the microphone
  /// would not open, or the transcription failed. The page decides what to
  /// do (talk mode leaves the voice assistant, dictation only says so).
  void onTurnFailed() {}
}

/// The default sink: nothing is written anywhere.
class _NullVoiceSink extends VoiceSessionSink {
  const _NullVoiceSink();
}

/// Writes the session's words into a composer.
class ComposerVoiceSink extends VoiceSessionSink {
  const ComposerVoiceSink({required this.controller});

  final TextEditingController controller;

  @override
  void onPreview(String preview) {
    controller.value = TextEditingValue(
      text: preview,
      selection: TextSelection.collapsed(offset: preview.length),
    );
  }

  @override
  void onTurnText(
    String words, {
    required bool previewed,
    required int audioMs,
  }) {
    if (words.isEmpty) return;
    // The system path already put the words on screen as a preview.
    if (previewed) return;
    final current = controller.text;
    final merged = current.isEmpty ? words : '$current $words';
    controller.value = TextEditingValue(
      text: merged,
      selection: TextSelection.collapsed(offset: merged.length),
    );
  }
}

/// One voice session.
class VoiceSessionController {
  VoiceSessionController({
    required this.engine,
    required this.toast,
    required this.localeId,
    required this.onLocalModelNeeded,
    required this.nativeVoiceSupported,
    required this.voiceInputSupported,
    required this.messages,
    this.mode = VoiceSessionMode.dictation,
    this.sink = const _NullVoiceSink(),
    this.draftPrefix,
  });

  final VoiceEngine engine;
  final void Function(String message) toast;

  /// The speech locale for this turn, read at each start.
  final String Function() localeId;

  /// Downloads the local model in the background, e.g. `engine.autoEnsure`.
  final void Function() onLocalModelNeeded;

  /// Read at each use, not captured once: `autoEnsure` may resetProbe and
  /// re-probe after this page opened, and a stale `false` would keep
  /// reporting "no engine" for a library that came back.
  final bool Function() nativeVoiceSupported;
  final bool voiceInputSupported;

  /// Read at each toast so a language change needs no new controller.
  final DictationMessages Function() messages;

  /// What a finished turn means.
  ///
  /// Mutable on purpose: the bot page switches between dictation (the mic
  /// button writes into the composer) and talk (the voice assistant sends
  /// the words itself) without giving up the microphone session.
  VoiceSessionMode mode;

  /// Whether the user is actively holding a push-to-talk button.
  ///
  /// While true, local PCM capture will not auto-stop on short thinking
  /// pauses (1.6s silence) — it records until release or [kLocalMaxCaptureMs].
  bool holdToTalk = false;

  /// Where the words go. Mutable for the same reason as [mode].
  VoiceSessionSink sink;

  /// The composer text when the turn starts. The preview is built on top of
  /// it. Null means an empty draft.
  final String Function()? draftPrefix;

  final stt.SpeechToText _speech = stt.SpeechToText();
  AudioRecorder? _recorder;

  /// Live audio level (0..1) for the composer meter and VoiceOrb. Populated
  /// from both local PCM RMS and system `onSoundLevelChange` dB.
  final ValueNotifier<double?> level = ValueNotifier<double?>(null);

  bool listening = false;
  bool recognizing = false;

  /// Whether the local model is being loaded right now.
  ///
  /// The first load also compiles the accelerator graph, so it is a one-off
  /// wait of its own: saying "recognizing" there reads as a stuck mic.
  bool _preparing = false;

  /// Whether the engine is getting ready before it can recognize.
  bool get preparing => _preparing;

  AsrEngine activeAsr = AsrEngine.system;

  int _gen = 0;
  Timer? _watchdog;
  Timer? _emptyGraceTimer;
  bool _uiReset = false;
  String _prefix = '';
  String _words = '';
  DateTime? _lastSystemLevelPublish;
  Completer<void>? _localTurnDone;
  bool _localCancelled = false;
  bool _localStopRequested = false;
  Completer<void>? _finalResultWaiter;
  int _startToken = 0;
  bool _cancelRequested = false;
  bool _cloudRetryActive = false;

  /// Whether this turn already handed its text to the sink.
  ///
  /// The final result ends the turn and delivers the words. The release
  /// that follows must not deliver them a second time.
  bool _delivered = false;

  bool _busy = false;
  bool _disposed = false;

  /// The page repaints when a status line changes.
  VoidCallback? onStateChanged;

  /// True while a start is in flight.
  ///
  /// A page that wants the next turn right after this one must wait: the
  /// controller drops a start that arrives while another one runs, so the
  /// microphone is never opened twice.
  bool get busy => _busy;

  /// The composer text the current turn started on.
  ///
  /// The talk mode needs it to strip the live hypothesis before it sends
  /// the words, so the person does not see the sent text twice.
  String get turnPrefix => _prefix;

  void _notify() {
    if (_disposed) return;
    onStateChanged?.call();
  }

  /// The one line above the composer. It names the engine at work, never why
  /// one was skipped: switching to the local engine is the normal path on a
  /// phone whose system recognizer is unavailable, and announcing that on
  /// every dictation reads like an error. Only a failure with no engine left
  /// is reported, as a toast.
  String? statusText({
    required String listenSystem,
    required String listenLocal,
    required String recognizingSystem,
    required String recognizingLocal,
    String? preparing,
  }) {
    if (!listening && !recognizing) return null;
    if (recognizing) {
      // The model is still being loaded: say so instead of "recognizing",
      // which looks like the mic is stuck.
      if (_preparing && preparing != null) return preparing;
      return activeAsr == AsrEngine.local ? recognizingLocal : recognizingSystem;
    }
    return activeAsr == AsrEngine.local ? listenLocal : listenSystem;
  }

  /// Test seam: puts the controller in the state a running session has,
  /// without the platform recognizer.
  @visibleForTesting
  void debugSetState({
    required bool listening,
    required bool recognizing,
    required bool local,
  }) {
    this.listening = listening;
    this.recognizing = recognizing;
    activeAsr = local ? AsrEngine.local : AsrEngine.system;
  }

  /// Test seam: replays a system-recognizer result without the platform.
  ///
  /// It runs the same turn-end logic the live callback does, so the mode
  /// difference (dictation ends on the first words, talk waits for the
  /// final result) is covered without a device.
  @visibleForTesting
  void debugSystemResult(String words, {bool finalResult = false}) {
    if (_disposed) return;
    // The live path captures the composer draft when the turn starts; the
    // seam has no turn, so it reads it now.
    if (draftPrefix != null) _prefix = draftPrefix!();
    final cleaned = cleanAsrTranscript(words);
    _words = cleaned;
    // A result opens a turn of its own.
    _delivered = false;
    sink.onPreview(applyRecognitionHypothesis(_prefix, cleaned));
    if (finalResult) {
      if (cleaned.isNotEmpty) {
        _finishTurn(cleaned);
      } else if (mode == VoiceSessionMode.talk) {
        _finishTurn('');
      }
    }
  }

  /// Test seam: takes the engine's stage slot, the way a local turn does.
  @visibleForTesting
  void debugInstallStageHandler() => _installStageHandler();

  /// Test seam: gives the slot back, the way a finished local turn does.
  @visibleForTesting
  void debugRemoveStageHandler() => _removeStageHandler();

  /// Test seam: replays the engine's transcription stage.
  ///
  /// The local path needs the native library, so the stage is driven here
  /// instead: the page has to be able to say "preparing" before the first
  /// word arrives.
  @visibleForTesting
  void debugTranscribeStage(String stage) {
    if (_disposed) return;
    _onTranscribeStage(stage);
  }

  /// Test seam: replays a system-recognizer status without the platform.
  @visibleForTesting
  void debugSystemStatus(String status) {
    if (_disposed) return;
    if (!listenStatusEndsTurn(status)) return;
    if (_words.trim().isNotEmpty) {
      _finishTurn(_words);
      return;
    }
    _markUiReset();
  }

  /// Test seam: replays a turn that produced nothing usable.
  ///
  /// [audioMs] above 0 is the length of a capture too short to transcribe.
  /// It runs the same reporting path the local engine uses, so the mode
  /// difference (dictation says so, talk mode listens again) is covered
  /// without a device.
  @visibleForTesting
  void debugEmptyTurn({int audioMs = 0}) {
    if (_disposed) return;
    _reportEmpty(audioMs);
  }

  void _begin(AsrEngine value) {
    _uiReset = false;
    // A new turn: the words of the last one are not delivered again.
    _delivered = false;
    listening = true;
    recognizing = false;
    activeAsr = value;
    _notify();
  }

  /// The "recognizing" chrome belongs to the session: it is on while the
  /// local engine transcribes and off when the turn is over.
  void _setRecognizing(bool value) {
    if (recognizing == value) return;
    recognizing = value;
    _notify();
  }

  /// The stage callback this session installed on the engine.
  ///
  /// The engine has one slot for it, and two chat surfaces can be alive at
  /// once: the second one takes the slot, so the first one must not clear it
  /// on its way out — that would leave the second turn without its stages.
  void Function(String stage)? _stageHandler;

  /// Takes the engine's stage slot.
  void _installStageHandler() {
    _stageHandler = _onTranscribeStage;
    engine.onTranscribeStage = _stageHandler;
  }

  /// Gives the slot back — but only if it is still ours.
  void _removeStageHandler() {
    if (engine.onTranscribeStage == _stageHandler) {
      engine.onTranscribeStage = null;
    }
    _stageHandler = null;
  }

  /// The engine's transcription stages.
  ///
  /// "loading" is the wait before the first word: the weights come in and,
  /// on the local engine, the accelerator graph is compiled. "transcribing"
  /// is the inference itself.
  void _onTranscribeStage(String stage) {
    final preparing = stage == 'loading';
    if (_preparing != preparing) {
      _preparing = preparing;
      _notify();
    }
    if (stage == 'transcribing') _setRecognizing(true);
  }

  void _cancelWatchdog() {
    _watchdog?.cancel();
    _watchdog = null;
  }

  void _cancelEmptyGrace() {
    _emptyGraceTimer?.cancel();
    _emptyGraceTimer = null;
  }

  void _armEmptyGrace(int gen) {
    if (_emptyGraceTimer != null || _delivered) return;
    _emptyGraceTimer = Timer(kSystemEmptyTurnGrace, () {
      _emptyGraceTimer = null;
      if (!_owns(gen) || _delivered) return;
      if (_words.trim().isNotEmpty) {
        _finishTurn(_words);
        return;
      }
      _retire();
      _completeFinalWaiter();
      level.value = null;
      listening = false;
      _notify();
      _delivered = true;
      _reportEmpty(0);
    });
  }

  /// Retires the current generation: late callbacks of this session no longer
  /// write the composer, and the watchdog gives up.
  void _retire() {
    _gen++;
    _uiReset = false;
    _cancelWatchdog();
    _cancelEmptyGrace();
  }

  /// Drops the listening chrome without retiring the generation.
  void _markUiReset() {
    _uiReset = true;
    level.value = null;
    listening = false;
    _notify();
  }

  bool _owns(int gen) =>
      !_disposed &&
      listenCallbackStillCurrent(
        callbackGen: gen,
        currentGen: _gen,
        listening: listening,
        uiReset: _uiReset,
      );

  bool _startAborted(int token) =>
      _disposed || _cancelRequested || token != _startToken;

  void _armWatchdog(int gen, int token) {
    _cancelWatchdog();
    _watchdog = Timer(kListenSilentWatchdog, () {
      if (_startAborted(token) ||
          !listenWatchdogStillOwns(
            armedGen: gen,
            currentGen: _gen,
            listening: listening,
            uiReset: _uiReset,
          )) {
        return;
      }
      unawaited(_recoverSilent(token));
    });
  }

  /// Mic button: stop an open session, or open one.
  Future<void> toggle() async {
    if (listening) {
      await stop();
      return;
    }
    await start();
  }

  /// Opens a session. A session that is already open, or a start that is
  /// still in flight, is ignored: two rounds would fight over the one
  /// microphone and the second one looks like "the level does not move".
  Future<void> start() async {
    if (_disposed || listening || _busy || !voiceInputSupported) return;
    final token = ++_startToken;
    _cancelRequested = false;
    _cloudRetryActive = false;
    _busy = true;
    try {
      await _startOnce(token);
    } finally {
      _busy = false;
    }
  }

  /// Closes an open session.
  ///
  /// In talk mode a stop is an interruption: the words heard so far are the
  /// turn, and they are delivered so the page can send them. In dictation
  /// mode the words are already in the composer and nothing is delivered.
  Future<void> stop() => _close(deliver: true);

  /// Closes an open session and drops what was heard.
  ///
  /// Used when the page leaves the voice assistant: the words of the
  /// interrupted turn must not be sent.
  Future<void> cancel() => _close(deliver: false);

  Future<void> _close({required bool deliver}) async {
    if (_disposed) return;
    // Local SenseVoice path: stopping capture must let `_localDictate` finish
    // transcribing the recorded PCM and deliver its transcript before `stop()`
    // returns, rather than emitting a premature empty turn.
    final localDone = _localTurnDone;
    if (activeAsr == AsrEngine.local && localDone != null) {
      if (!deliver) {
        _cancelRequested = true;
        _startToken++;
        _localCancelled = true;
        _retire();
        level.value = null;
        listening = false;
        recognizing = false;
        _words = '';
        _notify();
        await _stopPlatform(discard: true);
        return;
      }
      _localStopRequested = true;
      listening = false;
      level.value = null;
      _notify();
      try {
        await _recorder?.stop();
      } on Object {
        // Already stopped.
      }
      await localDone.future;
      return;
    }

    // Invalidate any in-flight `start()` so releasing or cancelling before the
    // microphone opens never leaves a zombie session behind.
    _cancelRequested = true;
    _startToken++;

    if (!deliver) {
      _retire();
      _completeFinalWaiter();
      await _stopPlatform(discard: true);
      level.value = null;
      listening = false;
      recognizing = false;
      _words = '';
      _notify();
      return;
    }

    // System ASR stop: ask the recognizer to finalize BEFORE retiring `_gen`,
    // and wait briefly for a trailing `finalResult` so releasing a hold-to-talk
    // button does not drop the last spoken words.
    if (listening && !_delivered) {
      final waiter = Completer<void>();
      _finalResultWaiter = waiter;
      await _stopPlatform(discard: false);
      if (!waiter.isCompleted && !_delivered && !_disposed) {
        try {
          await waiter.future.timeout(kSystemStopFinalWait);
        } on TimeoutException {
          // Use the best partial collected so far.
        }
      }
      if (identical(_finalResultWaiter, waiter)) {
        _finalResultWaiter = null;
      }
    } else {
      await _stopPlatform(discard: false);
    }

    if (_disposed) return;
    final words = _words;
    _retire();
    level.value = null;
    listening = false;
    recognizing = false;
    _words = '';
    _notify();
    // The final result already ended the turn and delivered the words.
    if (_delivered) return;
    if (words.trim().isNotEmpty) {
      _delivered = true;
      sink.onTurnText(words.trim(), previewed: true, audioMs: 0);
    } else if (mode == VoiceSessionMode.talk) {
      _delivered = true;
      sink.onEmptyTurn(audioMs: 0);
    }
  }

  void _completeFinalWaiter() {
    final waiter = _finalResultWaiter;
    _finalResultWaiter = null;
    if (waiter != null && !waiter.isCompleted) {
      waiter.complete();
    }
  }

  /// Ends the platform session.
  ///
  /// [discard] means the turn is thrown away, so the platform must not send
  /// a final result for words nobody wants. speech_to_text spells the
  /// difference out: `stop()` asks the recognizer for a final result,
  /// `cancel()` drops the session. A cancelled turn that used `stop()` still
  /// asked the recognizer for the words of a turn the person had thrown
  /// away.
  Future<void> _stopPlatform({required bool discard}) async {
    try {
      if (discard) {
        await _speech.cancel();
      } else {
        await _speech.stop();
      }
    } on Object {
      // Session already gone.
    }
    try {
      await _recorder?.stop();
    } on Object {
      // Not recording locally.
    }
  }

  Future<void> _startOnce(int token) async {
    // The draft the turn starts on. The talk mode strips the live
    // hypothesis with it before it sends the words.
    _prefix = draftPrefix?.call() ?? '';
    await engine.ensurePrefs();
    if (_startAborted(token)) return;
    final localReadyInitial = await engine.localAsrReady();
    if (_startAborted(token)) return;
    final choice = decideAsrFallback(
      systemStarted: false,
      localReady: localReadyInitial,
      alreadyFellBack: false,
      engine: engine.asrEngine,
    );
    if (choice != AsrFallbackChoice.local) {
      // 选了本地但模型缺失/校验未过时，localAsrReady 一直是 false。
      // 先试系统识别，别只 toast「稍后再试」就结束。
      final started = await _startSystem(token);
      if (started || _startAborted(token) || _cloudRetryActive) return;
      // The system recognizer never came up. Ask again: the model may have
      // finished downloading while initialize() was in flight. An old false
      // here would short-circuit the local path below.
      final readyNow = await engine.localAsrReady();
      if (_startAborted(token)) return;
      if (decideAsrFallback(
            systemStarted: false,
            localReady: readyNow,
            alreadyFellBack: false,
            engine: engine.asrEngine,
          ) ==
          AsrFallbackChoice.retryLater) {
        await _fallbackLocal(localReady: false, token: token);
        return;
      }
      await _fallbackLocal(localReady: readyNow, token: token);
      return;
    }
    await _fallbackLocal(localReady: localReadyInitial, token: token);
  }

  Future<void> _recoverSilent(int token) async {
    if (_startAborted(token)) return;
    // Retire first: stop()'s late terminal state must not clear the local
    // capture that starts right after.
    _retire();
    await _stopPlatform(discard: true);
    level.value = null;
    listening = false;
    _notify();
    if (_startAborted(token)) return;
    final ready = await engine.localAsrReady();
    if (_startAborted(token)) return;
    await _fallbackLocal(localReady: ready, token: token);
  }

  Future<void> _fallbackLocal({required bool localReady, required int token}) async {
    if (_startAborted(token)) return;
    activeAsr = AsrEngine.local;
    // A new turn: the words of the last one are not delivered again.
    _delivered = false;
    _notify();
    if (!localReady) {
      final msg = messages();
      if (!nativeVoiceSupported()) {
        final reason = _systemReason;
        toast(
          reason.isEmpty
              ? msg.missingEngine
              : (msg.missingEngineWith?.call(reason) ?? msg.missingEngine),
        );
        sink.onTurnFailed();
        return;
      }
      onLocalModelNeeded();
      toast(msg.downloading);
      sink.onTurnFailed();
      return;
    }
    await _localDictate(token);
  }

  /// Why the system recognizer did not come up, when it said so. Only a
  /// failure with no engine left shows it.
  String _systemReason = '';

  /// System recognition writes straight into the composer. Returns false when
  /// the recognizer never started, so the caller can fall back.
  ///
  /// On-device recognition is tried first: without it every listen goes to
  /// the default (usually cloud) recognizer, which hears nothing on a phone
  /// without GMS or network. A phone with no on-device model refuses that
  /// attempt outright, so the second try keeps the default recognizer.
  Future<bool> _startSystem(int token) async {
    if (_startAborted(token)) return false;
    if (await _startSystemWith(onDevice: true, token: token)) return true;
    if (_startAborted(token) || _cloudRetryActive) return false;
    return _startSystemWith(onDevice: false, token: token);
  }

  /// Retries the default (cloud) system recognizer after an asynchronous
  /// `onDevice: true` refusal, falling back to local SenseVoice if that also
  /// fails.
  Future<void> _retrySystemCloud(int token) async {
    if (_cloudRetryActive || _startAborted(token)) return;
    _cloudRetryActive = true;
    try {
      _retire();
      await _stopPlatform(discard: true);
      level.value = null;
      listening = false;
      _notify();
      if (_startAborted(token)) return;
      if (await _startSystemWith(onDevice: false, token: token)) return;
      if (_startAborted(token)) return;
      final ready = await engine.localAsrReady();
      if (_startAborted(token)) return;
      await _fallbackLocal(localReady: ready, token: token);
    } finally {
      _cloudRetryActive = false;
    }
  }

  Future<bool> _startSystemWith({required bool onDevice, required int token}) async {
    if (_startAborted(token)) return false;
    final gen = ++_gen;
    final bool ok;
    try {
      ok = await _speech
          .initialize(
            onError: (err) {
              if (!_owns(gen)) return;
              final code = err.errorMsg;
              if (onDevice &&
                  systemListenOnDeviceUnsupported(code) &&
                  _words.trim().isEmpty) {
                // On-device model missing/unsupported: retry default system
                // recognizer immediately instead of waiting out the watchdog.
                unawaited(_retrySystemCloud(token));
                return;
              }
              if (_words.trim().isNotEmpty) {
                _finishTurn(_words);
                return;
              }
              if (systemListenErrorRequiresFallback(code)) {
                // Recognizer/network/server failed mid-session: fall back to
                // local SenseVoice immediately instead of stalling.
                _systemReason = code;
                unawaited(_recoverSilent(token));
                return;
              }
              // Normal empty/no-match error: reset the chrome, keep the
              // generation open briefly for a trailing finalResult, and
              // report an empty turn if the watchdog was already disarmed.
              _markUiReset();
              if (_watchdog == null) _armEmptyGrace(gen);
            },
            onStatus: (status) {
              if (!_owns(gen)) return;
              if (!listenStatusEndsTurn(status)) {
                _cancelWatchdog();
                return;
              }
              if (_words.trim().isNotEmpty) {
                _finishTurn(_words);
                return;
              }
              _completeFinalWaiter();
              _markUiReset();
              if (_watchdog == null) _armEmptyGrace(gen);
            },
          )
          .timeout(kSystemInitTimeout);
    } on Object catch (e) {
      _systemReason = '$e';
      _retire();
      return false;
    }
    if (!ok || _startAborted(token)) return false;
    _prefix = draftPrefix?.call() ?? '';
    _words = '';
    _lastSystemLevelPublish = null;
    final fallbackLocaleId = localeId();
    _uiReset = false;
    try {
      // initialize() returning true still does not prove a recognizer
      // exists: speech_to_text 7.x drops the platform bool and Android
      // answers success(true) with a null recognizer. Probe before opening
      // the mic so a missing recognizer falls back immediately, ignoring any
      // stale lastError left over from a previous session or on-device attempt.
      final before = await _probe(fallbackLocaleId, ignoreStaleError: true);
      if (_startAborted(token)) return false;
      if (systemListenUnavailable(before.probe)) {
        _systemReason = systemListenProbeReason(before.probe);
        _retire();
        return false;
      }
      _begin(AsrEngine.system);
      final params = SystemListenParams(
        localeId: before.localeId,
        onDevice: onDevice,
      );
      await _speech.listen(
        listenOptions: stt.SpeechListenOptions(
          localeId: params.localeId,
          partialResults: params.partialResults,
          listenFor: params.listenFor,
          pauseFor: params.pauseFor,
          listenMode: stt.ListenMode.dictation,
          onDevice: params.onDevice,
        ),
        onSoundLevelChange: (db) {
          if (!_owns(gen) || _disposed) return;
          _cancelWatchdog();
          final now = DateTime.now();
          if (shouldPublishListenLevel(
            now: now,
            lastPublish: _lastSystemLevelPublish,
          )) {
            level.value = normalizeSystemSoundLevel(
              db,
              isIos: defaultTargetPlatform == TargetPlatform.iOS ||
                  defaultTargetPlatform == TargetPlatform.macOS,
            );
            _lastSystemLevelPublish = now;
          }
        },
        onResult: (result) {
          if (!_owns(gen) || _disposed) return;
          _cancelWatchdog();
          final words = cleanAsrTranscript(result.recognizedWords);
          if (words.isNotEmpty) {
            _words = words;
            sink.onPreview(applyRecognitionHypothesis(_prefix, words));
          }
          // Both dictation and talk modes stream partials live and finish on
          // `finalResult` (or terminal status / explicit stop) so multi-word
          // sentences are never truncated after the first syllable.
          if (result.finalResult) {
            _finishTurn(_words);
          }
        },
      );
    } on Object catch (e) {
      _systemReason = '$e';
      _retire();
      level.value = null;
      listening = false;
      _notify();
      return false;
    }
    if (_startAborted(token) || (onDevice && _cloudRetryActive)) {
      if (_startAborted(token) && !listening) {
        unawaited(_stopPlatform(discard: true));
      }
      return false;
    }
    // listen() returned normally, which still does not prove a recognizer
    // exists. Probe once more: a recognizer that died, lost permission or
    // lost its languages must fall back now, not after the watchdog.
    final after = await _probe(fallbackLocaleId);
    if (_startAborted(token) || (onDevice && _cloudRetryActive)) {
      if (_startAborted(token) && !listening) {
        unawaited(_stopPlatform(discard: true));
      }
      return false;
    }
    if (systemListenUnavailable(after.probe)) {
      _systemReason = systemListenProbeReason(after.probe);
      _retire();
      try {
        await _speech.stop();
      } on Object {
        // Never started.
      }
      level.value = null;
      listening = false;
      _notify();
      return false;
    }
    _armWatchdog(gen, token);
    return true;
  }

  /// Ends the turn: the session is retired, the listening chrome is dropped
  /// and the page is told what was heard.
  void _finishTurn(String words) {
    _retire();
    _completeFinalWaiter();
    level.value = null;
    listening = false;
    _notify();
    final text = cleanAsrTranscript(words);
    _delivered = true;
    if (text.isEmpty) {
      _reportEmpty(0);
      return;
    }
    sink.onTurnText(text, previewed: true, audioMs: 0);
  }

  /// A turn that produced nothing usable.
  ///
  /// [audioMs] above 0 means the capture was too short to transcribe; 0
  /// means the recognizer produced nothing. Dictation says so with a toast,
  /// talk mode stays quiet and opens the next turn instead.
  void _reportEmpty(int audioMs) {
    if (mode == VoiceSessionMode.dictation) {
      final msg = messages();
      toast(
        audioMs > 0
            ? (msg.tooShortWith?.call(audioMs) ?? msg.notHeard)
            : msg.notHeard,
      );
    }
    sink.onEmptyTurn(audioMs: audioMs);
  }

  Future<({SystemListenProbe probe, String? localeId})> _probe(
    String fallbackLocaleId, {
    bool ignoreStaleError = false,
  }) async {
    var granted = false;
    var timedOut = false;
    try {
      granted = await _speech.hasPermission.timeout(kSystemListenProbeTimeout);
    } on TimeoutException {
      timedOut = true;
    } on Object {
      granted = false;
    }
    var locales = const <stt.LocaleName>[];
    if (!timedOut) {
      try {
        locales = await _speech.locales().timeout(kSystemListenProbeTimeout);
      } on TimeoutException {
        timedOut = true;
      } on Object {
        locales = const [];
      }
    }
    final err = ignoreStaleError ? null : _speech.lastError;
    return (
      probe: SystemListenProbe(
        permissionGranted: timedOut || granted,
        localeCount: locales.length,
        permanentError: err?.permanent ?? false,
        errorCode: err?.errorMsg ?? '',
        timedOut: timedOut,
      ),
      localeId: pickAsrLocale(locales, fallbackLocaleId: fallbackLocaleId),
    );
  }

  Future<void> _localDictate(int token) async {
    final msg = messages();
    final ready = await engine.localAsrReady();
    if (_startAborted(token)) return;
    if (!ready) {
      if (!nativeVoiceSupported()) {
        toast(msg.missingEngine);
        sink.onTurnFailed();
        return;
      }
      onLocalModelNeeded();
      toast(msg.downloading);
      sink.onTurnFailed();
      return;
    }
    final wasHoldToTalk = holdToTalk;
    final turnDone = Completer<void>();
    _localTurnDone = turnDone;
    _localCancelled = false;
    _localStopRequested = false;
    try {
      final pcm = await _capturePcm(token);
      if (_localCancelled || _startAborted(token)) return;
      if (pcm == null) {
        // The capture already said why (no permission, mic would not open).
        sink.onTurnFailed();
        return;
      }
      final audioMs = pcm.length ~/ 32;
      if (pcm.length < kLocalMinPcmBytes) {
        _reportEmpty(audioMs);
        return;
      }
      _setRecognizing(true);
      _installStageHandler();
      try {
        final text = cleanAsrTranscript(await engine.transcribe(pcm));
        if (_localCancelled || _disposed) return;
        if (isUsableAsrTranscript(text)) {
          _delivered = true;
          sink.onTurnText(text, previewed: false, audioMs: audioMs);
        } else {
          _reportEmpty(audioMs);
        }
      } on Object catch (error) {
        if (_localCancelled || _disposed) return;
        // Say what the engine said: "识别失败" alone left a downloaded model
        // that fails to load indistinguishable from a silent microphone.
        final reason = '$error'.trim();
        if (!await engine.localAsrReady()) {
          // Weights were dropped by a failed verification. Retry the system
          // path only when the user chose local and we came from system.
          if (engine.asrEngine == AsrEngine.local) {
            if (await _startSystem(token)) return;
          }
          if (!nativeVoiceSupported()) {
            toast(msg.missingEngine);
            sink.onTurnFailed();
            return;
          }
          onLocalModelNeeded();
          toast(msg.downloading);
          sink.onTurnFailed();
          return;
        }
        if (mode == VoiceSessionMode.dictation || wasHoldToTalk) {
          toast(
            reason.isEmpty
                ? msg.transcribeFailed
                : msg.transcribeFailedWith(reason),
          );
          sink.onTurnFailed();
          return;
        }
        // A timeout is not "nothing was heard": the person waited a minute and
        // a half for an answer. Say so — in talk mode too, where a failed turn
        // would otherwise be silent.
        if (error is VoiceTimeout) {
          toast(msg.transcribeFailedWith(reason));
        }
        // Talk mode: a failed transcription is not a reason to leave the
        // voice assistant. Listen again, quietly.
        sink.onEmptyTurn(audioMs: audioMs);
      } finally {
        _removeStageHandler();
        _preparing = false;
        _setRecognizing(false);
      }
    } finally {
      if (!turnDone.isCompleted) turnDone.complete();
      if (identical(_localTurnDone, turnDone)) _localTurnDone = null;
    }
  }

  Future<Uint8List?> _capturePcm(int token) async {
    final recorder = _recorder ??= sharedRecorder();
    final msg = messages();
    final granted = await recorder.hasPermission();
    if (_startAborted(token)) return null;
    if (_localStopRequested) return Uint8List(0);
    if (!granted) {
      toast(msg.micPermission);
      return null;
    }
    late final Stream<Uint8List> stream;
    try {
      stream = await recorder.startStream(
        const RecordConfig(
          encoder: AudioEncoder.pcm16bits,
          sampleRate: 16000,
          numChannels: 1,
        ),
      );
    } on Object {
      if (!_startAborted(token) && !_localStopRequested) {
        toast(msg.micOpenFailed);
      }
      return null;
    }
    if (_startAborted(token) || _localStopRequested) {
      try {
        await recorder.stop();
      } on Object {
        // Already stopped.
      }
      return _localStopRequested ? Uint8List(0) : null;
    }
    _begin(AsrEngine.local);
    level.value = 0;
    final buf = BytesBuilder(copy: false);
    var hasSpeech = false;
    var lastLoud = DateTime.now();
    DateTime? lastLevelPublish;
    double? lastRms;
    var levelPending = false;
    var stopped = false;
    try {
      await for (final chunk in stream) {
        if (!listening || _disposed || _localCancelled || _localStopRequested) {
          break;
        }
        buf.add(chunk);
        var sum = 0.0;
        final n = chunk.length ~/ 2;
        for (var i = 0; i < n; i++) {
          final sample = (chunk[i * 2] | (chunk[i * 2 + 1] << 8)).toSigned(16);
          sum += sample * sample;
        }
        final rms = n > 0 ? math.sqrt(sum / n) : 0.0;
        lastRms = rms;
        final now = DateTime.now();
        final publish = shouldPublishListenLevel(
          now: now,
          lastPublish: lastLevelPublish,
        );
        levelPending = !publish;
        if (!_disposed && publish) {
          level.value = normalizeListenLevel(rms);
          lastLevelPublish = now;
        }
        if (rms > kLocalSpeechRmsThreshold) {
          hasSpeech = true;
          lastLoud = now;
        }
        final totalMs = buf.length / 32;
        final silenceMs = now.difference(lastLoud).inMilliseconds;
        // While holding a push-to-talk button, never cut off the user on short
        // thinking pauses; only cap at the max duration.
        final shouldAutoStop = holdToTalk
            ? totalMs > kLocalMaxCaptureMs
            : (hasSpeech &&
                    totalMs > 600 &&
                    silenceMs > kLocalPostSpeechSilenceMs) ||
                (!hasSpeech && totalMs > kLocalNoSpeechTimeoutMs) ||
                totalMs > kLocalMaxCaptureMs;
        if (shouldAutoStop) {
          stopped = true;
          try {
            await recorder.stop();
          } on Object {
            // Already stopped.
          }
          break;
        }
      }
    } on Object {
      // Stream error ends the turn with whatever was captured.
    }
    if (!_disposed && levelPending && lastRms != null) {
      level.value = normalizeListenLevel(lastRms);
      // One frame so the last level paints before it is cleared.
      await Future<void>.delayed(kListenLevelFlushHold);
    }
    if (!stopped) {
      try {
        await recorder.stop();
      } on Object {
        // Already stopped.
      }
    }
    if (!_disposed) {
      level.value = null;
      listening = false;
      _notify();
    }
    return buf.takeBytes();
  }

  void dispose() {
    _disposed = true;
    _cancelRequested = true;
    _startToken++;
    _localCancelled = true;
    _retire();
    _completeFinalWaiter();
    final localDone = _localTurnDone;
    _localTurnDone = null;
    if (localDone != null && !localDone.isCompleted) {
      localDone.complete();
    }
    listening = false;
    recognizing = false;
    level.value = null;
    unawaited(_stopPlatform(discard: true));
    level.dispose();
  }
}

/// Composer dictation for one page: a [VoiceSessionController] whose sink
/// writes into a [TextEditingController].
///
/// Kept as a named class so a page that only ever dictates does not have to
/// know about modes or sinks.
class ComposerDictation {
  ComposerDictation({
    required TextEditingController controller,
    required VoiceEngine engine,
    required void Function(String message) toast,
    required String Function() localeId,
    required void Function() onLocalModelNeeded,
    required bool Function() nativeVoiceSupported,
    required bool voiceInputSupported,
    required DictationMessages Function() messages,
  }) : _session = VoiceSessionController(
          engine: engine,
          toast: toast,
          localeId: localeId,
          onLocalModelNeeded: onLocalModelNeeded,
          nativeVoiceSupported: nativeVoiceSupported,
          voiceInputSupported: voiceInputSupported,
          messages: messages,
          mode: VoiceSessionMode.dictation,
          sink: ComposerVoiceSink(controller: controller),
          draftPrefix: () => controller.text,
        );

  final VoiceSessionController _session;

  ValueListenable<double?> get level => _session.level;
  bool get listening => _session.listening;
  bool get recognizing => _session.recognizing;
  bool get preparing => _session.preparing;
  AsrEngine get activeAsr => _session.activeAsr;

  /// The page repaints when a status line changes.
  set onStateChanged(VoidCallback? callback) =>
      _session.onStateChanged = callback;

  String? statusText({
    required String listenSystem,
    required String listenLocal,
    required String recognizingSystem,
    required String recognizingLocal,
    String? preparing,
  }) =>
      _session.statusText(
        listenSystem: listenSystem,
        listenLocal: listenLocal,
        recognizingSystem: recognizingSystem,
        recognizingLocal: recognizingLocal,
        preparing: preparing,
      );

  /// Test seam: puts the controller in the state a running dictation has,
  /// without the platform recognizer.
  @visibleForTesting
  void debugSetState({
    required bool listening,
    required bool recognizing,
    required bool local,
  }) =>
      _session.debugSetState(
        listening: listening,
        recognizing: recognizing,
        local: local,
      );

  Future<void> toggle() => _session.toggle();

  Future<void> cancel() => _session.cancel();

  void dispose() => _session.dispose();
}

/// Toast wording for one page, resolved from its localizations.
class DictationMessages {
  final String missingEngine;

  /// Same failure with the platform's own reason, when the page has a
  /// wording for it. Null keeps the plain [missingEngine].
  final String Function(String reason)? missingEngineWith;

  final String downloading;
  final String notHeard;

  /// Audio too short to transcribe, with its length in milliseconds. Null
  /// keeps the plain [notHeard].
  final String Function(int milliseconds)? tooShortWith;

  final String transcribeFailed;

  /// Same failure, with the engine's own words so a broken model load is not
  /// reported as a silent microphone.
  final String Function(String reason) transcribeFailedWith;
  final String micPermission;
  final String micOpenFailed;

  const DictationMessages({
    required this.missingEngine,
    this.missingEngineWith,
    required this.downloading,
    required this.notHeard,
    this.tooShortWith,
    required this.transcribeFailed,
    required this.transcribeFailedWith,
    required this.micPermission,
    required this.micOpenFailed,
  });
}
