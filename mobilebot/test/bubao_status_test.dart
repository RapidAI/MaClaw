import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:go_router/go_router.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:mobilebot/core/account_store.dart';
import 'package:mobilebot/core/api_client.dart';
import 'package:mobilebot/core/mobile_realtime.dart';
import 'package:mobilebot/features/bubao/bubao_api.dart';
import 'package:mobilebot/features/bubao/bubao_models.dart';
import 'package:mobilebot/features/bubao/bubao_status_screen.dart';
import 'package:mobilebot/features/bubao/bubao_summary_card.dart';
import 'package:mobilebot/l10n/gen/app_localizations.dart';

import 'l10n_test_helper.dart';

/// The board the desktop pushed to the Hub.
const _board = BubaoStatus(
  available: true,
  running: 3,
  waiting: 1,
  settled: 2,
  tasks: [
    BubaoTask(
      key: 'D:/tasks/report',
      name: '写周报',
      bucket: 'running',
      status: 'running',
      stage: '写稿',
    ),
    BubaoTask(
      key: 'cloud-agent/inst-1/task-7',
      name: '云端那件',
      bucket: 'running',
      status: 'running',
      cloudInstance: 'inst-1',
      cloudTask: 'task-7',
    ),
    BubaoTask(
      key: 'D:/tasks/wait',
      name: '等人确认',
      bucket: 'waiting',
      status: 'needs_confirmation',
    ),
  ],
);

/// A phone that cannot read the Hub at all.
class _FailingBubao extends BubaoStatusNotifier {
  @override
  Future<BubaoStatus> build() async => throw StateError('hub unreachable');
}

/// The board the Hub answers with, and then stops answering.
class _FlakyBubaoApi extends BubaoApi {
  _FlakyBubaoApi(this.snapshot) : super(_testApiClient());

  final BubaoStatus snapshot;

  int calls = 0;

  @override
  Future<BubaoStatus> status() async {
    calls++;
    if (calls > 1) {
      throw StateError('hub unreachable');
    }
    return snapshot;
  }
}

class _FakeBubao extends BubaoStatusNotifier {
  _FakeBubao(this.snapshot);

  final BubaoStatus snapshot;

  @override
  Future<BubaoStatus> build() async => snapshot;
}

/// The page of a phone that cannot reach the Hub.
Widget _failingHost() {
  return ProviderScope(
    overrides: [
      bubaoStatusProvider.overrideWith(() => _FailingBubao()),
      mobileRealtimeProvider.overrideWith((ref) => null),
    ],
    child: l10nApp(child: const BubaoStatusScreen()),
  );
}

Widget _host(BubaoStatus status, {GoRouter? router}) {
  if (router == null) {
    return ProviderScope(
      overrides: [
        bubaoStatusProvider.overrideWith(() => _FakeBubao(status)),
        // The real push channel would read the account store; the page
        // under test does not need it.
        mobileRealtimeProvider.overrideWith((ref) => null),
      ],
      child: l10nApp(child: const BubaoStatusScreen()),
    );
  }
  return ProviderScope(
    overrides: [bubaoStatusProvider.overrideWith(() => _FakeBubao(status))],
    child: MaterialApp.router(
      routerConfig: router,
      localizationsDelegates: AppLocalizations.localizationsDelegates,
      supportedLocales: AppLocalizations.supportedLocales,
      locale: const Locale('zh'),
    ),
  );
}


/// A Hub client that never talks to a Hub.
ApiClient _testApiClient() {
  return ApiClient(
    Account(
      key: 'phone:1',
      label: 'test',
      hubUrl: 'https://hub.example.com',
      token: 'tok',
      addedAt: DateTime(2026),
    ),
  );
}

/// The board the Hub answers with, without a Hub behind it.
class _FakeBubaoApi extends BubaoApi {
  _FakeBubaoApi(this.snapshot) : super(_testApiClient());

  final BubaoStatus snapshot;

  @override
  Future<BubaoStatus> status() async => snapshot;
}

/// The Hub's push channel, faked.
class _BubaoRealtimeConnector {
  final controller = StreamController<Object?>();

