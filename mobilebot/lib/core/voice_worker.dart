/// Resident isolates for Kokoro (TTS) and SenseVoice (ASR).
///
/// Two workers, one per role. The Go engine keeps two mutexes and two
/// managers (`native/voiceffi/main.go`: `muTTS` / `muASR`), so the Dart
/// side must not serialise what the Go side lets overlap: on one shared
/// isolate a transcription waited behind a synthesis, and the other way
/// round, which stalls the talk-mode loop (the mic is open while the
/// speaker talks).
///
/// Each isolate serves one role only — the TTS worker runs `open`,
/// `loadTts` and `tts`, the ASR worker runs `open`, `loadAsr` and
/// `asr` — and serves one call at a time (the Go side serialises one role
/// behind its own mutex anyway). The two workers run in parallel.
library;

import 'dart:async';
import 'dart:isolate';
import 'dart:typed_data';

import 'native_voice.dart';

/// One call to a worker isolate: the op, the port to answer on, and the
/// arguments it needs. The shape is the one the single worker used — the
/// split into two workers changed who serves a call, not how a call is
/// described.
class _VoiceCall {
  _VoiceCall(
    this.op,
    this.reply, {
    this.a = '',
    this.b = '',
    this.c = '',
    this.speed = 1,
    this.pcm,
    this.millis = 0,
  });

  final String op;
  final SendPort reply;
  final String a;
  final String b;
  final String c;
  final double speed;
  final Uint8List? pcm;

  /// How long the `sleep` op holds the worker, in milliseconds.
  final int millis;
}

/// What a worker isolate needs to start: the parent port, the role it
/// serves for its whole life, and a serial that tells two isolates apart.
class _VoiceBoot {
  _VoiceBoot(this.parent, this.role, this.serial);

  final SendPort parent;

  /// 'tts' or 'asr'.
  final String role;

  /// Unique per spawned isolate, so a test can name two isolates and not
  /// only compare two counters.
  final int serial;
}

/// Entry point for the voice worker isolates. Top-level so the spawn does
/// not capture a VoiceEngine (the engine holds an AudioPlayer, which cannot
/// be sent).
void _voiceWorkerMain(_VoiceBoot boot) {
  final inbox = ReceivePort();
  boot.parent.send(inbox.sendPort);
  var generation = 0;
  // One call at a time per isolate: the Go side serialises the calls of a
  // role behind its own mutex anyway, and the queue is what makes two
  // calls on the SAME worker add up while two calls on two DIFFERENT
  // workers overlap.
  Future<void> queue = Future<void>.value();
  inbox.listen((message) {
    final call = message as _VoiceCall;
    queue = queue.then((_) async {
      try {
        switch (call.op) {
          case 'stop':
            Isolate.exit(call.reply, const ['ret', null]);
          case 'gen':
            generation++;
            call.reply.send(['ret', generation]);
          case 'who':
            call.reply.send(['ret', '${boot.role}#${boot.serial}']);
          case 'open':
            final err = NativeVoice.probe();
            call.reply.send(['ret', err.isEmpty ? null : err]);
          case 'loadTts':
            call.reply.send([
              'ret',
              NativeVoice.loadTts(call.a, call.b, call.c),
            ]);
          case 'tts':
            call.reply.send([
              'ret',
              NativeVoice.tts(call.a, speed: call.speed),
            ]);
          case 'loadAsr':
            call.reply.send(['ret', NativeVoice.loadAsr(call.a)]);
          case 'unloadAsr':
            // Drops the loaded model so the next recognition loads it again
            // with the current preferences.
            NativeVoice.unloadAsr();
            call.reply.send(['ret', null]);
          case 'asr':
            final pcm = call.pcm;
            if (pcm == null) {
              call.reply.send(['throw', 'Bad state: empty pcm']);
              return;
            }
            call.reply.send(['ret', NativeVoice.asr(pcm)]);
          case 'ttsBackend':
            // The path the loaded voice model runs on.
            call.reply.send(['ret', NativeVoice.ttsBackend()]);
          case 'asrBackend':
            // The accelerator the loaded model uses. The library answers
            // '' when it is too old to know, so the read never fails.
            call.reply.send(['ret', NativeVoice.asrBackend()]);
          case 'asrNpuState':
            // Where the accelerator compile of the loaded model is. The
            // library answers '' when it is too old to know.
            call.reply.send(['ret', NativeVoice.asrNpuState()]);
          case 'sleep':
            // Test only: hold this worker for [millis] milliseconds.
            await Future<void>.delayed(Duration(milliseconds: call.millis));
            call.reply.send(['ret', null]);
          default:
            call.reply.send(['throw', 'Bad state: unknown voice op ${call.op}']);
        }
      } catch (e) {
        // toString() keeps "Bad state: …" so callers that interpolate the
        // error see the same text Isolate.run used to rethrow.
        call.reply.send(['throw', e.toString()]);
      }
    }).catchError((Object e) {
      // Every op above answers with its own error; this only keeps the
      // queue alive if something escapes the handler.
      call.reply.send(['throw', e.toString()]);
    });
  });
}

