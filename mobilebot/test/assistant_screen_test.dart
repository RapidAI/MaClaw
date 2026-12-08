import 'dart:async';
import 'dart:convert';

import 'package:audioplayers_platform_interface/audioplayers_platform_interface.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/account_store.dart';
import 'package:mobilebot/core/api_client.dart';
import 'package:mobilebot/core/mobile_realtime.dart';
import 'package:mobilebot/features/assistant/assistant_api.dart';
import 'package:mobilebot/features/assistant/assistant_screen.dart';
import 'package:mobilebot/features/assistant/assistant_sse.dart';
import 'package:mobilebot/features/assistant/session_store.dart';
import 'package:mobilebot/features/bots/bot_models.dart';
import 'package:mobilebot/features/bots/bots_controller.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:path_provider_platform_interface/path_provider_platform_interface.dart';

import 'l10n_test_helper.dart';
import 'voice_engine_isolate_test.dart'
    show FakePlayers, FakeGlobal, FakePathProvider;

/// Replays a canned turn instead of talking to a Hub.
class _FakeTurnSource implements AssistantTurnSource {
  _FakeTurnSource(
    this.events, {
    this.failure,
    this.allowJobs = false,
    this.gate,
    this.hold,
    this.lateEvents = const [],
    this.jobProgress = const [],
    this.stayOpen = false,
  });

  final List<AssistantEvent> events;

  /// Thrown instead of the stream when set.
  final Object? failure;

  /// Whether the fake hands out background jobs.
  ///
  /// The fallback of a broken stream needs a job that fails, so the fake
  /// refuses them unless a test asks for them.
  final bool allowJobs;

  /// Holds the stream open, so a test can ask a second question while the
  /// first turn still runs.
  final Completer<void>? gate;

  /// Holds the stream open after the events were replayed, so a test can
  /// look at a turn that is still running.
  final Completer<void>? hold;

  /// The events that are delivered after the hold is released.
  ///
  /// A turn that moved to the background gets its answer this way: the
  /// card is already on screen when the answer arrives.
  final List<AssistantEvent> lateEvents;

  /// Whether the stream stays open after the last event.
  ///
  /// A turn that is still running keeps its card on the page, and the
  /// page under the reader does not change size while it runs.
  final bool stayOpen;

  /// The thinking trace the Hub reports for a running job.
  final List<String> jobProgress;

  int streamCalls = 0;
  int jobCalls = 0;

  /// The streams that were cancelled.
  ///
  /// The screen cancels the subscription when the person stops the turn.
  int cancelledStreams = 0;

  /// The background jobs the fake handed out.
  final List<AgentJob> jobs = [];

  /// The jobs that were stopped.
  final List<String> cancelled = [];

  /// Whether the Hub has lost the jobs: the status poll answers nothing.
  bool loseJobs = false;

  /// The answer the job hands out once it is ready.
  ///
  /// Empty keeps the job running: the card then waits for the Hub.
  String readyAnswer = '';

  /// How often the status endpoint was asked.
  int getJobCalls = 0;

  /// The session each turn was sent into.
  final List<String> sessionIds = [];

  /// The question of each turn, as it went to the Hub.
  final List<String> queries = [];

  /// The bot each turn was addressed to, empty for the assistant itself.
  final List<String> botIds = [];

  @override
  Stream<AssistantEvent> streamAnswer({
    required String query,
    List<Map<String, String>> messages = const [],
    String documentId = '',
    String sessionId = '',
    String botId = '',
    String clientMessageId = '',
  }) {
    streamCalls++;
    sessionIds.add(sessionId);
    queries.add(query);
    botIds.add(botId);
    // A controller, not an async* generator: the screen cancels the
    // subscription when the person stops the turn, and a generator cannot
    // be interrupted while it waits.
    final controller = StreamController<AssistantEvent>();
    var stopped = false;
    controller.onListen = () {
      unawaited(_replay(controller, () => stopped));
    };
    controller.onCancel = () {
      stopped = true;
      cancelledStreams++;
      unawaited(controller.close());
    };
    return controller.stream;
  }

  /// Replays the canned turn.
  Future<void> _replay(
    StreamController<AssistantEvent> controller,
    bool Function() stopped,
  ) async {
    if (gate != null) await gate!.future;
    if (stopped()) return;
    for (final event in events) {
      if (stopped()) return;
      controller.add(event);
      await Future<void>.delayed(Duration.zero);
    }
    if (stopped()) return;
    if (hold != null) await hold!.future;
    if (stopped()) return;
    for (final event in lateEvents) {
      if (stopped()) return;
      controller.add(event);
      await Future<void>.delayed(Duration.zero);
    }
    if (stopped()) return;
    if (failure != null) controller.addError(failure!);
    if (!stayOpen && !controller.isClosed) await controller.close();
  }

  @override
  Future<AgentJob> createJob({
    required String query,
    List<Map<String, String>> messages = const [],
    String documentId = '',
    String sessionId = '',
    String botId = '',
    String clientMessageId = '',
  }) async {
    jobCalls++;
    queries.add(query);
    botIds.add(botId);
    if (!allowJobs) throw StateError('no job in this test');
    final job = AgentJob(
      jobId: 'job${jobs.length + 1}',
      status: 'queued',
      message: 'queued',
    );
    jobs.add(job);
    return job;
  }

  @override
  Future<AgentJob> getJob(String jobId) async {
    if (!allowJobs) throw StateError('no job in this test');
    if (loseJobs) throw StateError('the job is gone');
    getJobCalls++;
    // A job that is ready hands out its answer.
    if (readyAnswer.isNotEmpty) {
      return AgentJob(
        jobId: jobId,
        status: 'ready',
        message: 'ready',
        answer: readyAnswer,
      );
    }
    // The fake job keeps running until it is stopped.
    //
    // It is built through the real parser, so a Hub that reports a trace
    // really travels the wire path the phone uses — and the phone can be
    // seen to ignore it.
    return AgentJob.fromJson({
      'job_id': jobId,
      'status': 'running',
      'message': 'running',
      'thinking': jobProgress,
    });
  }

  @override
  Future<void> cancelJob(String jobId) async {
    if (!allowJobs) throw StateError('no job in this test');
    cancelled.add(jobId);
  }
}

/// The Hub's push channel, without a Hub behind it.
///
/// The Hub writes one JSON object per message; the fake writes what the
/// test says the Hub said.
class _FakeRealtimeConnector {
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

/// The persons own bots, without a Hub behind them.
class _FakeBotsController extends BotsController {
  _FakeBotsController(this.bots);

  final List<Bot> bots;

  @override
  BotsState build() => BotsState(bots: bots);
}

/// A session list that answers from memory instead of a Hub.
class _FakeSessionSource implements AssistantSessionSource {
  _FakeSessionSource({List<AssistantSession>? sessions})
      : sessions = sessions ?? [_mainSession()];

  static AssistantSession _mainSession() => AssistantSession(
        id: 'main',
        title: '主会话',
        isMain: true,
        pinned: false,
        messageCount: 0,
        activeTasks: 0,
        updatedAt: DateTime.fromMillisecondsSinceEpoch(0),
      );

  List<AssistantSession> sessions;

  /// The stored turns per session id.
  final Map<String, List<SessionMessage>> stored = {};