  Future<RealtimeSession> connect(
    Uri uri,
    Map<String, dynamic>? headers,
  ) async {
    return RealtimeSession(
      messages: controller.stream,
      close: () async {
        if (!controller.isClosed) await controller.close();
      },
    );
  }

  /// What the Hub says.
  void push(Map<String, dynamic> frame) {
    controller.add(jsonEncode(frame));
  }
}

/// The board as the Hub writes it: the field names are the Hub's
/// (hub/internal/httpapi/mobile_bubao_status.go), not ours.
const _hubBoardBody = <String, dynamic>{
  'available': true,
  'running': 2,
  'waiting': 1,
  'settled': 3,
  'updated_at': '2026-12-09T08:30:00Z',
  'machine_id': 'gui-wire',
  'received_at': '2026-12-09T08:30:01Z',
  'tasks': [
    {
      'key': 'D:/tasks/a',
      'name': '写周报',
      'bucket': 'running',
      'status': 'running',
      'stage': '写稿',
      'location': 'local',
      'updated_at': '2026-12-09T08:29:00Z',
    },
    {
      'key': 'cloud-agent/inst-1/task-7',
      'name': '云端那件',
      'bucket': 'running',
      'status': 'running',
      'location': 'cloud',
      'cloud_instance': 'inst-1',
      'cloud_task': 'task-7',
    },
  ],
};

