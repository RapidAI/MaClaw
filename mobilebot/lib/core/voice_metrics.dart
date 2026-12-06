/// What the local voice engines actually did.
///
/// The acceleration work follows one rule: 先测再优化 — measure before
/// optimizing. Until the phone says how long an inference took, every
/// claim that the local engine is fast is a guess. This records what
/// happened, keeps the last few samples and hands them to the
/// diagnostics sheet.
///
/// The numbers are measured on the Dart side, around the FFI call. That
/// is deliberate: the exported symbol set is frozen (a device that has
/// an older `libmaclaw_voice.so` must keep working), so the Go side
/// cannot grow a call that reports timings.
library;

import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:shared_preferences/shared_preferences.dart';

/// One measured run of an engine.
class VoiceMetricSample {
  const VoiceMetricSample({
    required this.kind,
    required this.inferMs,
    required this.at,
    this.audioMs = 0,
    this.chars = 0,
    this.readyMs = 0,
    this.backend = '',
    this.accel = '',
  });

  /// `asr` or `tts`.
  final String kind;

  /// The wall time of the inference itself.
  ///
  /// The model load is not part of it: a first sample that paid for
  /// loading the weights would say nothing about the inference.
  final int inferMs;

  /// The length of the audio that was transcribed (ASR only).
  final int audioMs;

  /// The number of characters that were synthesized (TTS only).
  final int chars;

  /// The time until the first clip was synthesized (TTS only).
  ///
  /// This is when the audio became ready, not when it was heard: the
  /// player starts a tick later. It is the number that says whether the
/// synthesis is fast enough for a talk turn.
  final int readyMs;

  /// What ran it, as far as the app knows.
  final String backend;

  /// The accelerator the engine used, when it knows: "npu", "metal",
  /// "cpu-i8mm"…
  ///
  /// Empty on a library that is too old to say, and on the system
  /// recognizer, which has no accelerator to report.
  final String accel;

  /// When the sample was taken.
  final DateTime at;

  /// The real-time factor: the inference against the audio length.
  ///
  /// Below 1.0 the engine keeps up with a person speaking. The plan's
  /// target is < 0.3 and its reject line is > 0.5; both are guesses
  /// until a real device says otherwise.
  double? get rtf => audioMs > 0 ? inferMs / audioMs : null;

  /// The synthesis speed, in characters per second.
  ///
  /// This is throughput: the segments are synthesized ahead of the
  /// playback, so the sum covers work the ear has not heard yet.
  double? get charsPerSecond =>
      inferMs > 0 ? chars * 1000 / inferMs : null;

  bool get isAsr => kind == 'asr';

  Map<String, dynamic> toJson() => {
    'kind': kind,
    'infer_ms': inferMs,
    'audio_ms': audioMs,
    'chars': chars,
    'ready_ms': readyMs,
    'backend': backend,
    'accel': accel,
    'at': at.toIso8601String(),
  };

  factory VoiceMetricSample.fromJson(Map<String, dynamic> json) =>
      VoiceMetricSample(
        kind: json['kind']?.toString() ?? '',
        inferMs: _int(json['infer_ms']),
        audioMs: _int(json['audio_ms']),
        chars: _int(json['chars']),
        readyMs: _int(json['ready_ms']),
        backend: json['backend']?.toString() ?? '',
        accel: json['accel']?.toString() ?? '',
        at: DateTime.tryParse(json['at']?.toString() ?? '') ??
            DateTime.fromMillisecondsSinceEpoch(0),
      );
}

int _int(Object? value) {
  if (value is int) return value;
  if (value is num) return value.toInt();
  return int.tryParse(value?.toString() ?? '') ?? 0;
}

/// The samples of the local engines.
///
/// The list is bounded: a phone that talks all day must not grow a file
/// without end. The samples survive a restart, so the diagnostics sheet
/// still shows what happened before the app was closed.
class VoiceMetrics {
  VoiceMetrics({this.maxSamples = 40});

  /// How many samples are kept.
  final int maxSamples;

  static const _storeKey = 'mobilebot.voice.metrics';

  final List<VoiceMetricSample> _samples = [];

  /// Bumped whenever the samples change.
  ///
  /// The diagnostics card watches this: the engine writes into a plain
  /// provider, so without a signal the card would keep showing the state
  /// it had when the sheet opened.
  final ValueNotifier<int> revision = ValueNotifier(0);

  /// Whether the stored samples were already read back.
  bool _loaded = false;

  /// The read that is running, if any.
  Future<void>? _loading;

  /// Whether a write is waiting for the store to be read.
  bool _dirty = false;

  /// Whether the samples were cleared before the store was read.
  ///
  /// A clear before the read means "forget everything": the stored samples
  /// must not come back when the read finishes.
  bool _cleared = false;

  /// The samples, oldest first.
  List<VoiceMetricSample> get samples => List.unmodifiable(_samples);

