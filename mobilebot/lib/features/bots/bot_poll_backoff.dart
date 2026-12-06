import '../../core/hub_config.dart';

/// Bot 页 run 轮询的降频策略：纯计算，不碰 Timer。
///
/// 口径（M13）：
///
/// - 「有动静」= Hub 报的状态变了（activity / status_line / process / scan
///   任一变化）。没有动静 = Hub 跟上次报的一样，这一轮可能正在收尾。
/// - 短轮次（跑不到 [busyAfter]）一律快档：最常见的短问答一点不变。
/// - 有动静、且这一轮已经跑过 [busyAfter] → 慢档。Hub 还在报状态，说明
///   这一轮还在产出，1.6s 再问一次没有意义。
/// - 没动静 → 回快档：run 轮询的 200 就是答案本身（journal 里没有 Hub
///   自己写的回复），答案随时可能落地，宁可多问一次。
/// - 轮询出错 → 档位不动：网络抖一下不该把间隔放大。
class BotPollBackoff {
  BotPollBackoff({
    this.fast = botPollInterval,
    this.slow = botPollIntervalSlow,
    this.slower = botPollIntervalSlower,
    this.busyAfter = botPollBusyAfter,
    this.slowerAfter = botPollSlowerAfter,
  }) : _current = fast;

  /// 快档：跟手，和今天一样。
  final Duration fast;

  /// 慢档：这一轮还在产出时的间隔。
  final Duration slow;

  /// 更慢档：超长轮次还在产出时的间隔。
  final Duration slower;

  /// 跑不到这个时长就不降频。
  final Duration busyAfter;

  /// 跑过这个时长、还在报状态，才用更慢的档。
  final Duration slowerAfter;

  bool _seen = false;
  String _last = '';

  Duration _current;

  /// 当前档位。轮询失败时它就是下一轮仍然要等的间隔。
  Duration get current => _current;

  /// 喂一次轮询看到的「动静」，算出下一轮该等多久。
  ///
  /// [signal] 是这一轮 202 报出来的状态指纹（Hub 侧原样拼的）。
  /// [elapsed] 是这一轮已经跑了多久。
  Duration nextDelay({required String signal, required Duration elapsed}) {
    final moved = !_seen || signal != _last;
    _seen = true;
    _last = signal;
    if (!moved || elapsed < busyAfter) {
      // 没动静 → 可能正在写答案，快问一次。
      // 短轮次 → 跟手不变。
      _current = fast;
      return _current;
    }
    _current = elapsed >= slowerAfter ? slower : slow;
    return _current;
  }

  /// 这一轮轮询失败：档位不动，等下一次照旧。
  Duration onError() => _current;
}