/// One resident worker: an isolate, its epoch, and its spawn bookkeeping.
/// The two workers share nothing but the Dart library they live in.
class _VoiceWorkerHandle {
  _VoiceWorkerHandle(this.role);

  /// 'tts' or 'asr' — the role this worker serves, fixed at spawn time.
  final String role;

  Future<SendPort>? _starting;
  Isolate? _isolate;
  int _epoch = 0;
  final Set<Completer<Object?>> _inflight = <Completer<Object?>>{};

  /// Serial handed to the next spawned isolate. Unique across both
  /// workers, so `debugTtsWorker()` and `debugAsrWorker()` name two
  /// different isolates and not two counters of one.
  static int _nextSerial = 0;

  /// Spawn the isolate and open the library off the UI thread. A second
  /// call reuses the same isolate. Failure is ignored: the next inference
  /// reports the real error.
  Future<void> warm() async {
    try {
      await _roundTrip('open');
    } on Object {
      // probe errors come back as a return value; a dead spawn lands here.
    }
  }

  Future<Object?> _roundTrip(
    String op, {
    String a = '',
    String b = '',
    String c = '',
    double speed = 1,
    Uint8List? pcm,
    int millis = 0,
  }) async {
    final port = await _port();
    final reply = ReceivePort();
    final done = Completer<Object?>();
    _inflight.add(done);
    final sub = reply.listen((msg) {
      if (!done.isCompleted) done.complete(msg);
    });
    try {
      port.send(
        _VoiceCall(
          op,
          reply.sendPort,
          a: a,
          b: b,
          c: c,
          speed: speed,
          pcm: pcm,
          millis: millis,
        ),
      );
      final msg = await done.future;
      if (msg is! List || msg.length != 2 || msg[0] is! String) {
        throw StateError('voice worker reply was not a result');
      }
      if (msg[0] == 'throw') {
        final err = msg[1];
        throw err ?? StateError('voice worker failed');
      }
      return msg[1];
    } finally {
      _inflight.remove(done);
      await sub.cancel();
      reply.close();
    }
  }

  /// Stop the isolate. Tests call this so a live ReceivePort does not keep
  /// the VM up. Not for use while a synthesis or transcription is in flight:
  /// killing the isolate inside the Go call would leave the voice mutex
  /// held.
  Future<void> shutdown() async {
    final starting = _starting;
    final isolate = _isolate;
    _epoch++;
    _starting = null;
    _isolate = null;
    if (starting == null || isolate == null) {
      isolate?.kill(priority: Isolate.immediate);
      return;
    }
    final reply = ReceivePort();
    try {
      final port = await starting;
      port.send(_VoiceCall('stop', reply.sendPort));
      await reply.first.timeout(const Duration(seconds: 2));
    } on Object {
      isolate.kill(priority: Isolate.immediate);
    } finally {
      reply.close();
    }
  }

  Future<SendPort> _port() {
    final started = _starting;
    if (started != null) return started;
    final gate = Completer<SendPort>();
    final epoch = _epoch;
    _starting = gate.future;
    unawaited(_spawn(gate, epoch));
    return gate.future;
  }

  Future<void> _spawn(Completer<SendPort> gate, int epoch) async {
    final init = ReceivePort();
    final exitPort = ReceivePort();
    final startup = Completer<SendPort>();
    final serial = ++_nextSerial;
    try {
      final isolate = await Isolate.spawn(
        _voiceWorkerMain,
        _VoiceBoot(init.sendPort, role, serial),
        debugName: 'maclaw-voice-$role',
        onExit: exitPort.sendPort,
      );
      init.listen((message) {
        if (message is SendPort && !startup.isCompleted) {
          startup.complete(message);
        }
      });
      // Stays open until the isolate exits. A later death drops the cached
      // port so the next call can spawn again; shutdown bumps [_epoch] first
      // so this listener cannot clear the replacement.
      exitPort.listen((_) {
        exitPort.close();
        if (!startup.isCompleted) {
          startup.completeError(StateError('voice worker exited'));
        }
        if (_epoch == epoch) {
          _starting = null;
          _isolate = null;
          for (final pending in _inflight.toList()) {
            if (!pending.isCompleted) {
              pending.completeError(StateError('voice worker exited'));
            }
          }
        }
      });
      if (_epoch != epoch) {
        isolate.kill(priority: Isolate.immediate);
        if (!gate.isCompleted) {
          gate.completeError(StateError('voice worker stopped'));
        }
        return;
      }
      _isolate = isolate;
      final send = await startup.future;
      if (_epoch != epoch) {
        isolate.kill(priority: Isolate.immediate);
        if (!gate.isCompleted) {
          gate.completeError(StateError('voice worker stopped'));
        }
        return;
      }
      if (!gate.isCompleted) gate.complete(send);
    } catch (e, st) {
      if (_epoch == epoch) {
        _starting = null;
        _isolate = null;
      }
      if (!gate.isCompleted) gate.completeError(e, st);
    } finally {
      init.close();
    }
  }
}

