import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/api_client.dart';
import '../../core/mobile_realtime.dart';
import '../../core/providers.dart';
import 'bubao_models.dart';

/// 手机端读布宝板面摘要的那一次调用。
class BubaoApi {
  final ApiClient _client;

  BubaoApi(this._client);

  /// GET /api/mobile/bubao/status —— 桌面端推给 Hub 的那一份。
  Future<BubaoStatus> status() async {
    final data = await _client.guard(
      () => _client.dio.get<Map<String, dynamic>>(
        '/api/mobile/bubao/status',
        options: _client.opts(),
      ),
    );
    return BubaoStatus.fromJson(data);
  }
}

/// 这一份摘要的读取端。
final bubaoApiProvider = Provider<BubaoApi?>((ref) {
  final client = ref.watch(apiClientProvider);
  if (client == null) return null;
  return BubaoApi(client);
});

/// 手机上那份摘要。
///
/// 先拉一份（Hub 存着桌面端推来的那一份），再由 Hub 的推送刷新。
final bubaoStatusProvider =
    AsyncNotifierProvider<BubaoStatusNotifier, BubaoStatus>(
      BubaoStatusNotifier.new,
    );

class BubaoStatusNotifier extends AsyncNotifier<BubaoStatus> {
  @override
  Future<BubaoStatus> build() async {
    final realtime = ref.watch(mobileRealtimeProvider);
    final subscription = realtime?.events.listen(_onEvent);
    ref.onDispose(() => subscription?.cancel());
    final api = ref.read(bubaoApiProvider);
    if (api == null) return BubaoStatus.empty;
    // 读不到就说读不到：手机上不能拿一份空清单说「没有在跑的活」——那是两件
    // 不同的事，混起来会让人以为活已经跑完了。
    return api.status();
  }

  /// 重新读一次（页面下拉刷新 / 轮询兜底）。
  ///
  /// 读失败时**不清空**：手里那份旧板面比一份空板面诚实 —— 空板面读起来像
  /// 「没有在跑的活」。
  Future<void> refresh() async {
    final api = ref.read(bubaoApiProvider);
    if (api == null) return;
    try {
      final next = await api.status();
      // A mid-flight account switch rebuilds this notifier with the new
      // client — writing the previous account's board here would stamp it
      // onto the fresh state.
      if (!identical(ref.read(bubaoApiProvider), api)) return;
      state = AsyncData(next);
    } on Object {
      // The board on screen stays as it was.
    }
  }

  /// Hub 推来一份新的板面。
  void _onEvent(RealtimeEvent event) {
    if (event.type != 'bubao_status') return;
    final payload = event.task;
    if (payload.isEmpty) return;
    state = AsyncData(BubaoStatus.fromJson(payload));
  }
}