  /// How many sessions were created through the API.
  int created = 0;

  @override
  Future<SessionList> listSessions() async =>
      SessionList(sessions: sessions, activeSessionId: 'main');

  @override
  Future<AssistantSession> createSession({String title = ''}) async {
    created++;
    final session = AssistantSession(
      id: 's$created',
      title: title.isEmpty ? '新对话' : title,
      isMain: false,
      pinned: false,
      messageCount: 0,
      activeTasks: 0,
      updatedAt: DateTime.fromMillisecondsSinceEpoch(0),
    );
    sessions = [...sessions, session];
    return session;
  }

  @override
  Future<AssistantSession> updateSession(
    String id, {
    String? title,
    bool? pinned,
  }) async {
    final index = sessions.indexWhere((s) => s.id == id);
    if (index < 0) throw StateError('no such session');
    final old = sessions[index];
    final next = AssistantSession(
      id: old.id,
      title: title ?? old.title,
      isMain: old.isMain,
      pinned: pinned ?? old.pinned,
      messageCount: old.messageCount,
      activeTasks: old.activeTasks,
      updatedAt: old.updatedAt,
    );
    sessions = [...sessions]..[index] = next;
    return next;
  }

  @override
  Future<void> deleteSession(String id) async {
    sessions = sessions.where((s) => s.id != id).toList();
  }

  @override
  Future<SessionMessagePage> listMessages(
    String sessionId, {
    int limit = 50,
    DateTime? before,
  }) async =>
      SessionMessagePage(messages: stored[sessionId] ?? const []);

  @override
  Future<List<SessionTask>> listTasks(String sessionId) async => const [];
}

/// A fake `flutter_tts` channel: records what the plugin would speak.
///
/// The host test runner has no voice, so the readback needs the platform
/// channel to answer before the page can be checked.
class _FakeTts {
  _FakeTts() {
    messenger.setMockMethodCallHandler(channel, (call) async {
      if (call.method == 'speak') {
        spoken.add(call.arguments is String ? call.arguments as String : '');
      }
      return 1;
    });
  }

  static const channel = MethodChannel('flutter_tts');
  static TestDefaultBinaryMessenger get messenger =>
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;

  /// What the page asked the platform to say.
  final List<String> spoken = [];

  void dispose() => messenger.setMockMethodCallHandler(channel, null);
}

/// A clock the talk gesture reads, so a held press can be simulated
/// without waiting for real seconds to pass.
class _TalkClock {
  DateTime _now = DateTime(2026, 1, 1);

  DateTime now() => _now;

