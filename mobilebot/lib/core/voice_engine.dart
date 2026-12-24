/// Voice engine orchestration — settings (engine/voice prefs), lazy native
/// loads, synthesis + playback, local transcription. Heavy FFI calls run on
/// one resident worker isolate ([VoiceWorker]) so the UI thread never blocks
/// on a 2–8s inference and a turn does not pay Isolate.run spawn plus a
/// fresh dlopen.
library;

import 'dart:async';
import 'package:audioplayers/audioplayers.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:speech_to_text/speech_to_text.dart' show LocaleName;

import 'locale.dart';
import 'native_voice.dart';
import 'voice_assets.dart';
import 'voice_metrics.dart';
import 'voice_worker.dart';

enum TtsEngine { system, kokoro }

/// 'system' = speech_to_text; 'local' = bundled SenseVoice (used when the
/// platform recognizer is unavailable, e.g. GMS-free devices).
enum AsrEngine { system, local }

/// How the local recognition engine should use the hardware.
///
/// `auto` uses the accelerator when the device has one, `cpu` never
/// compiles or uses it, and `npu` asks for it and wants to be told when it
/// does not take effect. The engine reads the preference when it loads the
/// model, so a change takes effect at the next load.
enum AsrAccel { auto, cpu, npu }

/// A voice operation that did not finish in time.
///
/// The message is the person's wording, not the framework's: it is shown as
/// the reason the recognition failed, so a "Bad state: …" prefix would leak
/// the implementation into the interface.
class VoiceTimeout implements Exception {
  const VoiceTimeout(this.message);

  /// The reason, already in the user's language.
  final String message;

  @override
  String toString() => message;
}

/// The two labels of the backend strip at the top of the assistant page.
///
/// The strip names the engines that are live, so a person can see which
/// one ran. The choice is made here, away from the widget, so it can be
/// checked without a phone.
({String asr, String tts}) voiceEngineLabels({
  required AsrEngine asr,
  required TtsEngine tts,
  required String asrSystem,
  required String asrLocal,
  required String ttsSystem,
  String accel = '',
  String ttsAccel = '',
}) => (
  // The accelerator rides along with the label: "on-device recognition ·
  // npu" says which phone this is, "on-device recognition" alone does not.
  asr: asr == AsrEngine.local
      ? (accel.isEmpty ? asrLocal : '$asrLocal · $accel')
      : asrSystem,
  // The voice model names its own path the same way: "Kokoro · npu" says
  // the text encoder sits on the accelerator, "Kokoro" alone does not.
  tts: tts == TtsEngine.kokoro
      ? (ttsAccel.isEmpty ? 'Kokoro' : 'Kokoro · $ttsAccel')
      : ttsSystem,
);

/// The recognizer locale for dictation, picked from what the platform
/// recognizer actually offers. 'zh_CN' used to be hardcoded — on a
/// recognizer without it the listen intent carries
/// EXTRA_LANGUAGE=zh-CN and recognition dies with
/// language-not-supported before a single word is heard. Preference:
/// mainland zh first, any other Chinese locale next. A non-empty list
/// with no Chinese locale returns null so the recognizer keeps its own
/// default.
///
/// An empty list must not return null. speech_to_text 7.4 on Android
/// turns a missing localeId into `Locale.getDefault().toLanguageTag()`
/// (`zh-Hans-CN`) and some OEM recognizers reject that listen outright.
String? pickAsrLocale(
  List<LocaleName> available, {
  String? fallbackLocaleId,
}) {
  String? best;
  var bestScore = 0;
  for (final l in available) {
    final id = l.localeId.toLowerCase().replaceAll('_', '-');
    final score = id == 'zh-cn'
        ? 4
        : (id == 'zh' || id.startsWith('zh-'))
        ? 3
        : 0;
    if (score > bestScore) {
      best = l.localeId;
      bestScore = score;
    }
  }
  if (bestScore > 0) return best;
  if (available.isNotEmpty) return null;
  final fallback = fallbackLocaleId?.trim();
  if (fallback != null && fallback.isNotEmpty) return fallback;
  return 'zh_CN';
}

