import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/voice_talk.dart';

/// A clock the gesture reads, so a held press can be simulated without
/// waiting for real seconds to pass.
class _Clock {
  DateTime _now = DateTime(2026, 1, 1);

  DateTime now() => _now;

  void advance(Duration by) => _now = _now.add(by);
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  group('TalkGesture', () {
    test('a short press is a tap', () {
      final clock = _Clock();
      final gesture = TalkGesture(now: clock.now);
      gesture.start();
      expect(gesture.active, isTrue);
      clock.advance(const Duration(milliseconds: 100));
      expect(gesture.end(), TalkPressOutcome.tap);
      expect(gesture.active, isFalse);
    });

    test('a long press is a hold', () {
      final clock = _Clock();
      final gesture = TalkGesture(now: clock.now);
      gesture.start();
      clock.advance(const Duration(milliseconds: 600));
      expect(gesture.end(), TalkPressOutcome.hold);
    });

    test('sliding up far enough cancels the turn', () {
      final clock = _Clock();
      final gesture = TalkGesture(now: clock.now);
      gesture.start();
      gesture.move(-30);
      expect(gesture.cancelArmed, isFalse);
      gesture.move(-80);
      expect(gesture.cancelArmed, isTrue);
      clock.advance(const Duration(milliseconds: 600));
      expect(gesture.end(), TalkPressOutcome.cancelled);
    });

    test('the cancel stays armed when the finger comes back down', () {
      final clock = _Clock();
      final gesture = TalkGesture(now: clock.now);
      gesture.start();
      gesture.move(-90);
      expect(gesture.cancelArmed, isTrue);
      // Back down, but not below the cancel distance.
      gesture.move(-40);
      expect(gesture.cancelArmed, isTrue);
      expect(gesture.end(), TalkPressOutcome.cancelled);
    });

    test('the upward travel accumulates over several moves', () {
      final clock = _Clock();
      final gesture = TalkGesture(now: clock.now);
      gesture.start();
      gesture.move(-30);
      gesture.move(-50);
      gesture.move(-40);
      // 50 is the highest point the finger reached: still short of 64.
      expect(gesture.cancelArmed, isFalse);
      gesture.move(-70);
      expect(gesture.cancelArmed, isTrue);
    });

    test('a downward move never arms the cancel', () {
      final clock = _Clock();
      final gesture = TalkGesture(now: clock.now);
      gesture.start();
      gesture.move(40);
      expect(gesture.cancelArmed, isFalse);
    });

    test('ending a gesture that never started is a tap', () {
      final clock = _Clock();
      final gesture = TalkGesture(now: clock.now);
      expect(gesture.end(), TalkPressOutcome.tap);
      expect(gesture.active, isFalse);
    });

    test('a move before the press does nothing', () {
      final clock = _Clock();
      final gesture = TalkGesture(now: clock.now);
      gesture.move(-90);
      expect(gesture.cancelArmed, isFalse);
    });

    test('abort clears the state', () {
      final clock = _Clock();
      final gesture = TalkGesture(now: clock.now);
      gesture.start();
      gesture.move(-90);
      gesture.abort();
      expect(gesture.active, isFalse);
      expect(gesture.cancelArmed, isFalse);
      expect(gesture.end(), TalkPressOutcome.tap);
    });

    test('a new press clears the previous cancel', () {
      final clock = _Clock();
      final gesture = TalkGesture(now: clock.now);
      gesture.start();
      gesture.move(-90);
      gesture.end();
      gesture.start();
      expect(gesture.cancelArmed, isFalse);
    });
  });

  group('TalkVoiceSink', () {
    test('the hypothesis is handed over as it is heard', () {
      final seen = <String>[];
      final sink = TalkVoiceSink(
        onHypothesis: seen.add,
        onWords: (_) {},
        onEmpty: () {},
        onFailed: () {},
      );
      sink.onPreview('今天天');
      expect(seen, ['今天天']);
    });

    test('the words are trimmed', () {
      final words = <String>[];
      final sink = TalkVoiceSink(
        onHypothesis: (_) {},
        onWords: words.add,
        onEmpty: () {},
        onFailed: () {},
      );
      sink.onTurnText('  今天天气  ', previewed: true, audioMs: 0);
      expect(words, ['今天天气']);
    });

    test('empty words report an empty turn', () {
      var empty = 0;
      var words = 0;
      final sink = TalkVoiceSink(
        onHypothesis: (_) {},
        onWords: (_) => words++,
        onEmpty: () => empty++,
        onFailed: () {},
      );
      sink.onTurnText('   ', previewed: true, audioMs: 0);
      expect(empty, 1);
      expect(words, 0);
    });

    test('an empty turn and a failed turn are told apart', () {
      var empty = 0;
      var failed = 0;
      final sink = TalkVoiceSink(
        onHypothesis: (_) {},
        onWords: (_) {},
        onEmpty: () => empty++,
        onFailed: () => failed++,
      );
      sink.onEmptyTurn(audioMs: 1200);
      sink.onTurnFailed();
      expect(empty, 1);
      expect(failed, 1);
    });
  });
}
