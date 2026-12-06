import 'dart:async';

import 'package:audioplayers_platform_interface/audioplayers_platform_interface.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/features/assistant/assistant_api.dart';
import 'package:mobilebot/features/assistant/assistant_screen.dart';
import 'package:mobilebot/features/assistant/assistant_sse.dart';
import 'package:mobilebot/features/assistant/session_store.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:path_provider_platform_interface/path_provider_platform_interface.dart';

import 'l10n_test_helper.dart';
import 'voice_engine_isolate_test.dart'
    show FakePlayers, FakeGlobal, FakePathProvider;

/// Replays a canned turn instead of talking to a Hub.
class _FakeTurnSource implements AssistantTurnSource {
  _FakeTurnSource(this.events, {this.failure, this.allowJobs = false, this.gate});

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

  int streamCalls = 0;
  int jobCalls = 0;

  /// The background jobs the fake handed out.
  final List<AgentJob> jobs = [];

  /// The jobs that were stopped.
  final List<String> cancelled = [];

  /// Whether the Hub has lost the jobs: the status poll answers nothing.
  bool loseJobs = false;

  /// The session each turn was sent into.
  final List<String> sessionIds = [];

  @override
  Stream<AssistantEvent> streamAnswer({
    required String query,
    List<Map<String, String>> messages = const [],
    String documentId = '',
    String sessionId = '',
  }) async* {
    streamCalls++;
    sessionIds.add(sessionId);
    if (gate != null) await gate!.future;
    for (final event in events) {
      yield event;
      await Future<void>.delayed(Duration.zero);
    }
    if (failure != null) throw failure!;
  }

  @override
  Future<AgentJob> createJob({
    required String query,
    List<Map<String, String>> messages = const [],
    String documentId = '',
    String sessionId = '',
  }) async {
    jobCalls++;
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
    // The fake job keeps running until it is stopped.
    return AgentJob(jobId: jobId, status: 'running', message: 'running');
  }

  @override
  Future<void> cancelJob(String jobId) async {
    if (!allowJobs) throw StateError('no job in this test');
    cancelled.add(jobId);
  }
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
  }) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          assistantTurnProvider.overrideWithValue(source),
          if (sessions != null)
            assistantSessionSourceProvider.overrideWithValue(sessions),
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
    // The tool process stays behind the answer, folded away.
    expect(find.text('思考过程'), findsOneWidget);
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
    expect(find.text('思考过程'), findsOneWidget);
  });

  testWidgets('a stream that breaks before any text falls back to the job', (
    tester,
  ) async {
    final source = _FakeTurnSource(const [], failure: StateError('no stream'));

    await pumpAssistant(tester, source);
    await ask(tester, '没有回答');

    expect(source.jobCalls, 1);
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
    // The line above the composer says what the release will do instead of
    // repeating the words.
    expect(find.text('松开发送'), findsOneWidget);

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
}