/// One spoken segment of a readback: its text, the synthesized WAV once it
/// exists, or the error that stopped it.
class _SpeechSegment {
  _SpeechSegment(this.text);
  final String text;
  Uint8List? wav;
  String? error;
  Future<Uint8List?>? pending;

  /// How long the synthesis of this segment took, in milliseconds.
  int inferMs = 0;
}

final voiceEngineProvider = Provider<VoiceEngine>((ref) {
  final engine = VoiceEngine();
  // The engine reports what it did into the metrics the diagnostics sheet
  // reads.
  engine.metrics = ref.watch(voiceMetricsProvider);
  return engine;
});

class VoiceEngine {
  final AudioPlayer _player = AudioPlayer();
  void Function()? _onDone;

  /// Where the measurements go.
  ///
  /// Null when nobody is listening (a test, a headless tool): the engine
  /// then measures nothing and behaves exactly as before.
  VoiceMetrics? metrics;

  VoiceEngine() {
    _player.onPlayerComplete.listen((_) => _onPlayerComplete());
  }
  final VoiceAssets assets = VoiceAssets();

  /// (stage, progress 0..1) of the background model download, or null when
  /// idle/done. The settings sheet mirrors this so an auto-download started
  /// at launch still shows its progress to a user who opens the sheet.
  final ValueNotifier<({String stage, double progress})?> downloadProgress =
      ValueNotifier(null);

  static const _kTtsEngine = 'voice.tts.engine';
  static const _kTtsVoice = 'voice.tts.voice';
  static const _kAsrEngine = 'voice.asr.engine';
  static const _kAsrAccel = 'voice.asr.hwaccel';
  static const _kLiveTranscript = 'voice.asr.liveTranscript';

  TtsEngine ttsEngine = TtsEngine.system;
  AsrEngine asrEngine = AsrEngine.system;

  /// The accelerator preference. Read with the other preferences; applied
  /// when the model is loaded.
  AsrAccel asrAccel = AsrAccel.auto;

  /// Whether the words being recognized are shown live while the person
  /// talks.
  ///
  /// On by default: the live text is what makes a hold-to-talk turn feel
  /// like a conversation instead of a guess. Only the system recognizer
  /// reports partials, so this has nothing to show when the local engine
  /// is the one listening.
  bool liveTranscript = true;

  String ttsVoice = 'zf_xiaoyi';

  bool _ttsLoaded = false;
  bool _asrLoaded = false;

  /// The one read of the preferences.
  ///
  /// A second caller waits for the same read instead of returning with the
  /// fields still empty — a page that asks for the preferences while the
  /// first read is still running would otherwise read the defaults.
  Future<void>? _prefsLoad;

  /// How many recognitions are running. A reload waits for them: unloading
  /// the model under a running recognition would fail it halfway.
  int _asrBusy = 0;

  /// A reload that had to wait for a running recognition.
  bool _asrReloadPending = false;

  Future<void> ensurePrefs() async {
    final pending = _prefsLoad;
    if (pending != null) return pending;
    final load = _readPrefs();
    _prefsLoad = load;
    return load;
  }

  Future<void> _readPrefs() async {
    final p = await SharedPreferences.getInstance();
    ttsEngine = p.getString(_kTtsEngine) == 'kokoro'
        ? TtsEngine.kokoro
        : TtsEngine.system;
    asrEngine = p.getString(_kAsrEngine) == 'local'
        ? AsrEngine.local
        : AsrEngine.system;
    asrAccel = switch (p.getString(_kAsrAccel)) {
      'cpu' => AsrAccel.cpu,
      'npu' => AsrAccel.npu,
      _ => AsrAccel.auto,
    };
    final v = p.getString(_kTtsVoice);
    if (v != null && VoiceAssets.voiceIds.contains(v)) ttsVoice = v;
    liveTranscript = p.getBool(_kLiveTranscript) ?? true;
  }

  Future<void> setTtsEngine(TtsEngine e) async {
    ttsEngine = e;
    final p = await SharedPreferences.getInstance();
    await p.setString(_kTtsEngine, e.name);
  }

  Future<void> setAsrEngine(AsrEngine e) async {
    asrEngine = e;
    final p = await SharedPreferences.getInstance();
    await p.setString(_kAsrEngine, e.name);
  }