  void advance(Duration by) => _now = _now.add(by);
}

/// The assistant turn, end to end on the screen.
///
/// The answer used to arrive in one piece, after a job finished. Now it
/// streams: the first word shows up while the rest is still being written,
/// the tool steps and the sources arrive on the same stream, and the source
/// block says where the answer came from.
void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() {
    SharedPreferences.setMockInitialValues({});
    // The talk flow opens and closes a speech session: the host test
    // runner has no plugin, so the channel answers on its own. The answers
    // are per method: a blanket "true" makes the plugin believe it may
    // initialize, and it then keeps a two second "no final result"
    // watchdog that no test can drain. It also makes `locales()` answer a
    // bool, which the plugin cannot read, so the system recognizer never
    // comes up at all.
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(
          const MethodChannel('plugin.csdcorp.com/speech_to_text'),
          (call) async {
            switch (call.method) {
              case 'initialize':
                return true;
              case 'has_permission':
                return true;
              case 'locales':
                return <dynamic>['zh_CN:中文', 'en_US:English'];
              case 'listen':
                return true;
              default:
                return null;
            }
          },
        );
    PathProviderPlatform.instance = FakePathProvider();
    AudioplayersPlatformInterface.instance = FakePlayers();
    GlobalAudioplayersPlatformInterface.instance = FakeGlobal();
  });

  Future<void> pumpAssistant(
    WidgetTester tester,
    _FakeTurnSource source, {
    _FakeSessionSource? sessions,
    bool voice = false,
    bool voiceOutput = false,
    List<Bot> bots = const [],
    MobileRealtimeClient? realtime,
  }) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          assistantTurnProvider.overrideWithValue(source),
          if (sessions != null)
            assistantSessionSourceProvider.overrideWithValue(sessions),
          if (realtime != null)
            mobileRealtimeProvider.overrideWithValue(realtime),
          botsProvider.overrideWith(() => _FakeBotsController(bots)),
        ],
        child: l10nApp(
          child: AssistantScreen(
            voiceInputSupported: voice,
            voiceOutputSupported: voiceOutput ? true : null,
          ),
        ),
      ),
    );
    await tester.pump();
  }

  /// Lets the timers the platform and the toast keep run out.
  ///
  /// speech_to_text arms a two second "no final result" watchdog every time
  /// it is stopped, and a toast keeps its own dismiss timer. Both live in
  /// the test clock, and the binding fails a test that leaves one pending.
  Future<void> drainTimers(WidgetTester tester) async {
    await tester.pumpAndSettle(const Duration(seconds: 5));
  }

  Future<void> ask(WidgetTester tester, String question) async {
    await tester.enterText(find.byType(TextField), question);
    await tester.tap(find.byIcon(Icons.arrow_upward_rounded));
    for (var i = 0; i < 8; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }
  }

  testWidgets('the answer streams in and the sources show up', (tester) async {
    final source = _FakeTurnSource([
      const AssistantMeta(
        citations: [
          SearchSource(
            title: '天气实况',
            url: 'https://news.example.com/a',
            snippet: '上海今天 32 度',
          ),
        ],
        tools: ['web_search', 'web_fetch'],
        agent: true,
      ),
      const AssistantToolCall(name: 'web_search', id: 'web_search'),
      const AssistantDelta('上海今天'),
      const AssistantDelta(' 32 度'),
      const AssistantDone(
        answer: '上海今天 32 度',
        citations: [
          SearchSource(
            title: '天气实况',
            url: 'https://news.example.com/a',
            snippet: '上海今天 32 度',
          ),
        ],
        steps: [],
      ),
    ]);

    await pumpAssistant(tester, source);
    await ask(tester, '上海天气');

    expect(source.streamCalls, 1);
    // The answer body.
    expect(find.textContaining('32 度'), findsWidgets);
    // The source block starts folded: the count line is there, the rows
    // are one tap away.
    expect(find.textContaining('来源'), findsOneWidget);
    expect(find.text('天气实况'), findsNothing);
    await tester.tap(find.textContaining('来源'));
    await tester.pump();
    expect(find.text('天气实况'), findsOneWidget);
    // The tool process is not on the page at all: the person asked for
    // the answer, not for a log of how it was produced.
    expect(find.text('思考过程'), findsNothing);
    expect(find.text('调用 web_search'), findsNothing);
  });

  testWidgets('an answer without sources says it did not go online', (
    tester,
  ) async {
    final source = _FakeTurnSource([
      const AssistantDelta('这是模型知识。'),
      const AssistantDone(answer: '这是模型知识。', citations: [], steps: []),
    ]);

    await pumpAssistant(tester, source);
    await ask(tester, '解释一个概念');

    expect(find.text('未联网，仅基于模型知识'), findsOneWidget);
  });

  testWidgets('a stream that breaks after some text keeps the text', (
    tester,
  ) async {
    final source = _FakeTurnSource([
      const AssistantDelta('开头'),
    ], failure: StateError('stream broke'));

    await pumpAssistant(tester, source);
    await ask(tester, '一半的问题');

    // Text arrived, so the job fallback must not take over the turn.
    expect(source.jobCalls, 0);
    expect(find.textContaining('开头'), findsWidgets);
  });

  testWidgets('a stream that breaks after the tool steps does not ask twice', (
    tester,
  ) async {
    final source = _FakeTurnSource([
      const AssistantToolCall(name: 'web_search', id: 'web_search'),
    ], failure: StateError('stream broke'));

    await pumpAssistant(tester, source);
    await ask(tester, '一半的问题');

    // The Hub already started the turn, so the job fallback must not ask
    // the same question a second time.
    expect(source.jobCalls, 0);
    // The step the Hub reported is not on the page.
    expect(find.text('调用 web_search'), findsNothing);
  });

  testWidgets('a stream that breaks before any text falls back to the job', (
    tester,
  ) async {
    final source = _FakeTurnSource(const [], failure: StateError('no stream'));

    await pumpAssistant(tester, source);
    await ask(tester, '没有回答');

    expect(source.jobCalls, 1);
  });

  testWidgets('a question addressed to a bot goes to that bot', (
    tester,
  ) async {
    final source = _FakeTurnSource([
      const AssistantDelta('明天多云，18 到 26 度。'),
      const AssistantDone(
        answer: '明天多云，18 到 26 度。',
        citations: [],
        steps: [],
      ),
    ]);

    await pumpAssistant(
      tester,
      source,
      bots: const [Bot(id: 'bot-zhang', name: '张三')],
    );
    await ask(tester, '让张三 帮我查一下明天天气');

    // The bot id travels with the question, and the bot reads the
    // question without the address.
    expect(source.botIds, ['bot-zhang']);
    expect(source.queries, ['帮我查一下明天天气']);
    // The bubble names the bot that answers.
    expect(find.text('张三'), findsOneWidget);
    expect(find.text('帮我查一下明天天气'), findsOneWidget);
  });

  testWidgets('a question without an address goes to the assistant', (
    tester,
  ) async {
    final source = _FakeTurnSource([
      const AssistantDone(answer: '答案', citations: [], steps: []),
    ]);

    await pumpAssistant(
      tester,
      source,
      bots: const [Bot(id: 'bot-zhang', name: '张三')],
    );
    await ask(tester, '帮我查一下明天天气');

    expect(source.botIds, ['']);
    expect(source.queries, ['帮我查一下明天天气']);
    expect(find.text('张三'), findsNothing);
  });

  testWidgets('a retry keeps the bot the question was addressed to', (
    tester,
  ) async {
    final source = _FakeTurnSource(const [], failure: StateError('no stream'));

    await pumpAssistant(
      tester,
      source,
      bots: const [Bot(id: 'bot-zhang', name: '张三')],
    );
    await ask(tester, '让张三 帮我查一下明天天气');

    // The turn failed (this test has no job to fall back to).
    expect(find.text('重试'), findsOneWidget);
    await tester.tap(find.text('重试'));
    for (var i = 0; i < 8; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }

    // The retry still goes to the bot: the address is gone from the
    // bubble text, so the target has to live on the turn.
    expect(source.streamCalls, 2);
    expect(source.botIds, isNotEmpty);
    expect(
      source.botIds.every((id) => id == 'bot-zhang'),
      isTrue,
      reason: 'a retry must not fall back to the assistant',
    );
    expect(
      source.queries.every((q) => q == '帮我查一下明天天气'),
      isTrue,
      reason: 'the bot reads the question without the address',
    );
  });

  testWidgets('the turn lands in the session in view', (tester) async {
    final source = _FakeTurnSource([
      const AssistantDelta('答案'),
      const AssistantDone(answer: '答案', citations: [], steps: []),
    ]);
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '问题');

    expect(source.sessionIds, ['main']);
  });

  testWidgets('the stored history of the session is shown', (tester) async {
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource();
    sessions.stored['main'] = [
      SessionMessage(
        id: 'm1',
        sessionId: 'main',
        role: 'user',
        text: '上次问的问题',
        sources: const [],
        createdAt: DateTime.fromMillisecondsSinceEpoch(1000),
      ),
      SessionMessage(
        id: 'm2',
        sessionId: 'main',
        role: 'assistant',
        text: '上次的回答',
        sources: const [],
        createdAt: DateTime.fromMillisecondsSinceEpoch(2000),
      ),
    ];

    await pumpAssistant(tester, source, sessions: sessions);
    await tester.pump();
    await tester.pumpAndSettle();

    expect(find.textContaining('上次问的问题'), findsOneWidget);
    expect(find.textContaining('上次的回答'), findsOneWidget);
  });

  testWidgets('the new-chat button asks the Hub for a new session', (
    tester,
  ) async {
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await tester.pump();
    await tester.tap(find.byIcon(Icons.add_comment_outlined));
    await tester.pump();
    await tester.pumpAndSettle();

    expect(sessions.created, 1);
    expect(sessions.sessions.length, 2);
  });

  testWidgets('without a Hub the new-chat button still starts fresh', (
    tester,
  ) async {
    final source = _FakeTurnSource(const []);

    await pumpAssistant(tester, source);
    await ask(tester, '旧问题');
    expect(find.textContaining('旧问题'), findsWidgets);

    await tester.tap(find.byIcon(Icons.add_comment_outlined));
    await tester.pump();
    await tester.pumpAndSettle();

    expect(find.textContaining('旧问题'), findsNothing);
  });

  testWidgets('the drawer switches to another session and shows its history', (
    tester,
  ) async {
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource(sessions: [
      AssistantSession(
        id: 'main',
        title: '主会话',
        isMain: true,
        pinned: false,
        messageCount: 0,
        activeTasks: 0,
        updatedAt: DateTime.fromMillisecondsSinceEpoch(0),
      ),
      AssistantSession(
        id: 's1',
        title: '天气问答',
        isMain: false,
        pinned: false,
        messageCount: 1,
        activeTasks: 0,
        updatedAt: DateTime.fromMillisecondsSinceEpoch(1000),
      ),
    ]);
    sessions.stored['s1'] = [
      SessionMessage(
        id: 'm1',
        sessionId: 's1',
        role: 'user',
        text: '另一个会话的问题',
        sources: const [],
        createdAt: DateTime.fromMillisecondsSinceEpoch(1000),
      ),
    ];

    await pumpAssistant(tester, source, sessions: sessions);
    await tester.pumpAndSettle();

    await tester.tap(find.byIcon(Icons.menu));
    await tester.pumpAndSettle();
    expect(find.text('天气问答'), findsOneWidget);

    await tester.tap(find.text('天气问答'));
    await tester.pumpAndSettle();

    expect(find.textContaining('另一个会话的问题'), findsOneWidget);
  });

  // ---- 对讲：按住说话，松手即发送；上滑取消 ----

  testWidgets('holding the mic and releasing sends the words', (
    tester,
  ) async {
    final source = _FakeTurnSource([
      const AssistantDelta('好的'),
      const AssistantDone(answer: '好的', citations: [], steps: []),
    ]);
    final sessions = _FakeSessionSource();
    final clock = _TalkClock();
    AssistantScreen.debugTalkClock = clock.now;
    addTearDown(() {
      AssistantScreen.debugTalkClock = DateTime.now;
      AssistantScreen.debugVoiceSession = null;
    });

    await pumpAssistant(tester, source, sessions: sessions, voice: true);
    await tester.pumpAndSettle();

    final mic = find.byIcon(Icons.mic_none);
    expect(mic, findsOneWidget);
    final gesture = await tester.startGesture(tester.getCenter(mic));
    await tester.pump();
    await tester.pump();

    // The platform recognizer is not here: the words come from the
    // controller's own seam.
    AssistantScreen.debugVoiceSession!.debugSystemResult(
      '今天天气怎么样',
      finalResult: true,
    );
    await tester.pump();

    clock.advance(const Duration(milliseconds: 600));
    await gesture.up();
    await tester.pump();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 50));

    expect(source.streamCalls, 1);
    expect(find.textContaining('今天天气怎么样'), findsWidgets);

    await drainTimers(tester);
  });

  testWidgets('a voice turn reads the answer whole and keeps the rest', (
    tester,
  ) async {
    final tts = _FakeTts();
    addTearDown(tts.dispose);
    final long = List.generate(200, (i) => '第${i + 1}条结论已经确认。').join();
    final source = _FakeTurnSource([
      AssistantDelta(long),
      const AssistantDone(answer: '', citations: [], steps: []),
    ]);
    final sessions = _FakeSessionSource();
    final clock = _TalkClock();
    AssistantScreen.debugTalkClock = clock.now;
    addTearDown(() {
      AssistantScreen.debugTalkClock = DateTime.now;
      AssistantScreen.debugVoiceSession = null;
    });

    await pumpAssistant(
      tester,
      source,
      sessions: sessions,
      voice: true,
      voiceOutput: true,
    );
    await tester.pumpAndSettle();

    final mic = tester.getCenter(find.byIcon(Icons.mic_none));
    final gesture = await tester.startGesture(mic);
    await tester.pump();
    await tester.pump();
    AssistantScreen.debugVoiceSession!.debugSystemResult(
      '今天天气怎么样',
      finalResult: true,
    );
    await tester.pump();
    clock.advance(const Duration(milliseconds: 600));
    await gesture.up();
    for (var i = 0; i < 8; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }

    expect(source.streamCalls, 1);
    // The answer is heard, not read: it is read out whole, not summarized.
    expect(tts.spoken, isNotEmpty);
    final spoken = tts.spoken.join();
    expect(spoken, isNot(contains('以上是要点')));
    expect(spoken, contains('要我继续念吗？'));
    // What did not fit waits for the next "keep reading".
    expect(spoken.length, lessThan(long.length));

    // "继续" reads the rest instead of asking the agent again.
    final second = await tester.startGesture(mic);
    await tester.pump();
    await tester.pump();
    AssistantScreen.debugVoiceSession!.debugSystemResult(
      '继续',
      finalResult: true,
    );
    await tester.pump();
    clock.advance(const Duration(milliseconds: 600));
    await second.up();
    for (var i = 0; i < 8; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }

    // The agent was not asked again — the rest was read out.
    expect(source.streamCalls, 1);
    expect(tts.spoken.length, 2);
    expect(tts.spoken.last, contains('第200条结论已经确认。'));

    await drainTimers(tester);
  });

  testWidgets('a quick tap drops the words into the composer', (
    tester,
  ) async {
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource();
    final clock = _TalkClock();
    AssistantScreen.debugTalkClock = clock.now;
    addTearDown(() {
      AssistantScreen.debugTalkClock = DateTime.now;
      AssistantScreen.debugVoiceSession = null;
    });

    await pumpAssistant(tester, source, sessions: sessions, voice: true);
    await tester.pumpAndSettle();

    final mic = find.byIcon(Icons.mic_none);
    final gesture = await tester.startGesture(tester.getCenter(mic));
    await tester.pump();
    await tester.pump();

    AssistantScreen.debugVoiceSession!.debugSystemResult(
      '帮我查一下',
      finalResult: true,
    );
    await tester.pump();

    await gesture.up();
    await tester.pump();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 50));

    // A tap is not a turn: the words wait in the composer.
    expect(source.streamCalls, 0);
    expect(find.text('帮我查一下'), findsOneWidget);
    // A quick tap must not flash the talk ball either.
    expect(find.byKey(const ValueKey('voice-orb')), findsNothing);

    await drainTimers(tester);
  });

  testWidgets('sliding up cancels the turn', (tester) async {
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource();
    final clock = _TalkClock();
    AssistantScreen.debugTalkClock = clock.now;
    addTearDown(() {
      AssistantScreen.debugTalkClock = DateTime.now;
      AssistantScreen.debugVoiceSession = null;
    });

    await pumpAssistant(tester, source, sessions: sessions, voice: true);
    await tester.pumpAndSettle();

    final mic = find.byIcon(Icons.mic_none);
    final gesture = await tester.startGesture(tester.getCenter(mic));
    await tester.pump();
    await tester.pump();

    AssistantScreen.debugVoiceSession!.debugSystemResult(
      '这句不要了',
      finalResult: true,
    );
    await tester.pump();

    await gesture.moveBy(const Offset(0, -90));
    await tester.pump();
    clock.advance(const Duration(milliseconds: 600));
    await gesture.up();
    await tester.pump();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 50));

    expect(source.streamCalls, 0);
    expect(find.text('已取消这一轮'), findsOneWidget);

    await drainTimers(tester);
  });

  testWidgets('a held press raises the talk ball above the composer', (
    tester,
  ) async {
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource();
    final clock = _TalkClock();
    AssistantScreen.debugTalkClock = clock.now;
    addTearDown(() {
      AssistantScreen.debugTalkClock = DateTime.now;
      AssistantScreen.debugVoiceSession = null;
    });

    await pumpAssistant(tester, source, sessions: sessions, voice: true);
    await tester.pumpAndSettle();

    // The mic button, found by its tooltip: the icon changes while the
    // person talks, the tooltip does not.
    final mic = find.byWidgetPredicate(
      (w) => w is Tooltip && w.message == '按住说话',
    );
    expect(mic, findsOneWidget);
    final micTopBefore = tester.getTopLeft(mic).dy;

    final gesture = await tester.startGesture(tester.getCenter(mic));
    await tester.pump();

    // A touch is not a hold yet: the ball must not flash.
    expect(find.byKey(const ValueKey('voice-orb')), findsNothing);

    // The press becomes a hold: the ball comes up and says what releasing
    // will do.
    await tester.pump(const Duration(milliseconds: 400));
    expect(find.byKey(const ValueKey('voice-orb')), findsOneWidget);
    final hint = tester.widget<Text>(
      find.byKey(const ValueKey('voice-orb-hint')),
    );
    expect(hint.data, '松开发送');

    // The ball takes the transcript's room, not the composer's: the
    // button under the finger stays exactly where it was.
    final orbBottom = tester
        .getBottomLeft(find.byKey(const ValueKey('voice-orb')))
        .dy;
    expect(orbBottom, lessThan(micTopBefore));
    expect(tester.getTopLeft(mic).dy, micTopBefore);

    await gesture.up();
    await tester.pump();
    expect(find.byKey(const ValueKey('voice-orb')), findsNothing);

    await drainTimers(tester);
  });

  testWidgets('the ball turns into the cancel state when the finger slides up', (
    tester,
  ) async {
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource();
    final clock = _TalkClock();
    AssistantScreen.debugTalkClock = clock.now;
    addTearDown(() {
      AssistantScreen.debugTalkClock = DateTime.now;
      AssistantScreen.debugVoiceSession = null;
    });

    await pumpAssistant(tester, source, sessions: sessions, voice: true);
    await tester.pumpAndSettle();

    final mic = find.byWidgetPredicate(
      (w) => w is Tooltip && w.message == '按住说话',
    );
    final gesture = await tester.startGesture(tester.getCenter(mic));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));

    expect(
      tester.widget<Text>(find.byKey(const ValueKey('voice-orb-hint'))).data,
      '松开发送',
    );

    // The finger slides up: the ball says the turn will be dropped.
    await gesture.moveBy(const Offset(0, -90));
    await tester.pump();
    expect(
      tester.widget<Text>(find.byKey(const ValueKey('voice-orb-hint'))).data,
      '松开取消',
    );

    await gesture.up();
    await tester.pump();
    await drainTimers(tester);
  });

  testWidgets('a small slide does not arm the cancel', (tester) async {
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource();
    final clock = _TalkClock();
    AssistantScreen.debugTalkClock = clock.now;
    addTearDown(() {
      AssistantScreen.debugTalkClock = DateTime.now;
      AssistantScreen.debugVoiceSession = null;
    });

    await pumpAssistant(tester, source, sessions: sessions, voice: true);
    await tester.pumpAndSettle();

    final mic = find.byWidgetPredicate(
      (w) => w is Tooltip && w.message == '按住说话',
    );
    final gesture = await tester.startGesture(tester.getCenter(mic));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));

    String hint() => tester
        .widget<Text>(find.byKey(const ValueKey('voice-orb-hint')))
        .data!;
    expect(hint(), '松开发送');

    // 30px is short of the 64px the cancel needs.
    await gesture.moveBy(const Offset(0, -30));
    await tester.pump();
    expect(hint(), '松开发送');

    // 70px is enough.
    await gesture.moveBy(const Offset(0, -40));
    await tester.pump();
    expect(hint(), '松开取消');

    await gesture.up();
    await tester.pump();
    await drainTimers(tester);
  });

  testWidgets('a second finger does not restart the turn', (tester) async {
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource();
    final clock = _TalkClock();
    AssistantScreen.debugTalkClock = clock.now;
    addTearDown(() {
      AssistantScreen.debugTalkClock = DateTime.now;
      AssistantScreen.debugVoiceSession = null;
    });

    await pumpAssistant(tester, source, sessions: sessions, voice: true);
    await tester.pumpAndSettle();

    final mic = find.byWidgetPredicate(
      (w) => w is Tooltip && w.message == '按住说话',
    );
    final gesture = await tester.startGesture(tester.getCenter(mic), pointer: 1);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));
    expect(find.byKey(const ValueKey('voice-orb')), findsOneWidget);

    // A second finger lands on the same button: the turn must not start
    // over, or the ball blinks out and comes back.
    final second = await tester.startGesture(
      tester.getCenter(mic),
      pointer: 2,
    );
    await tester.pump();
    expect(find.byKey(const ValueKey('voice-orb')), findsOneWidget);

    // The second finger leaving does not end the turn either.
    await second.up();
    await tester.pump();
    expect(find.byKey(const ValueKey('voice-orb')), findsOneWidget);

    await gesture.up();
    await tester.pump();
    expect(find.byKey(const ValueKey('voice-orb')), findsNothing);

    await drainTimers(tester);
  });

  testWidgets('the mic button does not move when the composer grows a line', (
    tester,
  ) async {
    SharedPreferences.setMockInitialValues({
      'voice.asr.liveTranscript': false,
    });
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource();
    final clock = _TalkClock();
    AssistantScreen.debugTalkClock = clock.now;
    addTearDown(() {
      AssistantScreen.debugTalkClock = DateTime.now;
      AssistantScreen.debugVoiceSession = null;
    });

    await pumpAssistant(tester, source, sessions: sessions, voice: true);
    await tester.pumpAndSettle();

    final mic = find.byWidgetPredicate(
      (w) => w is Tooltip && w.message == '按住说话',
    );
    final micTopBefore = tester.getTopLeft(mic).dy;
    final gesture = await tester.startGesture(tester.getCenter(mic));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 400));

    // With the live transcript off the heard words go to the line above
    // the input row, so the composer grows by one line. The composer is
    // bottom-anchored: it grows upwards, so the input row and the button
    // under the finger stay exactly where they were.
    AssistantScreen.debugVoiceSession!.debugSystemResult('今天天气');
    await tester.pump();
    expect(find.text('今天天气'), findsOneWidget);
    expect(tester.getTopLeft(mic).dy, micTopBefore);

    // The gesture still belongs to that button: sliding up arms the
    // cancel on the ball.
    await gesture.moveBy(const Offset(0, -90));
    await tester.pump();
    expect(
      tester.widget<Text>(find.byKey(const ValueKey('voice-orb-hint'))).data,
      '松开取消',
    );

    await gesture.up();
    await tester.pump();
    await drainTimers(tester);
  });

  testWidgets('the live transcript shows the words in the chat', (
    tester,
  ) async {
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource();
    final clock = _TalkClock();
    AssistantScreen.debugTalkClock = clock.now;
    addTearDown(() {
      AssistantScreen.debugTalkClock = DateTime.now;
      AssistantScreen.debugVoiceSession = null;
    });

    await pumpAssistant(tester, source, sessions: sessions, voice: true);
    await tester.pumpAndSettle();

    final mic = tester.getCenter(find.byIcon(Icons.mic_none));
    final gesture = await tester.startGesture(mic);
    await tester.pump();
    await tester.pump();

    // A partial: the words are still being heard.
    AssistantScreen.debugVoiceSession!.debugSystemResult('今天天气');
    await tester.pump();

    // The words are on screen while they are still growing.
    expect(find.text('今天天气'), findsOneWidget);
    // The line above the composer does not repeat the words, and it does
    // not say what the release will do either: that line lives on the
    // talk ball, which only comes up once the press becomes a hold.
    expect(find.text('松开发送'), findsNothing);

    await gesture.up();
    await tester.pump();
    await drainTimers(tester);
  });

  testWidgets('the live transcript can be turned off', (tester) async {
    SharedPreferences.setMockInitialValues({
      'voice.asr.liveTranscript': false,
    });
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource();
    final clock = _TalkClock();
    AssistantScreen.debugTalkClock = clock.now;
    addTearDown(() {
      AssistantScreen.debugTalkClock = DateTime.now;
      AssistantScreen.debugVoiceSession = null;
    });

    await pumpAssistant(tester, source, sessions: sessions, voice: true);
    await tester.pumpAndSettle();

    final mic = tester.getCenter(find.byIcon(Icons.mic_none));
    final gesture = await tester.startGesture(mic);
    await tester.pump();
    await tester.pump();

    AssistantScreen.debugVoiceSession!.debugSystemResult('今天天气');
    await tester.pump();

    // The words stay in the line above the composer: no bubble, and the
    // line does not say what the release will do.
    expect(find.text('今天天气'), findsOneWidget);
    expect(find.text('松开发送'), findsNothing);

    await gesture.up();
    await tester.pump();
    await drainTimers(tester);
  });

  testWidgets('the live transcript is off even if the page just opened', (
    tester,
  ) async {
    SharedPreferences.setMockInitialValues({
      'voice.asr.liveTranscript': false,
    });
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource();
    final clock = _TalkClock();
    AssistantScreen.debugTalkClock = clock.now;
    addTearDown(() {
      AssistantScreen.debugTalkClock = DateTime.now;
      AssistantScreen.debugVoiceSession = null;
    });

    // No settle: the page has just opened and the preferences are still on
    // their way in.
    await pumpAssistant(tester, source, sessions: sessions, voice: true);
    await tester.pump();

    final mic = tester.getCenter(find.byIcon(Icons.mic_none));
    final gesture = await tester.startGesture(mic);
    await tester.pump();
    await tester.pump();

    AssistantScreen.debugVoiceSession!.debugSystemResult('今天天气');
    await tester.pump();

    // The choice was read before the turn started, so the words stay in the
    // line above the composer instead of becoming a bubble.
    expect(find.text('今天天气'), findsOneWidget);
    expect(find.text('松开发送'), findsNothing);

    await gesture.up();
    await tester.pump();
    await drainTimers(tester);
  });

  testWidgets('the page says the local model is being prepared', (
    tester,
  ) async {
    final source = _FakeTurnSource(const []);
    final sessions = _FakeSessionSource();
    final clock = _TalkClock();
    AssistantScreen.debugTalkClock = clock.now;
    addTearDown(() {
      AssistantScreen.debugTalkClock = DateTime.now;
      AssistantScreen.debugVoiceSession = null;
    });

    await pumpAssistant(tester, source, sessions: sessions, voice: true);
    await tester.pumpAndSettle();

    // The local engine is getting ready — the first load also compiles the
    // accelerator graph — so the line above the composer says that instead
    // of a bare "recognizing".
    AssistantScreen.debugVoiceSession!.debugSetState(
      listening: false,
      recognizing: true,
      local: true,
    );
    AssistantScreen.debugVoiceSession!.debugTranscribeStage('loading');
    await tester.pump();

    expect(find.text('正在准备本地模型…'), findsOneWidget);

    await drainTimers(tester);
  });

  testWidgets('a question asked while a turn runs becomes a background task', (
    tester,
  ) async {
    final gate = Completer<void>();
    final source = _FakeTurnSource(
      [const AssistantDone(answer: '第一个答案', citations: [], steps: [])],
      allowJobs: true,
      gate: gate,
    );
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '第一个问题');
    await tester.pump();

    // The first turn still runs, so the second question does not wait
    // for it: it becomes a background task.
    await ask(tester, '第二个问题');
    await tester.pump();

    expect(source.jobCalls, 1);
    expect(find.text('排队中'), findsOneWidget);

    // The first turn ends.
    gate.complete();
    await tester.pump();
    await tester.pump();

    // The task stops on its own.
    await tester.tap(find.text('取消'));
    await tester.pump();
    expect(source.cancelled, ['job1']);
    expect(find.text('排队中'), findsNothing);

    await drainTimers(tester);
  });

  testWidgets('background tasks run side by side and stop one by one', (
    tester,
  ) async {
    final gate = Completer<void>();
    final source = _FakeTurnSource(const [], allowJobs: true, gate: gate);
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '第一个问题');
    await ask(tester, '第二个问题');
    await ask(tester, '第三个问题');

    // Two background tasks while the first turn still runs.
    expect(source.jobCalls, 2);
    expect(find.text('排队中'), findsNWidgets(2));

    // Only the task that is tapped stops; the other one keeps running.
    await tester.tap(find.text('取消').first);
    await tester.pump();
    expect(source.cancelled, ['job1']);
    expect(find.text('排队中'), findsOneWidget);

    // The other task stops on its own turn.
    await tester.tap(find.text('取消'));
    await tester.pump();
    expect(source.cancelled, ['job1', 'job2']);

    gate.complete();
    await tester.pump();
    await drainTimers(tester);
  });

  testWidgets('the avatar shows what the assistant is doing', (tester) async {
    final gate = Completer<void>();
    final source = _FakeTurnSource(
      [const AssistantDone(answer: '答案', citations: [], steps: [])],
      gate: gate,
    );
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '问题');

    // The turn runs: the avatar is the thinking state.
    final avatar = find.byKey(const Key('assistant-avatar'));
    expect(avatar, findsOneWidget);
    expect(
      find.descendant(
        of: avatar,
        matching: find.byType(CircularProgressIndicator),
      ),
      findsOneWidget,
    );

    gate.complete();
    await tester.pumpAndSettle();

    // The answer is there: the avatar is idle again.
    expect(
      find.descendant(of: avatar, matching: find.byIcon(Icons.auto_awesome)),
      findsOneWidget,
    );

    await drainTimers(tester);
  });

  testWidgets('a task the Hub lost leaves the card', (tester) async {
    final gate = Completer<void>();
    final source = _FakeTurnSource(const [], allowJobs: true, gate: gate);
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '第一个问题');
    await ask(tester, '第二个问题');
    await tester.pump();
    expect(find.text('排队中'), findsOneWidget);

    // The Hub lost the job. Three failed polls and the card is gone: it
    // must not wait for a job that never comes back.
    source.loseJobs = true;
    for (var i = 0; i < 3; i++) {
      await tester.pump(const Duration(seconds: 2));
    }
    await tester.pump();

    expect(find.text('排队中'), findsNothing);
    expect(find.text('后台任务已失联'), findsOneWidget);

    gate.complete();
    await tester.pump();
    await drainTimers(tester);
  });

  // ---- 轮次生命周期：前台可取消 / 长任务转后台 / 任务卡显示思考轨迹 ----

  testWidgets('the answer is on screen while it is written', (
    tester,
  ) async {
    final hold = Completer<void>();
    final source = _FakeTurnSource(
      [const AssistantDelta('已经在写了')],
      hold: hold,
    );
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '一个问题');

    // The first line is on screen while the rest is still being written.
    expect(find.textContaining('已经在写了'), findsOneWidget);
    // The wait says it is waiting, in one line. The spinner beside it is
    // the whole affordance: no step list, no expander.
    expect(find.text('思考中'), findsOneWidget);
    expect(find.text('思考过程'), findsNothing);

    hold.complete();
    await tester.pump(const Duration(milliseconds: 20));
    await drainTimers(tester);
  });

  testWidgets('leaving the page stops the turn', (tester) async {
    final hold = Completer<void>();
    final source = _FakeTurnSource(const [], hold: hold);
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '一个问题');
    expect(source.cancelledStreams, 0);

    // The page goes away: the Hub must not keep working for an answer
    // nobody will read.
    await tester.pumpWidget(const SizedBox.shrink());
    await tester.pump();

    expect(source.cancelledStreams, 1);
    hold.complete();
  });

  testWidgets('the background card can be stopped', (tester) async {
    AssistantScreen.debugBackgroundAfter = const Duration(milliseconds: 100);
    addTearDown(() {
      AssistantScreen.debugBackgroundAfter = const Duration(seconds: 45);
    });
    final hold = Completer<void>();
    final source = _FakeTurnSource(const [], hold: hold);
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '一个长问题');
    await tester.pump(const Duration(milliseconds: 200));
    expect(find.text('后台进行中'), findsOneWidget);

    await tester.tap(find.text('取消'));
    await tester.pump();

    // The stream is gone, the card is gone, and the conversation says
    // the turn was stopped.
    expect(source.cancelledStreams, 1);
    expect(find.text('后台进行中'), findsNothing);
    expect(find.text('已停止'), findsOneWidget);

    hold.complete();
    await tester.pump(const Duration(milliseconds: 20));
    await drainTimers(tester);
  });

  testWidgets('a background task that never comes back leaves the card', (
    tester,
  ) async {
    AssistantScreen.debugBackgroundAfter = const Duration(milliseconds: 100);
    addTearDown(() {
      AssistantScreen.debugBackgroundAfter = const Duration(seconds: 45);
    });
    final hold = Completer<void>();
    final source = _FakeTurnSource(const [], hold: hold);
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '一个长问题');
    await tester.pump(const Duration(milliseconds: 200));
    expect(find.text('后台进行中'), findsOneWidget);

    // The task outlives its deadline: the card must not wait forever.
    await tester.pump(const Duration(minutes: 6));
    await tester.pump(const Duration(minutes: 2));
    expect(find.text('后台进行中'), findsNothing);
    expect(find.text('后台任务已失联'), findsOneWidget);

    hold.complete();
    await tester.pump(const Duration(milliseconds: 20));
    await drainTimers(tester);
  });

  testWidgets('the answer of a background turn lands where it was asked', (
    tester,
  ) async {
    AssistantScreen.debugBackgroundAfter = const Duration(milliseconds: 100);
    addTearDown(() {
      AssistantScreen.debugBackgroundAfter = const Duration(seconds: 45);
    });
    final hold = Completer<void>();
    final source = _FakeTurnSource(
      const [],
      hold: hold,
      lateEvents: const [
        AssistantDone(answer: '后台的答案', citations: [], steps: []),
      ],
    );
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '第一个问题');
    await tester.pump(const Duration(milliseconds: 200));
    await ask(tester, '第二个问题');

    hold.complete();
    await tester.pump(const Duration(milliseconds: 20));
    await tester.pump(const Duration(milliseconds: 20));

    // The answer belongs to its own question, not to the end of the
    // conversation.
    final first = tester.getTopLeft(find.text('第一个问题')).dy;
    final second = tester.getTopLeft(find.text('第二个问题')).dy;
    final answer = tester.getTopLeft(find.textContaining('后台的答案').first).dy;
    expect(answer, greaterThan(first));
    expect(answer, lessThan(second));

    await drainTimers(tester);
  });

  testWidgets('a background turn does not drag the reader to the bottom', (
    tester,
  ) async {
    AssistantScreen.debugBackgroundAfter = const Duration(milliseconds: 100);
    addTearDown(() {
      AssistantScreen.debugBackgroundAfter = const Duration(seconds: 45);
    });
    final hold = Completer<void>();
    final source = _FakeTurnSource(
      const [],
      hold: hold,
      // The turn keeps running: its card stays on the page, so the page
      // under the reader keeps its size.
      stayOpen: true,
      lateEvents: const [AssistantDelta('后台还在写的答案')],
    );
    final sessions = _FakeSessionSource();
    // A long history: the transcript has to scroll for this to mean
    // anything.
    sessions.stored['main'] = [
      for (var i = 0; i < 40; i++)
        SessionMessage(
          id: 'm$i',
          sessionId: 'main',
          role: i.isEven ? 'user' : 'assistant',
          text: '第 $i 条消息，写长一点让它占一行',
          sources: const [],
          createdAt: DateTime.fromMillisecondsSinceEpoch(1000 + i),
        ),
    ];

    await pumpAssistant(tester, source, sessions: sessions);
    // The history arrives and the transcript opens at the newest turn.
    //
    // pumpAndSettle is not used here: the blinking cursor keeps frames
    // coming, so settling runs the test clock ten minutes ahead — long
    // enough for the background task to hit its deadline and give up
    // before the answer ever arrives.
    for (var i = 0; i < 8; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }

    await ask(tester, '一个问题');
    // The turn runs long enough to move to the background.
    await tester.pump(const Duration(milliseconds: 200));
    // The turn is in the background now: its card is up, and the answer
    // is not on the page any more — it joins the conversation later.
    expect(find.text('后台进行中'), findsOneWidget);

    // The person scrolls up to read the history.
    final list = find.byType(ListView).first;
    await tester.drag(list, const Offset(0, 200));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 20));
    final scroller = tester.state<ScrollableState>(
      find
          .descendant(of: list, matching: find.byType(Scrollable))
          .first,
    );
    final before = scroller.position.pixels;
    // The reader really is off the bottom, or this test says nothing.
    expect(before, lessThan(scroller.position.maxScrollExtent));

    // The answer keeps streaming in the background.
    hold.complete();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 20));
    // The person is reading: the page must not drag them to the bottom.
    expect(scroller.position.pixels, before);

    await drainTimers(tester);
  });

  testWidgets('the answer of a background turn lands whole', (tester) async {
    AssistantScreen.debugBackgroundAfter = const Duration(milliseconds: 100);
    addTearDown(() {
      AssistantScreen.debugBackgroundAfter = const Duration(seconds: 45);
    });
    final hold = Completer<void>();
    final source = _FakeTurnSource(
      const [],
      hold: hold,
      lateEvents: const [
        AssistantDelta('后台还在写的'),
        AssistantDelta('答案'),
        AssistantDone(answer: '', citations: [], steps: []),
      ],
    );
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '一个问题');
    // The turn runs long enough to move to the background.
    await tester.pump(const Duration(milliseconds: 200));
    expect(find.text('后台进行中'), findsOneWidget);

    // The answer streams in while the turn is in the background.
    hold.complete();
    for (var i = 0; i < 6; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }

    // It joins the conversation whole: the tokens that arrived while the
    // turn was in the background are all there.
    expect(find.textContaining('后台还在写的答案'), findsOneWidget);

    await drainTimers(tester);
  });

  testWidgets('the turn in the foreground can be stopped', (tester) async {
    final hold = Completer<void>();
    final source = _FakeTurnSource(
      [const AssistantDone(answer: '已经到达的答案', citations: [], steps: [])],
      hold: hold,
    );
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '一个问题');

    // The turn runs: the composer offers to stop it.
    expect(find.byIcon(Icons.stop), findsOneWidget);

    await tester.tap(find.byIcon(Icons.stop));
    await tester.pump();
    await tester.pump();

    // The stream is gone, so the Hub stops the turn on its side.
    expect(source.cancelledStreams, 1);
    // A stopped turn never comes back as a background job.
    expect(source.jobCalls, 0);
    // The bubble says what happened, and there is nothing to retry.
    expect(find.text('已停止'), findsOneWidget);
    expect(find.text('重试'), findsNothing);
    // What already arrived stays: the person was reading it when they
    // pressed stop, and text that reached the screen does not vanish.
    expect(find.text('已经到达的答案'), findsOneWidget);

    hold.complete();
    await tester.pump();
    await drainTimers(tester);
  });

  testWidgets('a long turn moves to the background and the composer is free', (
    tester,
  ) async {
    AssistantScreen.debugBackgroundAfter = const Duration(milliseconds: 100);
    addTearDown(() {
      AssistantScreen.debugBackgroundAfter = const Duration(seconds: 45);
    });
    final hold = Completer<void>();
    final source = _FakeTurnSource(
      const [],
      hold: hold,
      lateEvents: const [
        AssistantDone(answer: '后台的答案', citations: [], steps: []),
      ],
    );
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '一个长问题');
    await tester.pump(const Duration(milliseconds: 200));

    // The turn moved to the background: the card shows it, and the
    // composer is free again — there is nothing left to stop.
    expect(find.text('后台进行中'), findsOneWidget);
    expect(find.byIcon(Icons.stop), findsNothing);
    // The answer is not in the chat yet: it joins when it is done.
    expect(find.textContaining('后台的答案'), findsNothing);

    // The next question is a turn of its own, not a job that waits.
    await ask(tester, '第二个问题');
    expect(source.streamCalls, 2);
    expect(source.jobCalls, 0);

    hold.complete();
    await tester.pump(const Duration(milliseconds: 20));
    await tester.pump(const Duration(milliseconds: 20));

    // The answer of the background turn joins the conversation.
    expect(find.textContaining('后台的答案'), findsWidgets);

    await drainTimers(tester);
  });

  testWidgets('the background card names the question, not the steps', (
    tester,
  ) async {
    AssistantScreen.debugBackgroundAfter = const Duration(milliseconds: 100);
    addTearDown(() {
      AssistantScreen.debugBackgroundAfter = const Duration(seconds: 45);
    });
    final hold = Completer<void>();
    final source = _FakeTurnSource(
      [const AssistantToolCall(name: 'web_search', id: 'web_search')],
      hold: hold,
    );
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '一个长问题');
    await tester.pump(const Duration(milliseconds: 200));

    // The card says which question is running and that it runs. The steps
    // it took are not on the page: the answer is what was asked for.
    expect(find.text('一个长问题'), findsWidgets);
    expect(find.text('调用 web_search'), findsNothing);

    hold.complete();
    await tester.pump(const Duration(milliseconds: 20));
    await tester.pump(const Duration(milliseconds: 20));
    await drainTimers(tester);
  });

  testWidgets('a background job does not show the trace the Hub sends', (
    tester,
  ) async {
    final gate = Completer<void>();
    final source = _FakeTurnSource(
      const [],
      allowJobs: true,
      gate: gate,
      jobProgress: const ['调用 web_search'],
    );
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '第一个问题');
    await ask(tester, '第二个问题');
    // The poll runs: the Hub reports what the job is doing.
    await tester.pump(const Duration(seconds: 2));
    await tester.pump();

    // The Hub still sends its trace; the phone does not put it on the page.
    expect(find.text('调用 web_search'), findsNothing);
    // The status of the job is what the card shows.
    expect(find.text('进行中'), findsOneWidget);

    await tester.tap(find.text('取消').first);
    await tester.pump();
    gate.complete();
    await tester.pump();
    await drainTimers(tester);
  });

  testWidgets('a turn that is already answering stays in the foreground', (
    tester,
  ) async {
    AssistantScreen.debugBackgroundAfter = const Duration(milliseconds: 100);
    addTearDown(() {
      AssistantScreen.debugBackgroundAfter = const Duration(seconds: 45);
    });
    final hold = Completer<void>();
    final source = _FakeTurnSource(
      [const AssistantDelta('已经在写了')],
      hold: hold,
    );
    final sessions = _FakeSessionSource();

    await pumpAssistant(tester, source, sessions: sessions);
    await ask(tester, '一个长问题');
    await tester.pump(const Duration(milliseconds: 200));

    // The answer is already coming: the turn stays where it is, and it
    // can still be stopped.
    expect(find.byIcon(Icons.stop), findsOneWidget);
    expect(find.text('后台进行中'), findsNothing);

    // The answer lands when the turn ends.
    hold.complete();
    await tester.pump(const Duration(milliseconds: 20));
    await tester.pump(const Duration(milliseconds: 20));
    expect(find.textContaining('已经在写了'), findsOneWidget);

    await drainTimers(tester);
  });

  testWidgets('the pushed job event lands the answer before the poll', (
    tester,
  ) async {
    final gate = Completer<void>();
    final source = _FakeTurnSource(
      const [],
      allowJobs: true,
      gate: gate,
    )..readyAnswer = '落地的答案';
    final sessions = _FakeSessionSource();
    final connector = _FakeRealtimeConnector();
    final realtime = MobileRealtimeClient(
      _testApiClient(),
      connect: connector.connect,
    );

    await pumpAssistant(
      tester,
      source,
      sessions: sessions,
      realtime: realtime,
    );
    await ask(tester, '第一个问题');
    await ask(tester, '第二个问题');
    // The second question became a background job: its card is up.
    expect(find.text('第二个问题'), findsWidgets);

    // The Hub says the job is done.
    connector.push({
      'type': 'assistant_job',
      'task_id': 'job1',
      'status': 'ready',
      'task': {'job_id': 'job1', 'status': 'ready', 'answer': '落地的答案'},
    });
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 50));

    // The answer is on screen before the two second poll could have run:
    // the status endpoint was asked once, and the push asked for it.
    expect(find.textContaining('落地的答案'), findsOneWidget);
    expect(source.getJobCalls, 1);

    gate.complete();
    await tester.pump();
    realtime.dispose();
    await drainTimers(tester);
  });

  testWidgets('the pushed job event does not show the trace of the job', (
    tester,
  ) async {
    final gate = Completer<void>();
    final source = _FakeTurnSource(const [], allowJobs: true, gate: gate);
    final sessions = _FakeSessionSource();
    final connector = _FakeRealtimeConnector();
    final realtime = MobileRealtimeClient(
      _testApiClient(),
      connect: connector.connect,
    );

    await pumpAssistant(
      tester,
      source,
      sessions: sessions,
      realtime: realtime,
    );
    await ask(tester, '第一个问题');
    await ask(tester, '第二个问题');

    connector.push({
      'type': 'assistant_job',
      'task_id': 'job1',
      'status': 'running',
      'task': {
        'job_id': 'job1',
        'status': 'running',
        'thinking': ['推送过来的轨迹'],
      },
    });
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 50));

    // The push still lands the status without waiting for a poll, but the
    // trace it carries stays off the page.
    expect(find.text('推送过来的轨迹'), findsNothing);
    expect(find.text('进行中'), findsOneWidget);

    await tester.tap(find.text('取消').first);
    await tester.pump();
    gate.complete();
    await tester.pump();
    realtime.dispose();
    await drainTimers(tester);
  });
}