void main() {
  // The account store reads shared preferences; without a mock the plugin
  // channel has no implementation here and the async error lands in
  // whichever test happens to be running.
  TestWidgetsFlutterBinding.ensureInitialized();
  SharedPreferences.setMockInitialValues({});

  test('the board is read as it comes', () {
    final status = BubaoStatus.fromJson({
      'available': true,
      'running': 3,
      'waiting': 1,
      'settled': 2,
      'updated_at': '2026-12-09T08:30:00Z',
      'tasks': [
        {
          'key': 'D:/tasks/report',
          'name': '写周报',
          'bucket': 'running',
          'status': 'running',
          'stage': '写稿',
        },
        {
          'key': 'cloud-agent/inst-1/task-7',
          'name': '云端那件',
          'bucket': 'running',
          'cloud_instance': 'inst-1',
          'cloud_task': 'task-7',
        },
      ],
    });
    expect(status.available, isTrue);
    expect(status.running, 3);
    expect(status.waiting, 1);
    expect(status.settled, 2);
    expect(status.tasks.length, 2);
    expect(status.tasks.first.stage, '写稿');
    expect(status.tasks.last.hasHubSession, isTrue);
    expect(status.tasks.first.hasHubSession, isFalse);
    expect(status.updatedAt, isNotNull);
  });

  test('a board that was never reported is not an empty board', () {
    final status = BubaoStatus.fromJson({'available': false});
    expect(status.available, isFalse);
    expect(status.running, 0);
    expect(status.tasks, isEmpty);
  });

  testWidgets('the counts and the work are on the page', (tester) async {
    await tester.pumpWidget(_host(_board));
    await tester.pumpAndSettle();

    expect(find.text('3 件在跑'), findsOneWidget);
    expect(find.text('1 件等人'), findsOneWidget);
    expect(find.text('2 件已结束'), findsOneWidget);
    expect(find.text('写周报'), findsOneWidget);
    expect(find.text('写稿'), findsOneWidget);
    expect(find.text('在跑'), findsNWidgets(2));
    expect(find.text('等人'), findsOneWidget);
  });

  testWidgets('a desktop that never reported says so', (tester) async {
    await tester.pumpWidget(_host(BubaoStatus.empty));
    await tester.pumpAndSettle();

    expect(find.text('电脑还没报过进度'), findsOneWidget);
    expect(find.text('3 件在跑'), findsNothing);
  });

  testWidgets('a cloud task opens the hub-side session', (tester) async {
    Uri? pushed;
    final router = GoRouter(
      initialLocation: '/bubao',
      routes: [
        GoRoute(path: '/bubao', builder: (_, _) => const BubaoStatusScreen()),
        GoRoute(
          path: '/cloud/task',
          builder: (context, state) {
            pushed = state.uri;
            return const Scaffold(body: Text('cloud task'));
          },
        ),
      ],
    );
    await tester.pumpWidget(
      _host(
        const BubaoStatus(
          available: true,
          running: 1,
          tasks: [
            BubaoTask(
              key: 'cloud-agent/inst-1/task-7',
              name: '云端那件',
              bucket: 'running',
              status: 'running',
              cloudInstance: 'inst-1',
              cloudTask: 'task-7',
            ),
          ],
        ),
        router: router,
      ),
    );
    await tester.pumpAndSettle();

    await tester.tap(find.text('云端那件'));
    await tester.pumpAndSettle();

    expect(find.text('cloud task'), findsOneWidget);
    expect(pushed.toString(), '/cloud/task?i=inst-1&t=task-7');
  });

  testWidgets('a local task says the phone cannot show the details', (
    tester,
  ) async {
    await tester.pumpWidget(_host(_board));
    await tester.pumpAndSettle();

    await tester.tap(find.text('写周报'));
    await tester.pumpAndSettle();

    expect(
      find.text('这件活在电脑上跑，手机上看不到细节'),
      findsOneWidget,
    );
  });

  // The phone reads the board in the shape the Hub writes it. The names are
  // the Hub's (hub/internal/httpapi/mobile_bubao_status.go): if the two
  // sides ever disagree on a name, this is where it shows.
  test('the board is read the way the Hub writes it', () {
    final status = BubaoStatus.fromJson(_hubBoardBody);
    expect(status.available, isTrue);
    expect(status.running, 2);
    expect(status.waiting, 1);
    expect(status.settled, 3);
    expect(status.tasks.length, 2);
    expect(status.tasks.first.name, '写周报');
    expect(status.tasks.first.stage, '写稿');
    expect(status.tasks.first.location, 'local');
    expect(status.tasks.first.updatedAt, isNotNull);
    expect(status.tasks.last.hasHubSession, isTrue);
    expect(status.tasks.last.cloudInstance, 'inst-1');
    expect(status.tasks.last.cloudTask, 'task-7');
  });

  // The Hub pushes the board it just stored; the phone takes the push as the
  // board. This is the frame the Hub really writes.
  test('the pushed board replaces the pulled one', () async {
    final connector = _BubaoRealtimeConnector();
    final realtime = MobileRealtimeClient(
      _testApiClient(),
      connect: connector.connect,
    );
    addTearDown(realtime.dispose);

    final container = ProviderContainer(
      overrides: [
        bubaoApiProvider.overrideWithValue(_FakeBubaoApi(_board)),
        mobileRealtimeProvider.overrideWithValue(realtime),
      ],
    );
    addTearDown(container.dispose);

    final pulled = await container.read(bubaoStatusProvider.future);
    expect(pulled.running, 3);

    realtime.start();
    // The channel has to be open first: a frame nobody listens to is lost.
    for (var i = 0; i < 50 && !realtime.isConnected; i++) {
      await Future<void>.delayed(const Duration(milliseconds: 10));
    }
    expect(realtime.isConnected, isTrue);

    connector.push({
      'type': 'bubao_status',
      'task': {
        'available': true,
        'running': 4,
        'waiting': 0,
        'settled': 1,
        'updated_at': '2026-12-09T09:00:00Z',
        'machine_id': 'gui-wire',
        'received_at': '2026-12-09T09:00:01Z',
        'tasks': [
          {
            'key': 'D:/tasks/c',
            'name': '新的一件',
            'bucket': 'running',
            'status': 'running',
          },
        ],
      },
    });
    await Future<void>.delayed(const Duration(milliseconds: 50));

    final pushed = container.read(bubaoStatusProvider).requireValue;
    expect(pushed.running, 4);
    expect(pushed.waiting, 0);
    expect(pushed.tasks.length, 1);
    expect(pushed.tasks.single.name, '新的一件');
  });

  // 读不到 Hub 的时候，手机要说读不到 —— 不能拿一份空板面说「没有在跑」。
  testWidgets('a phone that cannot read the Hub says so', (tester) async {
    await tester.pumpWidget(_failingHost());
    await tester.pumpAndSettle();

    expect(find.text('读不到布宝的进度'), findsOneWidget);
    expect(find.text('现在没有布宝在盯的活'), findsNothing);
  });

  // 桌面端报过、但布宝手上一件活都没有：这是「没有在跑」，不是「读不到」。
  testWidgets('a board with nothing on it says so', (tester) async {
    await tester.pumpWidget(
      _host(const BubaoStatus(available: true)),
    );
    await tester.pumpAndSettle();

    expect(find.text('现在没有布宝在盯的活'), findsOneWidget);
    expect(find.text('读不到布宝的进度'), findsNothing);
  });

  // 读失败时不清空：手里那份旧板面比一份空板面诚实 —— 空板面读起来像
  // 「没有在跑的活」。
  test('a failed read keeps the board that is on screen', () async {
    final api = _FlakyBubaoApi(_board);
    final container = ProviderContainer(
      overrides: [
        bubaoApiProvider.overrideWithValue(api),
        // 不接真的推送通道：它会顺着 apiClientProvider 去读安全存储，
        // 那是真机上的东西，测试里没有。
        mobileRealtimeProvider.overrideWith((ref) => null),
      ],
    );
    addTearDown(container.dispose);

    final pulled = await container.read(bubaoStatusProvider.future);
    expect(pulled.running, 3);

    await container.read(bubaoStatusProvider.notifier).refresh();

    final after = container.read(bubaoStatusProvider).requireValue;
    expect(after.running, 3, reason: 'a failed read must not clear the board');
    expect(after.tasks.length, 3);
    expect(api.calls, 2);
  });

  // 状态页顶上那张卡：角标上的数字就是板面上的数字。
  testWidgets('the card shows how many are running', (tester) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: [bubaoStatusProvider.overrideWith(() => _FakeBubao(_board))],
        child: l10nApp(child: const BubaoSummaryCard()),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('3 件在跑'), findsOneWidget);
    expect(find.text('3'), findsOneWidget);
  });

  // 「读不到」和「还没报过」是两回事：卡上不能混成一句。
  testWidgets('the card says it cannot read the Hub', (tester) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: [bubaoStatusProvider.overrideWith(() => _FailingBubao())],
        child: l10nApp(child: const BubaoSummaryCard()),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('读不到布宝的进度'), findsOneWidget);
    expect(find.text('电脑还没报过进度'), findsNothing);
  });

  testWidgets('the card says the desktop never reported', (tester) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          bubaoStatusProvider.overrideWith(() => _FakeBubao(BubaoStatus.empty)),
        ],
        child: l10nApp(child: const BubaoSummaryCard()),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('电脑还没报过进度'), findsOneWidget);
    expect(find.text('读不到布宝的进度'), findsNothing);
  });

  // 件数说的是全部在盯的活，列出来的最多 20 件：对不上时说清楚还有几件没列。
  testWidgets('the board says how many are not listed', (tester) async {
    await tester.pumpWidget(
      _host(
        const BubaoStatus(
          available: true,
          running: 3,
          tasks: [
            BubaoTask(
              key: 'D:/tasks/a',
              name: '写周报',
              bucket: 'running',
              status: 'running',
            ),
          ],
        ),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('还有 2 件没列出来'), findsOneWidget);
  });

  // 几分钟没更新，说明那台电脑已经不报了 —— 不能让人以为数字是此刻的。
  testWidgets('a board that stopped reporting says so', (tester) async {
    await tester.pumpWidget(
      _host(
        BubaoStatus(
          available: true,
          running: 1,
          updatedAt: DateTime.now().subtract(const Duration(minutes: 10)),
          tasks: const [
            BubaoTask(
              key: 'D:/tasks/a',
              name: '写周报',
              bucket: 'running',
              status: 'running',
            ),
          ],
        ),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('电脑已经有一会儿没报进度了'), findsOneWidget);
  });

  testWidgets('a fresh board says when it was updated', (tester) async {
    await tester.pumpWidget(
      _host(
        BubaoStatus(
          available: true,
          running: 1,
          updatedAt: DateTime.now(),
          tasks: const [
            BubaoTask(
              key: 'D:/tasks/a',
              name: '写周报',
              bucket: 'running',
              status: 'running',
            ),
          ],
        ),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.textContaining('更新'), findsOneWidget);
    expect(find.text('电脑已经有一会儿没报进度了'), findsNothing);
  });
}