  /// Applies a new accelerator preference.
  ///
  /// The engine reads the preference when it loads the model, so the model
  /// is unloaded afterwards: the next recognition loads it again with the
  /// new setting. A recognition that is running right now is left alone —
  /// unloading under it would fail it halfway.
  /// True when the choice reached the engine.
  ///
  /// The engine cannot read the app's preferences, so the choice travels
  /// in a file next to the model. When that file cannot be written the
  /// choice would be a lie — the engine would keep the old behaviour — so
  /// nothing changes and the caller is told.
  Future<bool> setAsrAccel(AsrAccel value) async {
    // The preference travels next to both models: the recognition engine
    // and the voice model each pick their accelerator when they load.
    if (!await VoiceAssets.writeAccelPref(value.name)) return false;
    asrAccel = value;
    final p = await SharedPreferences.getInstance();
    await p.setString(_kAsrAccel, value.name);
    await reloadAsr();
    // The voice model reads the same preference when it loads, so it has to
    // be loaded again as well — otherwise "CPU" would be a lie for the
    // readback. The generation bump invalidates a load that is still in
    // flight with the old setting.
    _ttsLoaded = false;
    _ttsVoiceGen++;
    return true;
  }

  /// Drops the loaded model so the next recognition loads it again.
  Future<void> reloadAsr() async {
    if (_asrBusy > 0) {
      // A recognition is running: it has to finish on the model it started
      // with. The reload waits for it.
      _asrReloadPending = true;
      return;
    }
    await _doReloadAsr();
  }

  Future<void> _doReloadAsr() async {
    // Bump generation even when a load is still in flight so a stale load
    // with the old accelerator setting cannot mark `_asrLoaded = true`.
    _asrLoadGen++;
    _asrLoading = null;
    final wasLoaded = _asrLoaded;
    _asrLoaded = false;
    _asrPathSnapshot = null;
    if (!wasLoaded) return;
    await VoiceWorker.unloadAsr();
  }

  /// Turns the live transcript on or off.
  ///
  /// The choice is read by the chat pages when they build, so it takes
  /// effect on the next turn without a restart.
  Future<void> setLiveTranscript(bool value) async {
    liveTranscript = value;
    final p = await SharedPreferences.getInstance();
    await p.setBool(_kLiveTranscript, value);
  }

  Future<void> setTtsVoice(String id) async {
    if (!VoiceAssets.voiceIds.contains(id)) return;
    ttsVoice = id;
    _ttsLoaded = false; // reload with the new voice next speak
    _ttsVoiceGen++; // an in-flight load for the old voice must not mark loaded
    final p = await SharedPreferences.getInstance();
    await p.setString(_kTtsVoice, id);
  }

  /// Whether the voice model is loaded right now.
  ///
  /// After a change of the accelerator the model has to be loaded again — the
  /// new choice is read when the model loads — so this says whether that
  /// already happened.
  bool get ttsLoaded => _ttsLoaded;

  /// Test only: pretends the voice model is loaded.
  ///
  /// The real path needs the native library, which a test machine does not
  /// have; this is how the "load it again" behaviour is checked there.
  @visibleForTesting
  void debugMarkTtsLoaded() => _ttsLoaded = true;

  /// The local library actually opened and has every export. `supported`
  /// alone only says dlopen returned a handle; a partial build opens and then
  /// throws on the first call, which reads as "no engine" forever.
  bool get kvAvailable => NativeVoice.usable;

  bool get kokoroAvailable => kvAvailable;

  Future<bool> kokoroReady() async =>
      kokoroAvailable && await VoiceAssets.ttsReady();

  Future<bool> localAsrReady() async =>
      kvAvailable && await VoiceAssets.asrReady();

