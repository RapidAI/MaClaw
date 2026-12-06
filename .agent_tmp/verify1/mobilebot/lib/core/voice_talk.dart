/// The press-and-hold gesture on the talk button.
///
/// Press to talk, release to send, slide up to cancel. The gesture is
/// deliberately dumb: it knows nothing about the microphone, the
/// recognizer or the page. It answers one question — what did this press
/// amount to?
///
/// It lives apart from the page because the same gesture has to be
/// testable without a device, and because the page only needs the three
/// answers (tap / hold / cancelled), not the pointer bookkeeping.
library;

import 'voice_session.dart';

/// What a press on the talk button amounted to.
enum TalkPressOutcome {
  /// A quick tap: the words land in the composer, the person edits them.
  tap,

  /// The button was held: the words are the turn itself.
  hold,

  /// The finger slid up far enough: the turn is dropped.
  cancelled,
}

/// The press-and-hold gesture on the talk button.
class TalkGesture {
  TalkGesture({
    this.cancelDistance = 64,
    this.holdDuration = const Duration(milliseconds: 320),
    DateTime Function() now = DateTime.now,
  }) : _now = now;

  /// How far the finger must travel upwards to arm the cancel.
  final double cancelDistance;

  /// A press shorter than this is a tap, not a hold.
  final Duration holdDuration;

  /// The clock, read at each use. A test replaces it so a held press can
  /// be simulated without waiting for real seconds to pass.
  final DateTime Function() _now;

  DateTime? _downAt;

  /// The highest point the finger reached above the press origin.
  double _up = 0;

  bool _cancelArmed = false;

  /// True while a finger is down.
  bool get active => _downAt != null;

  /// True once the finger travelled far enough upwards to cancel.
  bool get cancelArmed => _cancelArmed;

  /// The finger went down.
  void start() {
    _downAt = _now();
    _up = 0;
    _cancelArmed = false;
  }

  /// The finger moved.
  ///
  /// [dy] is the current offset from where the press started: negative
  /// when the finger went up, zero or positive when it went down or
  /// sideways. The gesture keeps the highest point the finger reached, so
  /// a wiggle back down does not disarm the cancel.
  void move(double dy) {
    if (!active) return;
    if (dy >= 0) return;
    final up = -dy;
    if (up <= _up) return;
    _up = up;
    _cancelArmed = _up >= cancelDistance;
  }

  /// The finger went up: what the press amounted to.
  TalkPressOutcome end() {
    final downAt = _downAt;
    if (downAt == null) return TalkPressOutcome.tap;
    final held = _now().difference(downAt) >= holdDuration;
    final cancelled = _cancelArmed;
    _downAt = null;
    _up = 0;
    _cancelArmed = false;
    if (cancelled) return TalkPressOutcome.cancelled;
    return held ? TalkPressOutcome.hold : TalkPressOutcome.tap;
  }

  /// The pointer was cancelled: nothing was heard.
  void abort() {
    _downAt = null;
    _up = 0;
    _cancelArmed = false;
  }
}

/// Where a hold-to-talk turn goes.
///
/// The live hypothesis never lands in the composer — the person is
/// talking, not typing — so it is handed to the page as a transient line
/// instead. The finished words are handed over too; whether they are
/// sent or dropped is the page's decision, because the page knows whether
/// the finger is still down.
class TalkVoiceSink extends VoiceSessionSink {
  const TalkVoiceSink({
    required this.onHypothesis,
    required this.onWords,
    required this.onEmpty,
    required this.onFailed,
  });

  /// The live hypothesis, as it is being heard.
  final void Function(String words) onHypothesis;

  /// The finished words.
  final void Function(String words) onWords;

  /// Nothing usable was heard.
  final void Function() onEmpty;

  /// The turn could not produce text at all.
  final void Function() onFailed;

  @override
  void onPreview(String preview) => onHypothesis(preview);

  @override
  void onTurnText(
    String words, {
    required bool previewed,
    required int audioMs,
  }) {
    final text = words.trim();
    if (text.isEmpty) {
      onEmpty();
      return;
    }
    onWords(text);
  }

  @override
  void onEmptyTurn({required int audioMs}) => onEmpty();

  @override
  void onTurnFailed() => onFailed();
}
