import 'dart:async';

import 'package:characters/characters.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/account_store.dart';
import 'package:mobilebot/core/api_client.dart';
import 'package:mobilebot/core/providers.dart';
import 'package:mobilebot/features/bots/bot_api.dart';
import 'package:mobilebot/features/bots/bot_chat_controller.dart';
import 'package:mobilebot/features/bots/bot_models.dart';
import 'package:mobilebot/features/bots/bot_poll_backoff.dart';
import 'package:mobilebot/core/hub_config.dart';
import 'package:mobilebot/features/bots/bots_controller.dart';
import 'package:mobilebot/features/bots/message_order.dart';
import 'package:mobilebot/features/bots/send_trace.dart';

final _account = Account(
  key: 'test@example.com',
  label: 'test',
  hubUrl: 'https://hub.example.com',
  token: 'tok',
  clientId: 'c1',
  addedAt: DateTime(2026),
);

class _FakeApi extends BotApi {
  _FakeApi() : super(ApiClient(_account));

  int conversationCalls = 0;
  ConversationPage page = const ConversationPage();
  List<ConversationPage> scripted = const [];
  int _scriptedAt = 0;
  SendResult? sendResult;
  Object? sendError;
  final pollAnswers = <BotReply?>[];
  String? cancelledRunId;
  String? lastContinueSession;
  String? lastAskRun;
  String? lastSent;
  int sendCalls = 0;
  final sentIds = <String>[];
  Completer<void>? sendGate;

  @override
  Future<ConversationPage> conversation({
    String botId = '',
    int after = 0,
    int limit = 200,
    int waitSeconds = 0,
  }) async {
    conversationCalls++;
    if (scripted.isNotEmpty && waitSeconds == 0) {
      final i = _scriptedAt < scripted.length
          ? _scriptedAt
          : scripted.length - 1;
      if (_scriptedAt < scripted.length) _scriptedAt++;
      return scripted[i];
    }
    return page;
  }

  @override
  Future<SendResult> sendMessage(
    String botId, {
    required String content,
    BotPhase? phase,
    String? clientMessageId,
    String? continueSession,
    String? askRun,
  }) async {
    lastContinueSession = continueSession;
    lastAskRun = askRun;
    lastSent = content;
    sendCalls++;
    sentIds.add(clientMessageId ?? '');
    if (sendGate != null) await sendGate!.future;
    if (sendError != null) throw sendError!;
    return sendResult ?? SendResult.settled(const BotReply(text: '好的，收到'));
  }

  int pollCalls = 0;
  final polledRuns = <String>[];

  @override
  Future<BotReply?> pollRun(
    String botId,
    String runId, {
    bool trackSignal = true,
  }) async {
    pollCalls++;
    polledRuns.add(runId);
    pollTimes.add(DateTime.now());
    return pollAnswers.isEmpty
        ? const BotReply(text: '跑完了')
        : pollAnswers.removeAt(0);
  }

  /// When each run poll happened — the poll gaps are what the poll
  /// cadence is measured from.
  final pollTimes = <DateTime>[];

  /// What the run reports per poll, as the state fingerprint. Null = the
  /// run reports the same state every time (nothing moved).
  String Function(int pollIndex)? runSignal;

  @override
  String runSignalFor(String runId) {
    final signal = runSignal;
    if (signal == null) return '';
    return signal(pollCalls);
  }

  List<ActiveRun> runs = const [];

  /// Files the desktop holds by path. A path missing here fails the read the
  /// same way Hub does.
  final desktopFiles = <String, BotReplyFile>{};
  final desktopFileAsks = <String>[];

  @override
  Future<BotReplyFile> desktopFile(
    String botId,
    String path, {
    String name = '',
  }) async {
    desktopFileAsks.add(path);
    final file = desktopFiles[path];
    if (file == null) {
      throw const HubApiException('INVALID_INPUT', 'no such file', statusCode: 400);
    }
    return file;
  }

  @override
  Future<List<ActiveRun>> activeRuns(String botId) async => runs;

  @override
  Future<List<PendingDelivery>> pendingDeliveries() async => const [];

  final written = <Map<String, dynamic>>[];

  @override
  Future<void> writeConversation(
    String clientId,
    List<Map<String, dynamic>> entries,
  ) async {
    written.addAll(entries);
  }

  @override
  Future<void> ackRun(String botId, String runId) async {}

  @override
  Future<void> cancelRun(String botId, String runId) async {
    cancelledRunId = runId;
  }

  QueueView queueView = const QueueView(state: 'queued', position: 2);

  @override
  Future<QueueView> queueStatus(String botId, String clientMessageId) async =>
      queueView;
}

class _FakeSession extends SessionController {
  @override
  SessionState build() =>
      SessionState(loaded: true, accounts: [_account], active: _account);
}

ProviderContainer _container(_FakeApi api) => ProviderContainer(
  overrides: [
    botApiProvider.overrideWithValue(api),
    botChatBotIdProvider.overrideWithValue('b1'),
    sessionProvider.overrideWith(_FakeSession.new),
  ],
);

/// The gaps between run polls, in milliseconds.
List<int> _pollGaps(_FakeApi api) {
  final times = api.pollTimes;
  return [
    for (var i = 1; i < times.length; i++)
      times[i].difference(times[i - 1]).inMilliseconds,
  ];
}

/// Waits until [predicate] holds or the deadline passes; chat work is async.
Future<void> _until(
  bool Function() ok, {
  Duration timeout = const Duration(seconds: 5),
}) async {
  final end = DateTime.now().add(timeout);
  while (!ok() && DateTime.now().isBefore(end)) {
    await Future<void>.delayed(const Duration(milliseconds: 20));
  }
  expect(ok(), isTrue);
}

ConversationEntry _msg(
  int seq,
  String id,
  String role,
  String content, {
  int? created,
  String requestId = '',
  bool withAt = true,
  String runId = '',
  List<String> attachmentIds = const [],
  bool pending = false,
}) => ConversationEntry(
  seq: seq,
  createdSeq: created ?? seq,
  botId: 'b1',
  id: id,
  kind: 'message',
  data: {
    'role': role,
    'content': content,
    if (requestId.isNotEmpty) 'requestId': requestId,
    if (runId.isNotEmpty) 'runId': runId,
    if (attachmentIds.isNotEmpty) 'attachmentIds': attachmentIds,
    if (pending) 'pending': true,
    if (withAt)
      'at': DateTime.fromMillisecondsSinceEpoch(
        seq * 1000,
        isUtc: true,
      ).toIso8601String(),
  },
);