  /// Fire-and-forget model provisioning, kicked at app start. Restores are
  /// free (files already in the external media dir); a fresh install
  /// downloads ~330 MB in the background — no user action needed.
  Future<void> autoEnsure({String? hubBase}) async {
    // A failed download leaves a red line on the assistant page, and the
    // page has no other way to get rid of it: a new attempt takes it away.
    // Only a failure is cleared — a download in flight keeps its bar, and a
    // second caller joins that download instead of starting another one.
    final current = downloadProgress.value;
    if (current != null && current.progress < 0) {
      downloadProgress.value = null;
    }
    // The probe result is cached for the process: the .so lives inside the
    // APK and cannot be swapped without a restart, so re-opening it on every
    // call only leaks a dlopen refcount and re-runs the export checks. A
    // replaced library is picked up on the next launch, when `_probed` is
    // false again. Callers that must force a re-probe (an explicit retry)
    // call `NativeVoice.resetProbe()` first.
    if (!NativeVoice.usable) return;
    // Overlap isolate spawn with the model check. The common case is that
    // the files are already on disk, and that used to return before any
    // worker existed, so the first utterance still paid the spawn.
    unawaited(VoiceWorker.warm());
    if (await kokoroReady() && await localAsrReady()) return;
    try {
      await assets.ensureAll(
        hubBase: hubBase,
        onProgress: (s, p) => downloadProgress.value = (stage: s, progress: p),
      );
    } on Object catch (e) {
      downloadProgress.value = (
        stage: sharedL10n.voiceStageDownloadFailed('$e'),
        progress: -1,
      );
      return;
    }
    downloadProgress.value = null;
  }

  /// Whether Kokoro should handle readback right now.
  Future<bool> get useKokoro async {
    await ensurePrefs();
    return ttsEngine == TtsEngine.kokoro && await kokoroReady();
  }

  // In-flight engine loads, shared by concurrent callers so two speaks (or
  // two transcribes) started together do not each reload the same Go-side
  // manager. Cleared in `finally` so a failure can be retried by the next call.
  Future<String?>? _ttsLoading;
  Future<String?>? _asrLoading;
  int _ttsVoiceGen = 0;

  Future<String?> _ensureTtsLoaded() async {
    if (!NativeVoice.usable) return 'native voice unavailable';
    if (_ttsLoaded) return null;
    final inFlight = _ttsLoading;
    if (inFlight != null) return inFlight;
    final gen = _ttsVoiceGen;
    final voice = ttsVoice;
    // Read the snapshots into locals. The worker call must not close over
    // `this` (the engine holds an AudioPlayer, which is not sendable).
    final model = _modelPathSnapshot!;
    final voiceDir = _voiceDirSnapshot!;
    final future = () async {
      try {
        final err = await _runTtsLoad(model, voiceDir, voice);
        // A voice switch mid-load must not mark the new voice as loaded.
        if (err == null && gen == _ttsVoiceGen) _ttsLoaded = true;
        return err;
      } finally {
        _ttsLoading = null;
      }
    }();
    _ttsLoading = future;
    return future;
  }

  // Static, and only the path strings cross to the worker. An instance
  // closure sent with the engine (it holds an AudioPlayer) fails in release
  // builds as an unsendable object.
  static Future<String?> _runTtsLoad(
    String model,
    String voiceDir,
    String voice,
  ) => VoiceWorker.loadTts(model, voiceDir, voice);

  static Future<Uint8List> _runTts(String text, double speed) =>
      VoiceWorker.tts(text, speed: speed);

  // Paths are looked up once and snapshotted for the worker isolate (the
  // isolate can't call path_provider).
  String? _modelPathSnapshot;
  String? _voiceDirSnapshot;
  String? _asrPathSnapshot;

  Future<void> _snapshotPaths() async {
    _modelPathSnapshot ??= await VoiceAssets.kokoroPath();
    _voiceDirSnapshot ??= await VoiceAssets.voiceDir();
    _asrPathSnapshot ??= await VoiceAssets.asrPath();
  }

  // ---- Speech queue ------------------------------------------------------
  // Long replies used to be one up-front synthesis of the whole text, so
  // playback only started after every chunk had been generated, and a reply
  // over `_speechTextLimit` was simply cut off. The queue speaks in segments:
  // one segment is synthesized while the previous one plays, so the first
  // audio starts after a single short inference.
  final List<_SpeechSegment> _segments = [];
  bool _speaking = false;
  int _speechGen = 0;
  double _speechSpeed = 1.0;

  /// True while a segmented readback owns the player (queued, generating or
  /// playing). The mic stays shut while this is true.
  bool get speaking => _speaking;