/// The voice workers: one resident isolate for Kokoro (TTS), one for
/// SenseVoice (ASR).
///
/// The public calls are unchanged — [loadTts]/[tts] go to the TTS worker,
/// [loadAsr]/[asr] go to the ASR worker — and the two workers run in
/// parallel, so a transcription no longer waits behind a synthesis.
class VoiceWorker {
  VoiceWorker._();

  static final _VoiceWorkerHandle _tts = _VoiceWorkerHandle('tts');
  static final _VoiceWorkerHandle _asr = _VoiceWorkerHandle('asr');

  /// Spawn both workers and open the library off the UI thread. A second
  /// call reuses the same isolates. Failure is ignored: the next inference
  /// reports the real error.
  static Future<void> warm() async {
    await Future.wait([_tts.warm(), _asr.warm()]);
  }

  static Future<String?> loadTts(String model, String voiceDir, String voice) async {
    final value = await _tts._roundTrip(
      'loadTts',
      a: model,
      b: voiceDir,
      c: voice,
    );
    if (value == null) return null;
    if (value is String) return value;
    throw StateError('voice load failed');
  }

  static Future<Uint8List> tts(String text, {double speed = 1}) async {
    final value = await _tts._roundTrip('tts', a: text, speed: speed);
    if (value is Uint8List) return value;
    throw StateError('kokoro synthesize failed');
  }

  static Future<String?> loadAsr(String model) async {
    final value = await _asr._roundTrip('loadAsr', a: model);
    if (value == null) return null;
    if (value is String) return value;
    throw StateError('voice load failed');
  }

  static Future<String> asr(Uint8List pcm) async {
    final value = await _asr._roundTrip('asr', pcm: pcm);
    if (value is String) return value;
    throw StateError('sensevoice transcribe failed');
  }

  /// Unloads the ASR model so the next recognition loads it again.
  static Future<void> unloadAsr() async {
    await _asr._roundTrip('unloadAsr');
  }

  /// The path the loaded voice model runs on — "npu", "neon", "avx2"…
  /// Empty when the library is too old to say, or when no model is loaded.
  static Future<String> ttsBackend() async {
    final value = await _tts._roundTrip('ttsBackend');
    if (value is String) return value;
    return '';
  }

  /// The accelerator the loaded ASR model uses — "npu", "metal",
  /// "cpu-i8mm"… Empty when the library is too old to say, or when no model
  /// is loaded.
  static Future<String> asrBackend() async {
    final value = await _asr._roundTrip('asrBackend');
    if (value is String) return value;
    return '';
  }

  /// Where the accelerator compile of the loaded ASR model is —
  /// "compiling", "ready" or "failed". Empty when the library is too old
  /// to say, or when no model is loaded.
  static Future<String> asrNpuState() async {
    final value = await _asr._roundTrip('asrNpuState');
    if (value is String) return value;
    return '';
  }

  /// How many `gen` calls the TTS worker has served. Tests use it to
  /// prove the next call did not spawn a replacement.
  ///
  /// There are two workers now, so two counters: this one reports the TTS
  /// worker's counter (the old behaviour was one shared counter for both
  /// roles). [debugTtsGeneration] and [debugAsrGeneration] name each side.
  static Future<int> debugGeneration() => debugTtsGeneration();

  /// How many `gen` calls the TTS worker has served.
  static Future<int> debugTtsGeneration() async {
    final value = await _tts._roundTrip('gen');
    if (value is int) return value;
    throw StateError('voice worker generation missing');
  }

  /// How many `gen` calls the ASR worker has served.
  static Future<int> debugAsrGeneration() async {
    final value = await _asr._roundTrip('gen');
    if (value is int) return value;
    throw StateError('voice worker generation missing');
  }

  /// Id of the isolate that serves the TTS calls, e.g. `tts#3`.
  static Future<String> debugTtsWorker() async {
    final value = await _tts._roundTrip('who');
    if (value is String) return value;
    throw StateError('voice worker id missing');
  }

  /// Id of the isolate that serves the ASR calls, e.g. `asr#4`.
  static Future<String> debugAsrWorker() async {
    final value = await _asr._roundTrip('who');
    if (value is String) return value;
    throw StateError('voice worker id missing');
  }

  /// Test only: hold the TTS worker for [millis] milliseconds.
  static Future<void> debugSleepTts(int millis) async {
    await _tts._roundTrip('sleep', millis: millis);
  }

  /// Test only: hold the ASR worker for [millis] milliseconds.
  static Future<void> debugSleepAsr(int millis) async {
    await _asr._roundTrip('sleep', millis: millis);
  }

  /// Stop both workers. Tests call this so a live ReceivePort does not
  /// keep the VM up. Not for use while a synthesis or transcription is in
  /// flight: killing the isolate inside the Go call would leave the voice
  /// mutex held.
  static Future<void> shutdown() async {
    await Future.wait([_tts.shutdown(), _asr.shutdown()]);
  }
}
