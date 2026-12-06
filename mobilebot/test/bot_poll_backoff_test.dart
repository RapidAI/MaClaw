import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/hub_config.dart';
import 'package:mobilebot/features/bots/bot_poll_backoff.dart';

void main() {
  group('BotPollBackoff', () {
    test('第一次轮询用快档', () {
      final backoff = BotPollBackoff();
      expect(
        backoff.nextDelay(
          signal: 'a',
          elapsed: const Duration(seconds: 1),
        ),
        botPollInterval,
      );
    });

    test('状态没变就一直用快档', () {
      final backoff = BotPollBackoff();
      backoff.nextDelay(signal: 'a', elapsed: const Duration(seconds: 1));
      expect(
        backoff.nextDelay(signal: 'a', elapsed: const Duration(seconds: 30)),
        botPollInterval,
      );
      expect(
        backoff.nextDelay(signal: 'a', elapsed: const Duration(minutes: 5)),
        botPollInterval,
      );
    });

    test('短轮次全程跟手：状态变了也不降频', () {
      final backoff = BotPollBackoff();
      backoff.nextDelay(signal: 'a', elapsed: const Duration(seconds: 1));
      expect(
        backoff.nextDelay(signal: 'b', elapsed: const Duration(seconds: 3)),
        botPollInterval,
      );
    });

    test('有动静且跑过 busyAfter：降频到慢档', () {
      final backoff = BotPollBackoff();
      backoff.nextDelay(signal: 'a', elapsed: const Duration(seconds: 1));
      expect(
        backoff.nextDelay(signal: 'b', elapsed: const Duration(seconds: 10)),
        botPollIntervalSlow,
      );
    });

    test('有动静且跑过 slowerAfter：用更慢的档', () {
      final backoff = BotPollBackoff();
      backoff.nextDelay(signal: 'a', elapsed: const Duration(seconds: 1));
      expect(
        backoff.nextDelay(signal: 'b', elapsed: const Duration(minutes: 3)),
        botPollIntervalSlower,
      );
    });

    test('降频之后状态不再变：回快档（答案随时可能落地）', () {
      final backoff = BotPollBackoff();
      backoff.nextDelay(signal: 'a', elapsed: const Duration(seconds: 1));
      expect(
        backoff.nextDelay(signal: 'b', elapsed: const Duration(seconds: 10)),
        botPollIntervalSlow,
      );
      expect(
        backoff.nextDelay(signal: 'b', elapsed: const Duration(seconds: 12)),
        botPollInterval,
      );
    });

    test('轮询出错：档位不动', () {
      final backoff = BotPollBackoff();
      backoff.nextDelay(signal: 'a', elapsed: const Duration(seconds: 1));
      backoff.nextDelay(signal: 'b', elapsed: const Duration(seconds: 10));
      expect(backoff.onError(), botPollIntervalSlow);
    });

    test('出厂档位：短轮次 1.6s，长轮次 4s，超长轮次 8s', () {
      final backoff = BotPollBackoff();
      expect(
        backoff.nextDelay(signal: 'a', elapsed: const Duration(seconds: 1)),
        botPollInterval,
      );
      expect(
        backoff.nextDelay(signal: 'b', elapsed: const Duration(seconds: 3)),
        botPollInterval,
      );
      expect(
        backoff.nextDelay(signal: 'c', elapsed: const Duration(seconds: 10)),
        botPollIntervalSlow,
      );
      expect(
        backoff.nextDelay(signal: 'd', elapsed: const Duration(seconds: 200)),
        botPollIntervalSlower,
      );
    });

    test('降频档比快档慢，更慢档比慢档慢', () {
      expect(botPollIntervalSlow, greaterThan(botPollInterval));
      expect(botPollIntervalSlower, greaterThan(botPollIntervalSlow));
    });
  });
}