  /// Whether a segmented readback is in a lifecycle callback right now.
  /// A completion arriving outside one belongs to a clip the queue has
  /// already moved past — the single-clip path — and is ignored here.
  bool _speechCallback = false;

  void _onPlayerComplete() {
    if (_speechCallback) return;
    _onDone?.call();
  }

  /// Speak [segments] in order, reporting lifecycle changes through [onEvent]:
  /// `start` once (audio is about to play — load and the first synthesis are
  /// done), `idle` once when the queue drains, `failed` with a reason when
  /// synthesis or playback breaks (later segments still play). A cancelled
  /// queue (see [stopSpeaking]) fires no terminal event.
  /// Returns the error of the first failed segment, or null when every segment
  /// was spoken.
  Future<String?> speakSegments(
    List<String> segments, {
    required void Function(String event, String detail) onEvent,
    double speed = 1.0,
  }) async {
    final gen = ++_speechGen;
    _segments
      ..clear()
      ..addAll(
        segments.where((s) => s.trim().isNotEmpty).map(_SpeechSegment.new),
      );
    if (_segments.isEmpty) return null;
    _speechSpeed = speed > 0 ? speed : 1.0;
    _speaking = true;

    await _snapshotPaths();
    final loadErr = await _ensureTtsLoaded();
    if (gen != _speechGen) {
      return null;
    }
    if (loadErr != null) {
      _speechCallback = true;
      try {
        _finishSpeech(gen, onEvent);
      } finally {
        _speechCallback = false;
      }
      return loadErr;
    }
    // The first clip replaces whatever the player holds; stop() can emit the
    // PREVIOUS clip's completion asynchronously, so the callback flag is on
    // for it.
    _speechCallback = true;
    try {
      await _player.stop();
    } on Object {
      // A player with nothing to stop is not an error.
    } finally {
      _speechCallback = false;
    }
    final errors = <String>[];
    var started = false;
    // How long until the first clip is ready, and how long the synthesis of
    // the whole readback took. The model is loaded by now, so this is the
    // synthesis alone.
    final ready = Stopwatch()..start();
    int? firstReadyMs;
    var totalInferMs = 0;
    var totalChars = 0;
    for (var i = 0; gen == _speechGen && i < _segments.length; i++) {
      final wav = await _synthesizeSegment(i);
      if (gen != _speechGen) break;
      totalInferMs += _segments[i].inferMs;
      totalChars += _segments[i].text.length;
      if (wav == null) {
        final err = _segments[i].error ?? 'kokoro synthesize failed';
        errors.add(err);
        onEvent('failed', err);
        continue;
      }
      if (!started) {
        started = true;
        firstReadyMs ??= ready.elapsedMilliseconds;
        onEvent('start', '');
      }
      // Synthesize ahead: the next clip is ready while this one plays, so
      // playback rarely waits on inference after the first segment.
      if (i + 1 < _segments.length) unawaited(_synthesizeSegment(i + 1));
      try {
        await _playSegment(i, wav, gen, onEvent);
      } on Object catch (e) {
        errors.add('voice playback failed: $e');
        onEvent('failed', 'voice playback failed: $e');
      }
    }
    if (gen == _speechGen) {
      _speechCallback = true;
      try {
        _finishSpeech(gen, onEvent);
      } finally {
        _speechCallback = false;
      }
      // The readback drained: that is the only case worth measuring. A
      // cancelled queue synthesized half a reply, which says nothing.
      if (totalInferMs > 0 && totalChars > 0) {
        metrics?.recordTts(
          chars: totalChars,
          inferMs: totalInferMs,
          readyMs: firstReadyMs ?? 0,
          backend: 'kokoro',
          // The path the model runs on. It is read after the queue
          // drained: the weights are loaded by then, so the answer is
          // real and not a guess.
          accel: await _ttsAccel(),
        );
      }
    }
    return errors.isEmpty ? null : errors.first;
  }