void main() {
  test('history merges journal entries in created order', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 3,
        entries: [
          _msg(3, 'm3', 'assistant', '第三条'),
          _msg(1, 'm1', 'user', '第一条'),
          _msg(2, 'm2', 'assistant', '第二条'),
        ],
      );
    final container = _container(api);
    addTearDown(container.dispose);

    await _until(() => !container.read(botChatProvider).loadingHistory);
    final messages = container.read(botChatProvider).messages;
    expect(messages.map((m) => m.id), ['m1', 'm2', 'm3']);
    expect(messages.first.role, 'user');
    // The live step phrase is empty until a 202 poll reports one.
    expect(container.read(botChatProvider).activity, isEmpty);
  });

  test('history keeps an edited line at its first sequence', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 5,
        entries: [
          _msg(5, 'm1', 'user', '先', created: 1, withAt: false),
          _msg(2, 'm2', 'user', '后', created: 2, withAt: false),
        ],
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);
    expect(container.read(botChatProvider).messages.map((m) => m.id), [
      'm1',
      'm2',
    ]);
  });

  test(
    'a pending send keeps its sequence so the reply stays below it',
    () async {
      final api = _FakeApi()..sendGate = Completer<void>();
      final container = _container(api);
      addTearDown(container.dispose);
      await _until(() => !container.read(botChatProvider).loadingHistory);

      final send = container.read(botChatProvider.notifier).send('先问');
      await _until(
        () => container.read(botChatProvider).messages.any((m) => m.pending),
      );
      final id = container
          .read(botChatProvider)
          .messages
          .firstWhere((m) => m.pending)
          .id;
      api.page = ConversationPage(
        head: 2,
        entries: [
          ConversationEntry(
            seq: 1,
            createdSeq: 1,
            botId: 'b1',
            id: id,
            kind: 'message',
            data: {'role': 'user', 'content': '先问'},
          ),
          ConversationEntry(
            seq: 2,
            createdSeq: 2,
            botId: 'b1',
            id: 'ans',
            kind: 'message',
            data: {'role': 'assistant', 'content': '答'},
          ),
        ],
      );
      await _until(() {
        final messages = container.read(botChatProvider).messages;
        return messages.length >= 2 && messages.first.syncSeq == 1;
      });
      final messages = container.read(botChatProvider).messages;
      expect(messages.map((m) => m.content), ['先问', '答']);
      expect(messages.first.pending, isTrue);
      api.sendGate!.complete();
      await send;
    },
  );

  test(
    'history follows the server sequence when client clocks disagree',
    () async {
      final api = _FakeApi()
        ..page = ConversationPage(
          head: 3,
          entries: [
            _msg(2, 'm-2z-bbb', 'assistant', '后发', created: 2, withAt: false),
            _msg(1, 'm-k0-aaa', 'user', '先发', created: 1, withAt: false),
          ],
        );
      final container = _container(api);
      addTearDown(container.dispose);

      await _until(() => !container.read(botChatProvider).loadingHistory);
      expect(container.read(botChatProvider).messages.map((m) => m.id), [
        'm-k0-aaa',
        'm-2z-bbb',
      ]);
    },
  );

  test('a synced line with attachment ids re-fetches the run media', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 2,
        entries: [
          _msg(1, 'm1', 'user', '看下屏幕', withAt: false),
          _msg(
            2,
            'm2',
            'assistant',
            '截图在这儿',
            withAt: false,
            runId: 'run-9',
            attachmentIds: ['shot-1'],
          ),
        ],
      )
      ..pollAnswers.add(
        const BotReply(
          text: '截图在这儿',
          images: [
            BotReplyImage(
              mime: 'image/png',
              data: 'aW1n',
              attachmentId: 'shot-1',
            ),
          ],
        ),
      );
    final container = _container(api);
    addTearDown(container.dispose);

    await _until(
      () => container
          .read(botChatProvider)
          .messages
          .any((m) => m.images.isNotEmpty),
    );
    final message = container
        .read(botChatProvider)
        .messages
        .firstWhere((m) => m.id == 'm2');
    expect(message.images.single.attachmentId, 'shot-1');
    expect(message.images.single.data, 'aW1n');
    expect(api.polledRuns, ['run-9']);
  });

  // The desktop agent saves a delivered file on its own Windows path and
  // says so in the bubble; Hub cannot read that path, so the bytes have to
  // travel with the reply or the phone shows the sentence and no file.
  test('a reply carrying file bytes shows the file on the bubble', () async {
    final api = _FakeApi()
      ..sendResult = SendResult.admitted(
        const BotRun(runId: 'run-pdf', status: 'running'),
      )
      ..pollAnswers.add(
        const BotReply(
          text: 'PDF 已经发到聊天里了',
          files: [
            BotReplyFile(
              name: '北京天气报告.pdf',
              mime: 'application/pdf',
              data: 'JVBERi0xLjQK',
            ),
          ],
          localFilePaths: [
            r'C:\Users\me\.maclaw\data\tasks\x\workspace\beijing.pdf',
          ],
        ),
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('生成pdf');
    await _until(
      () => container
          .read(botChatProvider)
          .messages
          .any((m) => m.role == 'assistant' && m.files.isNotEmpty),
      timeout: const Duration(seconds: 8),
    );
    final shown = container
        .read(botChatProvider)
        .messages
        .lastWhere((m) => m.role == 'assistant');
    expect(shown.files.single.name, '北京天气报告.pdf');
    expect(shown.files.single.data, 'JVBERi0xLjQK');
  });

  test('a path-only reply asks Hub by file name', () async {
    const path = r'C:\Users\me\.maclaw\data\tasks\x\workspace\report.pdf';
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 1,
        entries: [
          ConversationEntry(
            seq: 1,
            createdSeq: 1,
            botId: 'b1',
            id: 'm-file',
            kind: 'message',
            data: {
              'role': 'assistant',
              'content': 'PDF 已经发到聊天里了',
              'localFilePaths': [path],
              'at': DateTime.now().toIso8601String(),
            },
          ),
        ],
      )
      ..desktopFiles[path] = const BotReplyFile(
        name: 'report.pdf',
        mime: 'application/pdf',
        data: 'JVBERi0xLjQK',
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(
      () => container
          .read(botChatProvider)
          .messages
          .any((m) => m.files.isNotEmpty),
    );
    expect(api.desktopFileAsks, [path]);
    final message = container
        .read(botChatProvider)
        .messages
        .firstWhere((m) => m.id == 'm-file');
    expect(message.files.single.data, 'JVBERi0xLjQK');
  });

  test('a synced line without a timestamp does not probe run media', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 1,
        entries: [
          _msg(1, 'm1', 'assistant', '纯文本', withAt: false, runId: 'run-8'),
        ],
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);
    await Future<void>.delayed(const Duration(milliseconds: 100));
    // Idless probing needs a usable `at` for the freshness bound — without
    // one the line is skipped.
    expect(api.pollCalls, 0);
    expect(container.read(botChatProvider).messages.single.images, isEmpty);
  });

  // The desktop saves delivered files on its own disk, so its journal
  // projection usually carries neither bytes nor attachment ids — only a
  // runId. After a restart (or on a phone watching a desktop-sent turn) the
  // refetch must still fire for recent bubbles, or attachments vanish.
  test('a recent idless synced reply re-fetches run media', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 1,
        entries: [
          ConversationEntry(
            seq: 1,
            createdSeq: 1,
            botId: 'b1',
            id: 'm1',
            kind: 'message',
            data: {
              'role': 'assistant',
              'content': '文件在这儿',
              'runId': 'run-7',
              'at': DateTime.now().toIso8601String(),
            },
          ),
        ],
      )
      ..pollAnswers.add(
        const BotReply(
          text: '文件在这儿',
          files: [
            BotReplyFile(name: '报告.pdf', mime: 'application/pdf', data: 'YWJj'),
          ],
        ),
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(
      () => container.read(botChatProvider).messages.any(
        (m) => m.files.isNotEmpty,
      ),
    );
    expect(api.polledRuns, ['run-7']);
    expect(container.read(botChatProvider).messages.single.files.single.name,
        '报告.pdf');
  });

  test('a stale idless synced reply does not probe run media', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 1,
        entries: [
          // `_msg` stamps `at` from the seq (epoch for small seqs) — far
          // outside the 48h probe window.
          _msg(1, 'm1', 'assistant', '很早的回复', runId: 'run-6'),
        ],
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);
    await Future<void>.delayed(const Duration(milliseconds: 100));
    expect(api.pollCalls, 0);
    expect(container.read(botChatProvider).messages.single.files, isEmpty);
  });

  test(
    'history reads every page and keeps one copy of a server line',
    () async {
      final api = _FakeApi()
        ..scripted = [
          ConversationPage(
            head: 5,
            next: 4,
            more: true,
            entries: [
              _msg(
                4,
                'copy',
                'assistant',
                '第一条',
                created: 4,
                requestId: 'n1:target',
              ),
              _msg(2, 'm2', 'user', '后', created: 2),
            ],
          ),
          ConversationPage(
            head: 5,
            next: 5,
            more: false,
            entries: [
              _msg(5, 'm3', 'assistant', '第三条', created: 3),
              _msg(
                1,
                'orig',
                'assistant',
                '第一条',
                created: 1,
                requestId: 'n1:target',
              ),
            ],
          ),
        ];
      final container = _container(api);
      addTearDown(container.dispose);
      await _until(() => !container.read(botChatProvider).loadingHistory);
      final messages = container.read(botChatProvider).messages;
      expect(messages.map((m) => m.content), ['第一条', '后', '第三条']);
      expect(messages.first.syncSeq, 1);
      expect(api.conversationCalls, greaterThanOrEqualTo(2));
    },
  );

  test('send settles a synchronous reply', () async {
    final api = _FakeApi();
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('你好');
    final state = container.read(botChatProvider);
    expect(state.sending, isFalse);
    expect(state.messages.length, 2);
    expect(state.messages[0].role, 'user');
    expect(state.messages[0].pending, isFalse);
    expect(state.messages[1].content, '好的，收到');
  });

  test('send admitted run polls until the reply lands', () async {
    final api = _FakeApi()
      ..sendResult = SendResult.admitted(
        const BotRun(runId: 'r1', status: 'running'),
      )
      ..pollAnswers.addAll([null, const BotReply(text: '跑完了')]);
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('干活');
    expect(container.read(botChatProvider).activeRunId, 'r1');

    // The composer frees right after admission; wait for the poll to land
    // the reply (two ticks at ~1.6s each).
    expect(container.read(botChatProvider).sending, isFalse);
    // The user bubble is settled immediately — no "发送中" spinner.
    final userMsg = container.read(botChatProvider).messages.firstWhere(
      (m) => m.role == 'user',
    );
    expect(userMsg.pending, isFalse);
    expect(userMsg.failed, isFalse);
    expect(userMsg.queued, isFalse);
    await _until(
      () => container.read(botChatProvider).activeRunId == null,
      timeout: const Duration(seconds: 8),
    );
    final messages = container.read(botChatProvider).messages;
    expect(messages.last.content, '跑完了');
    expect(messages.last.role, 'assistant');
    // The live step phrase is cleared when the run settles.
    expect(container.read(botChatProvider).activity, isEmpty);
  });

  test('queued send marks the bubble and appends the ack', () async {
    final api = _FakeApi()
      ..sendResult = SendResult.queued(position: 2, ack: '收到，排队处理');
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('忙完帮我做这个');
    final state = container.read(botChatProvider);
    expect(state.sending, isFalse);
    expect(state.activeRunId, isNull);
    expect(state.messages[0].queued, isTrue);
    expect(state.messages[0].pending, isFalse);
    expect(state.messages[1].ack, isTrue);
    expect(state.messages[1].content, '收到，排队处理');
  });

  test('admitted run shows the ack bubble while polling', () async {
    final api = _FakeApi()
      ..sendResult = SendResult.admitted(
        const BotRun(runId: 'r1', status: 'running'),
        ack: '好的，这就去',
        routedTitle: '整理周报',
      )
      ..pollAnswers.addAll([const BotReply(text: '完成了')]);
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('干活');
    expect(container.read(botChatProvider).messages[1].ack, isTrue);
    expect(
      container.read(botChatProvider).messages[1].content,
      contains('整理周报'),
    );
    await _until(
      () => container.read(botChatProvider).activeRunId == null,
      timeout: const Duration(seconds: 8),
    );
  });

  test('a synced reply clears the queue tag on earlier user bubbles', () async {
    final api = _FakeApi()..sendResult = SendResult.queued(position: 1);
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('排队的事');
    expect(container.read(botChatProvider).messages[0].queued, isTrue);

    // The queued run finishes elsewhere; its reply lands via the journal.
    api.page = ConversationPage(
      head: 3,
      entries: [
        _msg(1, 'u1', 'user', '排队的事'),
        _msg(2, 'a1', 'assistant', '做完了'),
      ],
    );
    // Trigger a sync by forcing a reload through refresh-equivalent path:
    // _syncOnce runs on a timer; emulate by re-entering history load.
    await container.read(botChatProvider.notifier).send('');
    await _until(
      () => container
          .read(botChatProvider)
          .messages
          .any((m) => m.content == '做完了'),
      timeout: const Duration(seconds: 6),
    );
    expect(
      container.read(botChatProvider).messages.where((m) => m.queued),
      isEmpty,
    );
  });

  test(
    'a queued bubble tracks its live position and clears when running',
    () async {
      final api = _FakeApi()
        ..sendResult = SendResult.queued(position: 1)
        ..queueView = const QueueView(state: 'queued', position: 2);
      final container = _container(api);
      addTearDown(container.dispose);
      await _until(() => !container.read(botChatProvider).loadingHistory);

      await container.read(botChatProvider.notifier).send('排队的事');
      final msgId = container
          .read(botChatProvider)
          .messages
          .firstWhere((m) => m.isUser)
          .id;

      // The sync loop polls queue/{cmid} and lands the live position.
      await _until(
        () =>
            container
                .read(botChatProvider)
                .messages
                .firstWhere((m) => m.id == msgId)
                .queuePosition ==
            2,
      );

      // Once the queue view leaves queued/held the tag clears.
      api.queueView = const QueueView(state: 'running', runId: 'r9');
      await _until(
        () => !container
            .read(botChatProvider)
            .messages
            .firstWhere((m) => m.id == msgId)
            .queued,
      );
    },
  );

  test(
    'a message that waited out an offline node shows why it stopped',
    () async {
      final api = _FakeApi()
        ..sendResult = SendResult.queued(
          position: 1,
          ack: '这台内网电脑暂时连不上，这条消息先排着。',
        )
        ..queueView = const QueueView(
          state: 'gave_up',
          outcome: '这台内网电脑还没连回来，这条消息先停在这里。',
        );
      final container = _container(api);
      addTearDown(container.dispose);
      await _until(() => !container.read(botChatProvider).loadingHistory);

      await container.read(botChatProvider.notifier).send('打开报表');
      await _until(
        () => container
            .read(botChatProvider)
            .messages
            .any((m) => m.content == '这台内网电脑还没连回来，这条消息先停在这里。'),
      );
      final messages = container.read(botChatProvider).messages;
      expect(messages.firstWhere((m) => m.isUser).queued, isFalse);
      expect(
        messages.where((m) => m.content == '这台内网电脑还没连回来，这条消息先停在这里。'),
        hasLength(1),
      );
      await _until(
        () => api.written.any(
          (entry) =>
              entry['data'] is Map &&
              (entry['data'] as Map)['content'] == '这台内网电脑还没连回来，这条消息先停在这里。',
        ),
      );
    },
  );

  test('a still-running turn is adopted after reopening the chat', () async {
    final api = _FakeApi()
      ..runs = const [
        ActiveRun(runId: 'r-live', status: 'running', task: '跑着的任务'),
      ]
      ..pollAnswers.add(const BotReply(text: '跑完了'));
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    // The recovered run resumes polling; the composer stays free so the
    // person can still queue messages or answer a pending ask card.
    await _until(() => container.read(botChatProvider).activeRunId == 'r-live');
    expect(container.read(botChatProvider).sending, isFalse);

    await _until(
      () => container.read(botChatProvider).activeRunId == null,
      timeout: const Duration(seconds: 8),
    );
    expect(
      container.read(botChatProvider).messages.map((m) => m.content),
      contains('跑完了'),
    );
  });

  test('a second send while the run executes queues server-side', () async {
    final api = _FakeApi()
      ..sendResult = SendResult.admitted(
        const BotRun(runId: 'r1', status: 'running'),
      )
      ..pollAnswers.addAll([null, null]); // keep the run in flight
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('第一件事');
    expect(container.read(botChatProvider).sending, isFalse);
    expect(container.read(botChatProvider).activeRunId, 'r1');

    // While the turn runs, the next message goes out and lands in the
    // Hub queue — the composer must not be locked out.
    api.sendResult = SendResult.queued(position: 1);
    final queuedNext = await container
        .read(botChatProvider.notifier)
        .send('排队第二件事');
    expect(queuedNext, isTrue);
    final parked = container
        .read(botChatProvider)
        .messages
        .firstWhere((m) => m.isUser && m.content == '排队第二件事');
    expect(parked.queued, isTrue);
    expect(parked.queuePosition, 1);
    expect(container.read(botChatProvider).activeRunId, 'r1');
  });

  test('/clear keeps only in-flight bubbles locally', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 2,
        entries: [
          _msg(1, 'u1', 'user', '历史一'),
          _msg(2, 'a1', 'assistant', '历史答一'),
        ],
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);
    expect(container.read(botChatProvider).messages, hasLength(2));

    await container.read(botChatProvider.notifier).send('/clear');
    expect(container.read(botChatProvider).messages, isEmpty);
    expect(api.lastSent, isNull); // never reaches the Hub
  });

  test('send failure copy maps codes and stays one line', () {
    expect(
      userFacingSendFailure(code: 'BOT_DISABLED', message: '服务器没有开通bot功能'),
      '当前账号未开通 MBot，请联系管理员',
    );
    expect(
      userFacingSendFailure(message: 'bot service is unavailable'),
      '无法连接服务器，请检查网络',
    );
    expect(
      userFacingSendFailure(message: 'StateError: hub down'),
      'hub down',
    );
    final long = userFacingSendFailure(
      message: '这是一段很长的未知失败说明，用来确认气泡下方不会被撑开布局。',
      maxChars: 12,
    );
    expect(long.characters.length, 12);
    expect(long.endsWith('…'), isTrue);
    expect(
      failureMessage(const HubApiException('HTTP_401', '', statusCode: 401)),
      '登录已过期，请重新登录',
    );
    expect(sendNeverReachedServer(StateError('SocketException: failed')), isTrue);
    expect(
      sendNeverReachedServer(
        const HubApiException('HTTP_503', 'bad gateway', statusCode: 503),
      ),
      isTrue,
    );
    expect(
      sendNeverReachedServer(
        const HubApiException('BOT_DISABLED', 'off', statusCode: 403),
      ),
      isFalse,
    );
    expect(
      userFacingSendFailure(code: 'HTTP_502', statusCode: 502),
      '发送超时，可能已送达，请勿重复发送',
    );
    expect(
      userFacingSendFailure(code: 'HTTP_500', statusCode: 500),
      '发送超时，可能已送达，请勿重复发送',
    );
    expect(sendConfirmedUnsent(StateError('SocketException: failed')), isTrue);
    expect(
      sendConfirmedUnsent(
        const HubApiException('HTTP_503', 'bad gateway', statusCode: 503),
      ),
      isFalse,
    );
    expect(
      userFacingSendFailure(code: 'DESKTOP_ASLEEP', message: 'asleep'),
      '桌面在休眠，请先唤醒再发送',
    );
    expect(
      userFacingSendFailure(code: 'RATE_LIMITED', statusCode: 429),
      '发送太频繁，请稍后再试',
    );
    expect(
      userFacingSendFailure(message: '等待回复超时'),
      '等待回复超时，MBot 可能仍在处理，可稍后查看任务状态',
    );
    expect(
      userFacingSendFailure(message: 'credits limit is exhausted'),
      'Credits 已用完，请充值或改用自己的模型',
    );
    expect(userFacingSendFailure(), '操作失败，请重试');
    expect(
      sendNeverReachedServer(
        const HubApiException('HTTP_504', 'gateway', statusCode: 504),
      ),
      isFalse,
    );
    expect(
      sendOutcomeUncertain(
        const HubApiException('HTTP_504', 'gateway', statusCode: 504),
      ),
      isTrue,
    );
    expect(
      userFacingSendFailure(code: 'HTTP_504', statusCode: 504),
      '发送超时，可能已送达，请勿重复发送',
    );
    expect(sendNeverReachedServer(StateError('connection timed out')), isFalse);
    expect(sendOutcomeUncertain(StateError('connection timed out')), isTrue);
    expect(
      sendNeverReachedServer(
        const HubApiException('UNKNOWN', 'no answer'),
      ),
      isTrue,
    );
    expect(
      sendNeverReachedServer(
        const HubApiException('RATE_LIMITED', 'slow down', statusCode: 429),
      ),
      isFalse,
    );
    expect(
      failureMessage(const HubApiException('BOT_NOT_FOUND', 'gone', statusCode: 404)),
      '该 MBot 不存在或已被删除',
    );
  });

  test('failed send marks the bubble and retry resends it', () async {
    final api = _FakeApi()..sendError = StateError('hub down');
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('试一次');
    var state = container.read(botChatProvider);
    expect(state.messages.single.failed, isTrue);
    expect(state.messages.single.failureReason, isNotEmpty);
    expect(state.error, state.messages.single.failureReason);
    expect(state.channelError, state.messages.single.failureReason);
    expect(state.sending, isFalse);

    // A down channel must not swallow the next send.
    await container.read(botChatProvider.notifier).send('再试一次');
    state = container.read(botChatProvider);
    expect(state.messages.where((m) => m.failed), hasLength(2));
    expect(api.lastSent, '再试一次');

    // Hub recovers; retry drops the failed bubble and sends again.
    api.sendError = null;
    await container
        .read(botChatProvider.notifier)
        .retry(state.messages.lastWhere((m) => m.failed));
    state = container.read(botChatProvider);
    expect(state.messages.last.content, '好的，收到');
    expect(state.channelError, isEmpty);
  });

  test('a confirmed miss retries once with the same client message id', () async {
    final api = _FakeApi()..sendError = StateError('SocketException: offline');
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('自动重试');
    final state = container.read(botChatProvider);
    expect(api.sendCalls, 2);
    expect(api.sentIds, hasLength(2));
    expect(api.sentIds[0], api.sentIds[1]);
    expect(api.sentIds[0], state.messages.single.id);
    expect(state.messages.single.failed, isTrue);
    expect(state.channelError, isNotEmpty);
  });

  test('a timeout is not resent and says it may already be delivered', () async {
    final api = _FakeApi()..sendError = StateError('connection timed out');
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('别重发');
    final state = container.read(botChatProvider);
    expect(api.sendCalls, 1);
    expect(state.messages.single.failed, isTrue);
    expect(state.messages.single.failureReason, '发送超时，可能已送达，请勿重复发送');
    expect(state.channelError, isEmpty);
  });


  test('a second send while the first is on the wire is not dropped', () async {
    final gate = Completer<void>();
    final api = _FakeApi()..sendGate = gate;
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    final notifier = container.read(botChatProvider.notifier);
    final first = notifier.send('第一条');
    await _until(() => container.read(botChatProvider).sending);
    final second = notifier.send('第二条');
    await _until(
      () => container.read(botChatProvider).messages.length >= 2,
    );

    var state = container.read(botChatProvider);
    expect(state.messages.map((m) => m.content), ['第一条', '第二条']);
    expect(state.messages.last.pending, isTrue);
    expect(api.lastSent, '第一条');

    gate.complete();
    expect(await first, isTrue);
    expect(await second, isTrue);
    state = container.read(botChatProvider);
    expect(
      state.messages.where((m) => m.isUser).map((m) => m.content),
      ['第一条', '第二条'],
    );
    expect(state.messages.where((m) => m.isUser && m.failed), isEmpty);
    expect(state.messages.where((m) => m.isUser && m.pending), isEmpty);
    expect(api.lastSent, '第二条');
  });


  test('a channel miss retries each queued send once, then the next send still goes', () async {
    final gate = Completer<void>();
    final api = _FakeApi()
      ..sendGate = gate
      ..sendError = StateError('SocketException: offline');
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    final notifier = container.read(botChatProvider.notifier);
    final first = notifier.send('第一条');
    await _until(() => container.read(botChatProvider).sending);
    final second = notifier.send('第二条');
    await _until(() => container.read(botChatProvider).messages.length >= 2);

    gate.complete();
    expect(await first, isFalse);
    expect(await second, isFalse);

    var state = container.read(botChatProvider);
    expect(state.messages.where((m) => m.isUser && m.failed), hasLength(2));
    expect(state.messages.where((m) => m.pending), isEmpty);
    expect(state.channelError, isNotEmpty);
    expect(state.sending, isFalse);
    expect(api.lastSent, '第二条');
    expect(api.sendCalls, 4);
    expect(api.sentIds[0], api.sentIds[1]);
    expect(api.sentIds[2], api.sentIds[3]);
    expect(api.sentIds[0], isNot(api.sentIds[2]));

    // A down channel must not swallow a later attempt.
    final third = notifier.send('第三条');
    expect(await third, isFalse);
    state = container.read(botChatProvider);
    expect(state.messages.where((m) => m.isUser).map((m) => m.content), [
      '第一条',
      '第二条',
      '第三条',
    ]);
    expect(state.messages.every((m) => m.failed), isTrue);
    expect(api.lastSent, '第三条');
    expect(api.sendCalls, 6);
    expect(state.channelError, isNotEmpty);
  });

  test('ten quick misses each retry once with their own id', () async {
    final api = _FakeApi()..sendError = StateError('SocketException: offline');
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    final notifier = container.read(botChatProvider.notifier);
    final pending = [for (var i = 0; i < 10; i++) notifier.send('连发$i')];
    final results = await Future.wait(pending);
    expect(results, everyElement(isFalse));

    final state = container.read(botChatProvider);
    final users = state.messages.where((m) => m.isUser).toList();
    expect(users, hasLength(10));
    expect(users.every((m) => m.failed && !m.pending), isTrue);
    expect(api.sendCalls, 20);
    final ids = users.map((m) => m.id).toList();
    expect(ids.toSet(), hasLength(10));
    for (final id in ids) {
      expect(api.sentIds.where((sent) => sent == id), hasLength(2));
    }
  });

  test('a timeout does not drop the rest of the burst or retry them', () async {
    final api = _FakeApi()..sendError = StateError('connection timed out');
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    final notifier = container.read(botChatProvider.notifier);
    final pending = [for (var i = 0; i < 3; i++) notifier.send('超时$i')];
    final results = await Future.wait(pending);
    expect(results, everyElement(isFalse));

    final state = container.read(botChatProvider);
    final users = state.messages.where((m) => m.isUser).toList();
    expect(users, hasLength(3));
    expect(users.every((m) => m.failed && !m.pending), isTrue);
    expect(
      users.every((m) => m.failureReason == '发送超时，可能已送达，请勿重复发送'),
      isTrue,
    );
    expect(state.channelError, isEmpty);
    expect(api.sendCalls, 3);
    expect(api.sentIds.toSet(), hasLength(3));
    expect(api.sentIds, users.map((m) => m.id));
  });

  test('a reset is uncertain, so it is not retried and siblings still post once', () async {
    final api = _FakeApi()..sendError = StateError('Connection reset by peer');
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    final notifier = container.read(botChatProvider.notifier);
    final pending = [
      notifier.send('已写出'),
      notifier.send('下一条'),
    ];
    final results = await Future.wait(pending);
    expect(results, everyElement(isFalse));

    final state = container.read(botChatProvider);
    final users = state.messages.where((m) => m.isUser).toList();
    expect(users, hasLength(2));
    expect(
      users.every((m) => m.failureReason == '发送超时，可能已送达，请勿重复发送'),
      isTrue,
    );
    expect(state.channelError, isEmpty);
    expect(api.sendCalls, 2);
    expect(api.sentIds, users.map((m) => m.id));
    expect(sendConfirmedUnsent(StateError('Connection reset by peer')), isFalse);
    expect(sendOutcomeUncertain(StateError('Connection reset by peer')), isTrue);
  });

  test('the in-memory send ring keeps a retry and drops oldest lines', () async {
    SendTrace.instance.clear();
    addTearDown(SendTrace.instance.clear);
    final api = _FakeApi()..sendError = StateError('SocketException: offline');
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('诊断');
    final state = container.read(botChatProvider);
    final id = state.messages.single.id;
    final own = SendTrace.instance.text(messageId: id);
    expect(own, contains('enqueued'));
    expect(own, contains('retry'));
    expect(own, contains('post_failed'));
    expect(own, contains('id=$id'));
    expect(own, contains('reached=false'));
    expect(RegExp(r'bot=b1 reached( |$)').hasMatch(own), isFalse);
    expect(state.sendTrace, own);
    expect(
      container.read(botChatProvider.notifier).sendTraceText(messageId: id),
      own,
    );

    SendTrace.instance.clear();
    final at = DateTime.utc(2026, 11, 22);
    for (var i = 0; i < SendTrace.maxEvents + 5; i++) {
      SendTrace.instance.note(
        stage: 'pad',
        messageId: 'other-$i',
        at: at.add(Duration(seconds: i)),
      );
    }
    expect(SendTrace.instance.events, hasLength(SendTrace.maxEvents));
    expect(SendTrace.instance.text(messageId: id), isEmpty);
    final kept = SendTrace.instance.text().split('\n');
    expect(kept.first, contains('id=other-5 '));
    expect(kept.any((line) => line.contains('id=other-4 ')), isFalse);
    expect(kept.last, contains('id=other-${SendTrace.maxEvents + 4} '));
  });

  test('a business rejection does not clear an existing channel notice', () async {
    final api = _FakeApi()..sendError = StateError('SocketException: offline');
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    final notifier = container.read(botChatProvider.notifier);
    await notifier.send('断网');
    final down = container.read(botChatProvider).channelError;
    expect(down, isNotEmpty);

    api.sendError = const HubApiException(
      'DESKTOP_ASLEEP',
      'desktop is asleep',
      statusCode: 409,
    );
    await notifier.send('叫醒它');
    final state = container.read(botChatProvider);
    expect(state.channelError, down);
    expect(state.messages.last.failed, isTrue);
    expect(state.messages.last.failureReason, isNot(down));
  });


  test('a send before the client exists fails the bubble and the channel', () async {
    final container = ProviderContainer(
      overrides: [
        botApiProvider.overrideWithValue(null),
        botChatBotIdProvider.overrideWithValue('b1'),
        sessionProvider.overrideWith(_FakeSession.new),
      ],
    );
    addTearDown(container.dispose);

    final sent = container.read(botChatProvider.notifier).send('还没登录');
    await _until(() => container.read(botChatProvider).messages.isNotEmpty);
    expect(await sent, isFalse);

    final state = container.read(botChatProvider);
    expect(state.messages.single.failed, isTrue);
    expect(state.messages.single.pending, isFalse);
    expect(state.channelError, isNotEmpty);
    expect(state.sending, isFalse);
  });

  test('a send that never returns stops saying sending', () async {
    final api = _FakeApi()..sendGate = Completer<void>();
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    BotChatController.sendWatchLimit = const Duration(milliseconds: 40);
    addTearDown(() {
      BotChatController.sendWatchLimit = hubSendTimeout;
    });
    final send = container.read(botChatProvider.notifier).send('卡住了');
    await _until(
      () => container.read(botChatProvider).messages.any((m) => m.pending),
    );
    await _until(
      () => container.read(botChatProvider).messages.any((m) => m.failed),
    );
    final state = container.read(botChatProvider);
    final bubble = state.messages.single;
    expect(bubble.pending, isFalse);
    expect(bubble.failed, isTrue);
    expect(bubble.failureReason, isNotEmpty);
    expect(state.sending, isFalse);
    expect(bubble.failureReason, '发送超时，可能已送达，请勿重复发送');
    expect(state.channelError, isEmpty);
    expect(api.sendCalls, 1);

    // A late success must not rewrite the failed ending.
    api.sendGate!.complete();
    await send;
    expect(container.read(botChatProvider).messages.single.failed, isTrue);
  });

  test('a journal echo does not clear a failed send', () async {
    final api = _FakeApi()..sendError = StateError('hub down');
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('回声');
    final failed = container.read(botChatProvider).messages.single;
    expect(failed.failed, isTrue);
    api.page = ConversationPage(
      head: 1,
      entries: [_msg(1, failed.id, 'user', '回声', withAt: false)],
    );
    await _until(() {
      final m = container.read(botChatProvider).messages.single;
      return m.syncSeq == 1;
    });
    final after = container.read(botChatProvider).messages.single;
    expect(after.pending, isFalse);
    expect(after.failed, isTrue);
    expect(after.failureReason, failed.failureReason);
  });

  test('a stale pending bubble fails instead of vanishing', () async {
    final now = DateTime.now().millisecondsSinceEpoch;
    final staleId =
        'm-${(now - botPendingReplyWaitMs - 60000).toRadixString(36)}-old';
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 1,
        entries: [
          _msg(1, staleId, 'user', '昨天发出去的', pending: true, withAt: false),
        ],
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);
    final bubble = container.read(botChatProvider).messages.single;
    expect(bubble.id, staleId);
    expect(bubble.pending, isFalse);
    expect(bubble.failed, isTrue);
    expect(bubble.failureReason, isNotEmpty);
    expect(bubble.content, '昨天发出去的');
  });

  test('continueTask threads the next send via continue_session', () async {
    final api = _FakeApi();
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    final notifier = container.read(botChatProvider.notifier);
    notifier.continueTask('b1#run-42');
    expect(container.read(botChatProvider).continueThread, 'b1#run-42');

    // Foreign threads are rejected.
    notifier.continueTask('other-bot#x');
    expect(container.read(botChatProvider).continueThread, isEmpty);
    notifier.continueTask('b1#run-42');

    await notifier.send('接着做');
    expect(api.lastContinueSession, 'b1#run-42');
    expect(container.read(botChatProvider).continueThread, isEmpty);
  });

  test('answering an ask routes back to the asking run and thread', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 1,
        entries: [
          ConversationEntry(
            seq: 1,
            createdSeq: 1,
            botId: 'b1',
            id: 'ask1',
            kind: 'message',
            data: {
              'role': 'assistant',
              'content': '选哪个？',
              'runId': 'run-7',
              'conversation': 'b1#run-7',
              'at': DateTime(2026).toIso8601String(),
            },
          ),
        ],
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    final ask = container.read(botChatProvider).messages.single;
    await container.read(botChatProvider.notifier).answerQuestion(ask, '第一个');
    expect(api.lastAskRun, 'run-7');
    expect(api.lastContinueSession, 'b1#run-7');
  });

  test('cancelActiveRun forwards to the api', () async {
    final api = _FakeApi()
      ..sendResult = SendResult.admitted(
        const BotRun(runId: 'r9', status: 'running'),
      )
      ..pollAnswers.addAll([null, null, const BotReply(text: 'done')]);
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('任务');
    expect(container.read(botChatProvider).activeRunId, 'r9');
    await container.read(botChatProvider.notifier).cancelActiveRun();
    expect(api.cancelledRunId, 'r9');
  });

  test('journal patch updates ask/options flags in place', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 2,
        entries: [
          _msg(1, 'q1', 'assistant', '选哪个？'),
          const ConversationEntry(
            seq: 2,
            createdSeq: 2,
            botId: 'b1',
            id: 'q1',
            kind: 'message',
            data: {'patch': true, 'askResolved': true},
          ),
        ],
      );
    final container = _container(api);
    addTearDown(container.dispose);

    await _until(() => !container.read(botChatProvider).loadingHistory);
    final messages = container.read(botChatProvider).messages;
    expect(messages.single.id, 'q1');
    expect(messages.single.askResolved, isTrue);
    expect(messages.single.syncSeq, 1);
  });

  test('a second copy of an assistant line folds in by run id', () async {
    // The GUI publishes the same server line under its own bubble id and
    // request id — the run id is what says it is the same turn's answer.
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 2,
        entries: [
          _msg(1, 'm1', 'assistant', '答', withAt: false, runId: 'r7'),
          _msg(
            2,
            'm2',
            'assistant',
            '答',
            withAt: false,
            runId: 'r7',
            requestId: 'req-other',
            attachmentIds: ['shot-2'],
          ),
        ],
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);
    final messages = container.read(botChatProvider).messages;
    expect(messages.length, 1);
    expect(messages.single.id, 'm1');
    expect(messages.single.attachmentIds, ['shot-2']);
    expect(messages.single.runId, 'r7');
  });

  test('a run id does not collapse two different bubbles', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 2,
        entries: [
          ConversationEntry(
            seq: 1,
            createdSeq: 1,
            botId: 'b1',
            id: 'u1',
            kind: 'message',
            data: {'role': 'user', 'content': '问', 'runId': 'r1'},
          ),
          ConversationEntry(
            seq: 2,
            createdSeq: 2,
            botId: 'b1',
            id: 'a1',
            kind: 'message',
            data: {'role': 'assistant', 'content': '答', 'runId': 'r1'},
          ),
        ],
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);
    expect(container.read(botChatProvider).messages.map((m) => m.content), [
      '问',
      '答',
    ]);
  });

  // A poll-settled reply that the journal already showed (another client
  // or a Hub projection landed it first) must not appear twice — and must
  // not be re-projected back into the journal either.
  test('a poll reply already in the journal is not duplicated', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 2,
        entries: [
          ConversationEntry(
            seq: 1,
            createdSeq: 1,
            botId: 'b1',
            id: 'u1',
            kind: 'message',
            data: {
              'role': 'user',
              'content': '干活',
              'at': DateTime.now().toIso8601String(),
            },
          ),
          ConversationEntry(
            seq: 2,
            createdSeq: 2,
            botId: 'b1',
            id: 'a1',
            kind: 'message',
            data: {
              'role': 'assistant',
              'content': '跑完了',
              'at': DateTime.now().toIso8601String(),
            },
          ),
        ],
      )
      ..sendResult = SendResult.admitted(
        const BotRun(runId: 'r1', status: 'running'),
      )
      ..pollAnswers.addAll([const BotReply(text: '跑完了')]);
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('再来一次');
    await _until(
      () => container.read(botChatProvider).activeRunId == null,
      timeout: const Duration(seconds: 8),
    );

    final replies = container
        .read(botChatProvider)
        .messages
        .where((m) => m.role == 'assistant' && m.content == '跑完了')
        .toList();
    expect(replies, hasLength(1));
  });

  // The journal projection never carries media bytes, and the desktop saves
  // delivered files on its own disk (no attachment ids to refetch) — so when
  // the projection wins the race against the run poll, the reply's files and
  // images must be patched into the shown bubble instead of dropped with it.
  test('a poll reply with files patches the projected bubble', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 1,
        entries: [
          ConversationEntry(
            seq: 1,
            createdSeq: 1,
            botId: 'b1',
            id: 'a1',
            kind: 'message',
            data: {
              'role': 'assistant',
              'content': '文件做好了',
              'runId': 'r1',
              'at': DateTime.now().toIso8601String(),
            },
          ),
        ],
      )
      ..sendResult = SendResult.admitted(
        const BotRun(runId: 'r1', status: 'running'),
      )
      ..pollAnswers.addAll([
        const BotReply(
          text: '文件做好了',
          files: [
            BotReplyFile(name: '报告.pdf', mime: 'application/pdf', data: 'YWJj'),
          ],
        ),
      ]);
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('出个报告');
    await _until(
      () => container.read(botChatProvider).activeRunId == null,
      timeout: const Duration(seconds: 8),
    );

    final replies = container
        .read(botChatProvider)
        .messages
        .where((m) => m.role == 'assistant' && m.content == '文件做好了')
        .toList();
    expect(replies, hasLength(1), reason: 'no duplicate bubble');
    expect(replies.single.files.single.name, '报告.pdf');
    expect(replies.single.files.single.data, 'YWJj');
  });

  // The sync media restore may have staged one media list on the projected
  // bubble before the run poll lands the other one — the settle patch is
  // per-field: staging files must not wipe the restored images back off.
  test('settle patch merges per field over restored media', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 1,
        entries: [
          ConversationEntry(
            seq: 1,
            createdSeq: 1,
            botId: 'b1',
            id: 'a1',
            kind: 'message',
            data: {
              'role': 'assistant',
              'content': '文件做好了',
              'runId': 'r1',
              'at': DateTime.now().toIso8601String(),
            },
          ),
        ],
      )
      ..sendResult = SendResult.admitted(
        const BotRun(runId: 'r1', status: 'running'),
      )
      ..pollAnswers.addAll([
        // First poll: the sync restore's probe — images only.
        const BotReply(
          text: '文件做好了',
          images: [
            BotReplyImage(mime: 'image/png', data: 'aW1n'),
          ],
        ),
        // Second poll: this client's own run poll — files only.
        const BotReply(
          text: '文件做好了',
          files: [
            BotReplyFile(name: '报告.pdf', mime: 'application/pdf', data: 'YWJj'),
          ],
        ),
      ]);
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    // The restore probe fires first and stages the images.
    await _until(
      () => container
          .read(botChatProvider)
          .messages
          .any((m) => m.id == 'a1' && m.images.isNotEmpty),
    );

    await container.read(botChatProvider.notifier).send('出个报告');
    await _until(
      () => container.read(botChatProvider).activeRunId == null,
      timeout: const Duration(seconds: 8),
    );

    final bubble = container
        .read(botChatProvider)
        .messages
        .firstWhere((m) => m.id == 'a1');
    expect(bubble.images.single.data, 'aW1n', reason: 'restored images kept');
    expect(bubble.files.single.name, '报告.pdf', reason: 'files merged in');
  });

  // The echo of this client's own settled bubble comes back through the
  // long-poll with the bytes stripped. That echo must not overwrite the
  // media the run poll staged on the local bubble.
  test('our own projection echo keeps the settled media', () async {
    final api = _FakeApi()
      ..sendResult = SendResult.admitted(
        const BotRun(runId: 'r1', status: 'running'),
      )
      ..pollAnswers.addAll([
        const BotReply(
          text: '文件做好了',
          files: [
            BotReplyFile(name: '报告.pdf', mime: 'application/pdf', data: 'YWJj'),
          ],
        ),
      ]);
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('出个报告');
    await _until(
      () => container.read(botChatProvider).messages.any(
        (m) => m.role == 'assistant' && m.files.isNotEmpty,
      ),
      timeout: const Duration(seconds: 8),
    );
    final bubbleId = container
        .read(botChatProvider)
        .messages
        .lastWhere((m) => m.role == 'assistant')
        .id;

    // Next sync tick returns the echo of our own projection line.
    api.page = ConversationPage(
      head: 1,
      entries: [
        ConversationEntry(
          seq: 1,
          createdSeq: 1,
          botId: 'b1',
          id: bubbleId,
          kind: 'message',
          data: {
            'role': 'assistant',
            'content': '文件做好了',
            'runId': 'r1',
            'at': DateTime.now().toIso8601String(),
          },
        ),
      ],
    );
    await _until(
      () => container
          .read(botChatProvider)
          .messages
          .any((m) => m.id == bubbleId && m.syncSeq > 0),
      timeout: const Duration(seconds: 8),
    );

    final echo = container
        .read(botChatProvider)
        .messages
        .firstWhere((m) => m.id == bubbleId);
    expect(echo.syncSeq, 1, reason: 'the echo merged');
    expect(echo.files.single.name, '报告.pdf', reason: 'media survives');
  });

  // A malformed journal entry (non-string fields, numeric seq) must not
  // throw inside the merge — one bad line would otherwise poison every
  // later sync tick on the same page and stall the transcript forever.
  test('a malformed journal entry does not stall the merge', () async {
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 3,
        entries: [
          const ConversationEntry(
            seq: 1,
            createdSeq: 1,
            botId: 'b1',
            id: 'bad',
            kind: 'message',
            data: {
              'role': 42,
              'content': {'x': 1},
              'requestId': 7,
              'runId': true,
              'options': 'not-a-list',
              'images': 'not-a-list',
            },
          ),
          _msg(2, 'good', 'assistant', '正常回复', withAt: false),
        ],
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);
    final messages = container.read(botChatProvider).messages;
    // The malformed line is skipped by the role guard; the valid one lands.
    expect(messages.single.id, 'good');
    expect(messages.single.content, '正常回复');
  });

  test('malformed entry fields parse defensively in the model layer', () async {
    final entry = ConversationEntry.fromJson({
      'seq': '12',
      'created_seq': 5,
      'bot_id': 'b1',
      'id': 99,
      'data': 'not-a-map',
      'at': 12345,
    });
    expect(entry.seq, 12);
    expect(entry.createdSeq, 5);
    expect(entry.data, isEmpty);

    final message = ChatMessage.fromSyncData('x', {
      'role': 'assistant',
      'content': 'hi',
      'requestId': 7,
      'runId': 'r1',
      'options': 'oops',
      'images': [
        {'mime': 'image/png', 'data': 'aW1n', 'attachment_id': 5},
      ],
    });
    expect(message.runId, 'r1');
    expect(message.requestId, 'r1'); // empty requestId falls back to runId
    expect(message.options, isEmpty);
    expect(message.images.single.data, 'aW1n');
    expect(message.images.single.attachmentId, '');
  });

  test('backgrounding pauses the journal long-poll until resumed', () async {
    final api = _FakeApi()..page = const ConversationPage(head: 0);
    final container = _container(api);
    addTearDown(container.dispose);

    await _until(() => !container.read(botChatProvider).loadingHistory);
    await _until(() => api.conversationCalls >= 2); // one long-poll round

    container.read(botChatProvider.notifier).setForeground(false);
    final paused = api.conversationCalls;
    await Future<void>.delayed(const Duration(milliseconds: 700));
    expect(api.conversationCalls, paused);

    container.read(botChatProvider.notifier).setForeground(true);
    await _until(() => api.conversationCalls > paused);
  });

  test('backgrounding pauses the run poll and resume re-attaches', () async {
    final api = _FakeApi()
      ..sendResult = SendResult.admitted(
        const BotRun(runId: 'r1', status: 'running'),
      )
      ..pollAnswers.addAll([null, null, null, const BotReply(text: '跑完了')]);
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('干活');
    expect(container.read(botChatProvider).activeRunId, 'r1');
    await _until(() => api.pollCalls >= 1, timeout: const Duration(seconds: 4));

    container.read(botChatProvider.notifier).setForeground(false);
    final paused = api.pollCalls;
    await Future<void>.delayed(const Duration(milliseconds: 2200));
    expect(api.pollCalls, paused); // no ticks while pocketed
    expect(container.read(botChatProvider).activeRunId, 'r1');

    container.read(botChatProvider.notifier).setForeground(true);
    await _until(
      () => container.read(botChatProvider).activeRunId == null,
      timeout: const Duration(seconds: 8),
    );
    expect(container.read(botChatProvider).messages.last.content, '跑完了');
  });

  // M13：run 轮询降频。Hub 还在报状态 = 这一轮还在产出 → 少问一次；
  // 没动静 = 可能正在写答案 → 照旧快问。短轮次全程一点不变。
  test('a run that keeps reporting progress backs the poll off', () async {
    BotChatController.debugPollBackoff = () => BotPollBackoff(
          fast: const Duration(milliseconds: 100),
          slow: const Duration(milliseconds: 800),
          slower: const Duration(milliseconds: 1200),
          busyAfter: const Duration(milliseconds: 500),
          slowerAfter: const Duration(seconds: 30),
        );
    addTearDown(() => BotChatController.debugPollBackoff = null);
    final api = _FakeApi()
      ..sendResult = SendResult.admitted(
        const BotRun(runId: 'r1', status: 'running'),
      )
      ..pollAnswers.addAll(List<BotReply?>.filled(60, null))
      ..runSignal = (i) => 'step-$i';
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('干活');
    await _until(
      () => api.pollCalls >= 8,
      timeout: const Duration(seconds: 12),
    );
    final gaps = _pollGaps(api);
    // 头几轮还是快档：短轮次跟手不变。
    expect(gaps[0], lessThan(400));
    expect(gaps[1], lessThan(400));
    // 跑过 busyAfter 之后降频。
    expect(gaps.last, greaterThan(400));
  });

  test('a quiet run keeps the fast poll — the answer can land any time', () async {
    BotChatController.debugPollBackoff = () => BotPollBackoff(
          fast: const Duration(milliseconds: 100),
          slow: const Duration(milliseconds: 800),
          slower: const Duration(milliseconds: 1200),
          busyAfter: const Duration(milliseconds: 500),
          slowerAfter: const Duration(seconds: 30),
        );
    addTearDown(() => BotChatController.debugPollBackoff = null);
    final api = _FakeApi()
      ..sendResult = SendResult.admitted(
        const BotRun(runId: 'r1', status: 'running'),
      )
      ..pollAnswers.addAll(List<BotReply?>.filled(60, null))
      ..runSignal = (i) => 'same';
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(() => !container.read(botChatProvider).loadingHistory);

    await container.read(botChatProvider.notifier).send('干活');
    await _until(
      () => api.pollCalls >= 8,
      timeout: const Duration(seconds: 12),
    );
    for (final gap in _pollGaps(api)) {
      expect(gap, lessThan(400));
    }
  });

  // A desktop turn records the files it saved as paths on its own disk
  // (`local_file_paths`) and no bytes. A phone used to show the sentence
  // "the PDF is attached" with no file at all. The path is now the fetch key.
  test('a synced reply showing desktop file paths loads those files', () async {
    const path = '/home/desktop/work/bot/5day.pdf';
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 1,
        entries: [
          ConversationEntry(
            seq: 1,
            createdSeq: 1,
            botId: 'b1',
            id: 'a1',
            kind: 'message',
            data: {
              'role': 'assistant',
              'content': 'PDF 已附在这条消息里',
              'runId': 'r1',
              'localFilePaths': [path],
              'at': DateTime.now().toIso8601String(),
            },
          ),
        ],
      )
      ..desktopFiles[path] = const BotReplyFile(
        name: '成都近5日天气预报报告.pdf',
        mime: 'application/pdf',
        data: 'YWJj',
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(
      () => container.read(botChatProvider).messages.any(
        (m) => m.files.isNotEmpty,
      ),
    );
    final bubble = container.read(botChatProvider).messages.single;
    expect(bubble.files.single.name, '成都近5日天气预报报告.pdf');
    expect(bubble.files.single.data, 'YWJj');
    expect(api.desktopFileAsks, [path]);
    // The old run-media probe must not also fire: this run staged nothing.
    expect(api.pollCalls, 0);
  });

  test('a desktop file that cannot be read keeps the text and retries on demand', () async {
    const path = '/home/desktop/work/bot/report.pdf';
    final api = _FakeApi()
      ..page = ConversationPage(
        head: 1,
        entries: [
          ConversationEntry(
            seq: 1,
            createdSeq: 1,
            botId: 'b1',
            id: 'a1',
            kind: 'message',
            data: {
              'role': 'assistant',
              'content': 'PDF 已附在这条消息里',
              'localFilePaths': [path],
              'at': DateTime.now().toIso8601String(),
            },
          ),
        ],
      );
    final container = _container(api);
    addTearDown(container.dispose);
    await _until(
      () => !container.read(botChatProvider).loadingHistory,
    );
    await _until(() => api.desktopFileAsks.isNotEmpty);
    await Future<void>.delayed(const Duration(milliseconds: 50));
    var bubble = container.read(botChatProvider).messages.single;
    expect(bubble.files, isEmpty);
    expect(bubble.content, 'PDF 已附在这条消息里');
    expect(bubble.localFilePaths, [path], reason: 'the path stays for retry');

    api.desktopFiles[path] = const BotReplyFile(
      name: 'report.pdf',
      mime: 'application/pdf',
      data: 'YWJj',
    );
    await container.read(botChatProvider.notifier).fetchLocalFiles('a1');
    bubble = container.read(botChatProvider).messages.single;
    expect(bubble.files.single.name, 'report.pdf');
  });
}