  /// Where the accelerator compile of the recognition model is:
  /// "compiling", "ready" or "failed". Empty when nothing is compiling.
  ///
  /// This is a live state, not a measurement: the compile happens in the
  /// background, so it is worth showing while it runs and worth forgetting
  /// when it is over. It is not written down — a compile that finished
  /// yesterday is history, not a fact about this session.
  String _npuState = '';

  /// The state of the accelerator compile.
  String get npuState => _npuState;

  /// Records the state of the accelerator compile.
  ///
  /// The revision moves so the pages that watch it redraw.
  void setNpuState(String state) {
    if (state == _npuState) return;
    _npuState = state;
    revision.value++;
  }

  /// The newest recognition sample, if any.
  VoiceMetricSample? get lastAsr {
    for (final s in _samples.reversed) {
      if (s.isAsr) return s;
    }
    return null;
  }

  /// The newest synthesis sample, if any.
  VoiceMetricSample? get lastTts {
    for (final s in _samples.reversed) {
      if (!s.isAsr) return s;
    }
    return null;
  }

  /// Records one sample.
  ///
  /// The samples are written down as soon as the store has been read (see
  /// [_scheduleSave]): a phone that is closed after the turn must still
  /// have the numbers for the diagnostics sheet.
  void record(VoiceMetricSample sample) {
    _samples.add(sample);
    while (_samples.length > maxSamples) {
      _samples.removeAt(0);
    }
    revision.value++;
    _scheduleSave();
  }

  /// Records one recognition.
  void recordAsr({
    required int audioMs,
    required int inferMs,
    required String backend,
    String accel = '',
  }) => record(
    VoiceMetricSample(
      kind: 'asr',
      inferMs: inferMs,
      audioMs: audioMs,
      backend: backend,
      accel: accel,
      at: DateTime.now(),
    ),
  );

  /// Records one synthesis.
  void recordTts({
    required int chars,
    required int inferMs,
    required int readyMs,
    required String backend,
    String accel = '',
  }) => record(
    VoiceMetricSample(
      kind: 'tts',
      inferMs: inferMs,
      chars: chars,
      readyMs: readyMs,
      backend: backend,
      accel: accel,
      at: DateTime.now(),
    ),
  );

  /// Forgets every sample.
  ///
  /// The store is written right after (see [_scheduleSave]): a cleared list
  /// that comes back on the next launch would be a lie.
  void clear() {
    _samples.clear();
    _cleared = true;
    revision.value++;
    _scheduleSave();
  }

  /// Writes the samples down — but not before the store was read.
  ///
  /// The store holds the samples of the last session. Writing the live
  /// list over it before the read would throw those away, so the write
  /// waits for the read and goes out right after it.
  void _scheduleSave() {
    if (!_loaded) {
      _dirty = true;
      return;
    }
    unawaited(save());
  }

  /// Restores the samples of the last session.
  Future<void> load() async {
    if (_loaded) return;
    final running = _loading;
    if (running != null) return running;
    final future = _loadOnce();
    _loading = future;
    try {
      await future;
    } finally {
      _loading = null;
    }
  }

  /// The read of the stored samples.
  Future<void> _loadOnce() async {
    try {
      final p = await SharedPreferences.getInstance();
      final raw = _cleared ? null : p.getString(_storeKey);
      if (raw == null || raw.isEmpty) return;
      final decoded = jsonDecode(raw);
      if (decoded is! List) return;
      final restored = decoded
          .whereType<Map>()
          .map(
            (m) => VoiceMetricSample.fromJson(Map<String, dynamic>.from(m)),
          )
          .toList();
      if (restored.isEmpty) return;
      // Merge, do not replace: a sample taken while the store was being
      // read must not be thrown away by the older ones, and a sample that
      // was already saved shows up in both lists.
      final seen = <String>{};
      final merged = <VoiceMetricSample>[];
      for (final s in [..._samples, ...restored]) {
        final key = '${s.kind}@${s.at.millisecondsSinceEpoch}';
        if (!seen.add(key)) continue;
        merged.add(s);
      }
      merged.sort((a, b) => a.at.compareTo(b.at));
      _samples
        ..clear()
        ..addAll(
          merged.length > maxSamples
              ? merged.sublist(merged.length - maxSamples)
              : merged,
        );
      revision.value++;
    } on Object {
      // A broken store must not take the voice down with it.
    } finally {
      _loaded = true;
      if (_dirty) {
        _dirty = false;
        await save();
      }
    }
  }

  /// Writes the samples down, so the diagnostics sheet still has them
  /// after a restart.
  Future<void> save() async {
    try {
      final p = await SharedPreferences.getInstance();
      await p.setString(
        _storeKey,
        jsonEncode([for (final s in _samples) s.toJson()]),
      );
    } on Object {
      // A phone that cannot store the numbers still speaks.
    }
  }
}

/// The metrics of this session.
///
/// The engine reports into it; the diagnostics sheet reads it. The store
/// is read as soon as the metrics exist, so a sample taken later does not
/// overwrite the numbers of the last session.
final voiceMetricsProvider = Provider<VoiceMetrics>((ref) {
  final metrics = VoiceMetrics();
  unawaited(metrics.load());
  return metrics;
});