  /// Synthesizes segments ahead of playback, so the next clip is ready while
  /// the current one is still playing. Failures are stored on the segment.
  Future<Uint8List?> _synthesizeSegment(int idx) async {
    final seg = _segments[idx];
    if (seg.wav != null || seg.error != null) return seg.wav;
    final pending = seg.pending;
    if (pending != null) return pending;
    final future = () async {
      final watch = Stopwatch()..start();
      try {
        final wav = await _runTts(seg.text, _speechSpeed);
        seg.inferMs = watch.elapsedMilliseconds;
        seg.wav = wav;
        return wav;
      } on Object catch (e) {
        seg.error = 'kokoro synthesize failed: $e';
        return null;
      }
    }();
    seg.pending = future;
    return future;
  }

  /// Plays one synthesized segment and waits for the player to finish it.
  /// The first segment replaces whatever the player holds, which is why
  /// [speakSegments] stops the previous clip only once, up front.
  Future<void> _playSegment(
    int idx,
    Uint8List wav,
    int gen,
    void Function(String, String) onEvent,
  ) async {
    final done = Completer<void>();
    _speechCallback = true;
    try {
      _onDone = () {
        if (!done.isCompleted) done.complete();
      };
      await _player.play(BytesSource(wav));
    } finally {
      _speechCallback = false;
    }
    await done.future;
    _onDone = null;
  }

  void _finishSpeech(int gen, void Function(String, String) onEvent) {
    if (gen != _speechGen) return;
    _speaking = false;
    _segments.clear();
    _onDone = null;
    onEvent('idle', '');
  }

  /// Cut a segmented readback short (mic press, page dispose, engine switch).
  /// The pending `_playSegment` wait ends on the player's complete event; the
  /// generation bump makes [speakSegments] drop the rest of the queue.
  Future<void> stopSpeaking() async {
    _speechGen++;
    _speaking = false;
    _segments.clear();
    _onDone = null;
    if (!_speechCallback) await _player.stop();
  }

  /// Load the engine, synthesize, play WAV — completion fires [onDone].
  /// Returns an error string instead of playing on failure.
  Future<String?> speakKokoro(
    String text, {
    double speed = 1.0,
    required void Function() onDone,
  }) async {
    await _snapshotPaths();
    final loadErr = await _ensureTtsLoaded();
    if (loadErr != null) return loadErr;
    final Uint8List wav;
    try {
      wav = await _runTts(text, speed);
    } on Object catch (e) {
      return 'kokoro synthesize failed: $e';
    }
    // Sequence matters: stop() can emit the PREVIOUS clip's completion
    // asynchronously. Arming _onDone only after play() starts means a stale
    // completion can never fire the new turn's callback (which would reopen
    // the mic while our own TTS is still playing → echo feedback).
    _onDone = null;
    try {
      await _player.stop();
      await _player.play(BytesSource(wav));
    } on Object catch (e) {
      return 'voice playback failed: $e';
    }
    _onDone = onDone;
    return null;
  }

  /// The generation of the current ASR load.
  ///
  /// A load that timed out is dropped from the slot, but its future may
  /// still complete later. The generation tells that late `finally` that
  /// the slot belongs to a newer load now, so it must not clear it.
  int _asrLoadGen = 0;

  Future<String?> _ensureAsrLoaded() async {
    if (!NativeVoice.usable) return 'native voice unavailable';
    if (_asrLoaded) return null;
    final inFlight = _asrLoading;
    if (inFlight != null) return inFlight;
    // The path is read into a local here, and the actual isolate work lives in
    // the static `_runAsrLoad`: a closure built inside an instance method picks
    // up `this` as its context (a sibling field write is enough), and sending
    // that context to a worker isolate fails in release/AOT builds with
    // "object is unsendable - Instance of 'VoiceEngine'" — the engine holds an
    // AudioPlayer.
    final model = _asrPathSnapshot;
    final gen = ++_asrLoadGen;
    final future = () async {
      try {
        if (model == null || !await VoiceAssets.asrReady()) {
          // Only the newest load owns the snapshot: a dropped one that
          // finishes later must not clear what a newer load resolved.
          if (gen == _asrLoadGen) _asrPathSnapshot = null;
          return 'asr model missing or failed validation';
        }
        final err = await _runAsrLoad(model);
        if (err == null) {
          if (gen == _asrLoadGen) {
            _asrLoaded = true;
            // The accelerator compile runs in the background: watch it, so
            // the page can say that it is still working on the graph.
            _watchNpuState();
          }
          return null;
        }
        // Header looked fine but the weights failed to load. Drop the file so
        // the next ensure does not treat the same bytes as ready forever.
        // Only the newest load may do that: a dropped load that fails
        // afterwards would delete the file a newer load just loaded.
        if (gen == _asrLoadGen) {
          _asrLoaded = false;
          _asrPathSnapshot = null;
          await VoiceAssets.rejectAsrFile();
        }
        return err;
      } finally {
        // Only the newest load owns the slot: a dropped one may still be
        // running and would clear a newer load's slot.
        if (gen == _asrLoadGen) _asrLoading = null;
      }
    }();
    _asrLoading = future;
    return future;
  }

  // Static, like _runTtsLoad: the worker receives the path or the PCM, not
  // the engine.
  static Future<String?> _runAsrLoad(String model) =>
      VoiceWorker.loadAsr(model);

  static Future<String> _runAsr(Uint8List pcm16) => VoiceWorker.asr(pcm16);

  /// Report each transcription step, so a silent microphone and a model that
  /// never finishes inference do not both look like "nothing happened".
  void Function(String stage)? onTranscribeStage;

  /// Upper bound for one transcription. Phone inference is seconds; a
  /// wedged native call used to leave the mic shut with no message at all.
  static const transcribeTimeout = Duration(seconds: 45);

  /// Upper bound for loading the model.
  ///
  /// The first load also compiles the accelerator graph, which is a one-off
  /// wait of its own — so it gets its own bound instead of borrowing the
  /// inference one. **The value is a suggested threshold, to be calibrated on
  /// a real phone**; it only has to be long enough for a first-time graph
  /// compile and short enough that a wedged one is reported instead of
  /// holding the page forever.
  static const modelLoadTimeout = Duration(seconds: 120);

  /// The accelerator the loaded model uses, when the library is new enough
  /// to say.
  ///
  /// An older library answers nothing, and the label is a nicety — never a
  /// reason to fail a transcription.
  Future<String> _asrAccel() async {
    if (metrics == null) return '';
    try {
      return await VoiceWorker.asrBackend();
    } on Object {
      return '';
    }
  }

  /// Where the accelerator compile of the loaded model is, when the
  /// library is new enough to say.
  ///
  /// "compiling", "ready" or "failed". An older library answers nothing,
  /// and the state is a nicety — never a reason to fail a recognition.
  Future<String> _npuState() async {
    if (metrics == null) return '';
    try {
      final seam = VoiceEngine.debugNpuState;
      if (seam != null) return await seam();
      return await VoiceWorker.asrNpuState();
    } on Object {
      return '';
    }
  }

  /// How often the compile state is read while a compile runs.
  ///
  /// The compile takes a minute on some phones. The state is read every
  /// few seconds so the page can say that it is still working on it.
  static Duration npuStatePoll = const Duration(seconds: 3);

  /// Test seam: reads the state of the accelerator compile.
  ///
  /// Null in the app: the engine asks the worker. A test answers for it,
  /// because a phone with an accelerator is not something a test can fake
  /// at the other end of the FFI.
  static Future<String> Function()? debugNpuState;

  /// Test seam: starts the watch of the accelerator compile.
  @visibleForTesting
  void debugWatchNpuState() => _watchNpuState();

  /// The watch of the accelerator compile, if one is running.
  Timer? _npuWatch;

  /// How many times the state was read for this compile.
  int _npuWatchReads = 0;

  /// Whether a read of the compile state is still on its way.
  bool _npuReadInFlight = false;

  /// How many times the state is read before the watch gives up.
  ///
  /// A compile that never finishes must not keep the phone asking forever.
  /// The compile gives up on its own after its own timeout, so the watch
  /// stops a little after that.
  static int npuStateWatchLimit = 120;

  /// Watches the accelerator compile of the loaded model.
  ///
  /// The compile runs in the background now, so the phone has to be able to
  /// say that it is still working on it. The watch stops as soon as the
  /// state changes, and it is cancelled when the engine goes away.
  void _watchNpuState() {
    _npuWatch?.cancel();
    _npuWatch = null;
    _npuWatchReads = 0;
    if (metrics == null) return;
    _npuWatch = Timer.periodic(npuStatePoll, (_) => unawaited(_readNpuState()));
    unawaited(_readNpuState());
  }

  /// Reads the state of the compile and stops the watch when it is over.
  Future<void> _readNpuState() async {
    // One read at a time: the state goes through the ASR worker, so a read
    // that is still waiting for the worker must not be followed by another
    // one (the queue would grow while a recognition runs).
    if (_npuReadInFlight) return;
    _npuReadInFlight = true;
    String state;
    try {
      state = await _npuState();
    } finally {
      _npuReadInFlight = false;
    }
    _npuWatchReads++;
    metrics?.setNpuState(state);
    if (state == 'compiling' && _npuWatchReads < npuStateWatchLimit) {
      return;
    }
    _npuWatch?.cancel();
    _npuWatch = null;
    if (state == 'compiling') {
      // The graph never came: the phone stops claiming that it is still
      // working on it.
      metrics?.setNpuState('');
    }
  }

  /// The path the loaded voice model runs on, when the library is new
  /// enough to say.
  ///
  /// An older library answers nothing, and the label is a nicety — never a
  /// reason to fail a synthesis.
  Future<String> _ttsAccel() async {
    if (metrics == null) return '';
    try {
      return await VoiceWorker.ttsBackend();
    } on Object {
      return '';
    }
  }

  /// PCM s16le mono 16 kHz → transcript (off-isolate).
  Future<String> transcribe(Uint8List pcm16) async {
    _asrBusy++;
    try {
      return await _transcribe(pcm16);
    } finally {
      _asrBusy--;
      if (_asrReloadPending && _asrBusy == 0) {
        _asrReloadPending = false;
        unawaited(_doReloadAsr());
      }
    }
  }

  Future<String> _transcribe(Uint8List pcm16) async {
    // Only show "preparing model" when weights are not yet resident in memory,
    // avoiding a 1-frame flash on every warm local recognition turn.
    if (!_asrLoaded) onTranscribeStage?.call('loading');
    await _snapshotPaths();
    // The load has its own bound: a wedged graph compile must not leave the
    // page saying "preparing" forever.
    final String? err;
    try {
      err = await _ensureAsrLoaded().timeout(modelLoadTimeout);
    } on TimeoutException {
      // The load is wedged. Drop it, so the next attempt starts a fresh one
      // instead of waiting on a future that may never complete.
      _asrLoadGen++;
      _asrLoading = null;
      _asrLoaded = false;
      _asrPathSnapshot = null;
      throw VoiceTimeout(sharedL10n.voiceModelLoadTimeout);
    }
    if (err != null) throw StateError(err);
    onTranscribeStage?.call('transcribing');
    // The stopwatch starts here: loading the weights is not the inference,
    // and a first sample that paid for the load would say nothing about
    // the model.
    final watch = Stopwatch()..start();
    try {
      final text = await _runAsr(pcm16).timeout(transcribeTimeout);
      watch.stop();
      metrics?.recordAsr(
        // 16 kHz, s16le, mono: 32000 bytes per second.
        audioMs: pcm16.length ~/ 32,
        inferMs: watch.elapsedMilliseconds,
        backend: 'sensevoice',
        // The accelerator is read after the inference, so the read never
        // counts towards the measured time.
        accel: await _asrAccel(),
      );
      return text;
    } on TimeoutException {
      // Drop the cached manager: the stuck call owns the library mutex, so
      // the next attempt must load it fresh.
      _asrLoaded = false;
      _asrPathSnapshot = null;
      throw VoiceTimeout(sharedL10n.voiceTranscribeTimeout);
    } finally {
      onTranscribeStage?.call('done');
    }
  }

  void dispose() {
    // The watch belongs to the engine: it must not outlive it.
    _npuWatch?.cancel();
    _npuWatch = null;
    metrics?.setNpuState('');
    _player.dispose();
    if (NativeVoice.usable) {
      if (_ttsLoaded) NativeVoice.unloadTts();
      if (_asrLoaded) NativeVoice.unloadAsr();
    }
  }
}
