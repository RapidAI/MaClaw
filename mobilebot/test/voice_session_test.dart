import 'package:audioplayers_platform_interface/audioplayers_platform_interface.dart';
import 'package:flutter/services.dart';
import 'package:flutter/widgets.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/voice_engine.dart';
import 'package:mobilebot/core/voice_session.dart';
import 'package:path_provider_platform_interface/path_provider_platform_interface.dart';

import 'voice_engine_isolate_test.dart'
    show FakePlayers, FakeGlobal, FakePathProvider;

/// Records everything the session reported.
class _RecordingSink extends VoiceSessionSink {
  final List<String> previews = [];
  final List<({String words, bool previewed, int audioMs})> turns = [];
  final List<int> emptyTurns = [];
  int failures = 0;

  @override
  void onPreview(String preview) {
    previews.add(preview);
  }

  @override
  void onTurnText(
    String words, {
    required bool previewed,
    required int audioMs,
  }) {
    turns.add((words: words, previewed: previewed, audioMs: audioMs));
  }

  @override
  void onEmptyTurn({required int audioMs}) {
    emptyTurns.add(audioMs);
  }

  @override
  void onTurnFailed() {
    failures++;
  }
}

/// The one session every chat surface shares.
///
/// The three pages used to carry their own copy of this logic, and they
/// drifted: one of them ended a dictation on the first partial and threw
/// the rest away, another toasted "did not catch that" where the third
/// stayed silent. These tests pin the contract the shared controller has to
/// keep, so the next page cannot invent a fourth behaviour.
void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late List<String> toasts;
  late _RecordingSink sink;
  late VoiceEngine engine;

  setUp(() {
    // The host test runner has no plugins. The session talks to the
    // speech_to_text channel when it closes a session, and the recorder
    // answers a permission request on its own channel.
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(
          const MethodChannel('plugin.csdcorp.com/speech_to_text'),
          (_) async => true,
        );
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(
          const MethodChannel('com.llfbandit.record/messages'),
          (_) async => null,
        );
    PathProviderPlatform.instance = FakePathProvider();
    AudioplayersPlatformInterface.instance = FakePlayers();
    GlobalAudioplayersPlatformInterface.instance = FakeGlobal();
    toasts = [];
    sink = _RecordingSink();
    engine = VoiceEngine();
  });

  tearDown(() => engine.dispose());

  VoiceSessionController controller({
    VoiceSessionMode mode = VoiceSessionMode.dictation,
    VoiceSessionSink? sinkOverride,
    bool voiceInputSupported = true,
    String Function()? draftPrefix,
  }) {
    return VoiceSessionController(
      engine: engine,
      toast: toasts.add,
      localeId: () => 'zh_CN',
      onLocalModelNeeded: () {},
      nativeVoiceSupported: () => false,
      voiceInputSupported: voiceInputSupported,
      messages: () => const DictationMessages(
        missingEngine: '缺引擎',
        downloading: '下载中',
        notHeard: '没听清',
        tooShortWith: _tooShort,
        transcribeFailed: '识别失败',
        transcribeFailedWith: _withReason,
        micPermission: '没权限',
        micOpenFailed: '开麦失败',
      ),
      mode: mode,
      sink: sinkOverride ?? sink,
      draftPrefix: draftPrefix,
    );
  }

  test('听写模式：partial 实时预览不截断，finalResult 才收口', () {
    final c = controller();
    addTearDown(c.dispose);

    c.debugSystemResult('今天');
    expect(sink.previews, ['今天']);
    expect(sink.turns, isEmpty);

    c.debugSystemResult('今天天气怎么样', finalResult: true);
    expect(sink.turns, hasLength(1));
    expect(sink.turns.single.words, '今天天气怎么样');
    expect(sink.turns.single.previewed, isTrue);
    expect(sink.previews, ['今天', '今天天气怎么样']);
  });

  test('听写模式：终态状态把已识别的整句收口', () {
    final c = controller();
    addTearDown(c.dispose);

    c.debugSystemResult('帮我查一下部署状态');
    expect(sink.turns, isEmpty);

    c.debugSystemStatus('done');
    expect(sink.turns, hasLength(1));
    expect(sink.turns.single.words, '帮我查一下部署状态');
  });

  test('识别阶段：加载模型与真正在识别是两件事', () {
    final c = controller();
    addTearDown(c.dispose);

    c.debugSetState(listening: false, recognizing: true, local: true);

    // The model is still coming in — the first local load also compiles the
    // accelerator graph — so the line says that instead of "recognizing".
    c.debugTranscribeStage('loading');
    expect(
      c.statusText(
        listenSystem: '听系统',
        listenLocal: '听本地',
        recognizingSystem: '认系统',
        recognizingLocal: '认本地',
        preparing: '准备中',
      ),
      '准备中',
    );

    // The inference itself is "recognizing" again.
    c.debugTranscribeStage('transcribing');
    expect(
      c.statusText(
        listenSystem: '听系统',
        listenLocal: '听本地',
        recognizingSystem: '认系统',
        recognizingLocal: '认本地',
        preparing: '准备中',
      ),
      '认本地',
    );
  });

  test('阶段回调只有一个槽位：先退出的会话不能抢走后一个会话的槽位', () {
    final first = controller();
    final second = controller();
    addTearDown(first.dispose);
    addTearDown(second.dispose);

    first.debugInstallStageHandler();
    second.debugInstallStageHandler();

    // The first session leaves. It must not clear the slot the second one
    // took — that turn would lose its "preparing" stages and look stuck.
    first.debugRemoveStageHandler();
    expect(engine.onTranscribeStage, isNotNull);

    second.debugRemoveStageHandler();
    expect(engine.onTranscribeStage, isNull);
  });

  test('阶段回调：只有占着槽位的那个会话听得到阶段', () {
    final first = controller();
    final second = controller();
    addTearDown(first.dispose);
    addTearDown(second.dispose);

    first.debugInstallStageHandler();
    second.debugInstallStageHandler();

    // The engine calls whoever holds the slot: the second session.
    engine.onTranscribeStage!('loading');

    expect(second.preparing, isTrue);
    expect(first.preparing, isFalse);
  });

  test('听写模式：空 partial 不收口', () {
    final c = controller();
    addTearDown(c.dispose);

    c.debugSystemResult('   ');

    expect(sink.turns, isEmpty);
  });

  test('对话模式：partial 不收口，finalResult 才收口', () {
    final c = controller(mode: VoiceSessionMode.talk);
    addTearDown(c.dispose);

    c.debugSystemResult('今天');
    expect(sink.turns, isEmpty);

    c.debugSystemResult('今天天气', finalResult: true);
    expect(sink.turns, hasLength(1));
    expect(sink.turns.single.words, '今天天气');
  });

  test('对话模式：终态状态把已经听到的词收口', () {
    final c = controller(mode: VoiceSessionMode.talk);
    addTearDown(c.dispose);

    c.debugSystemResult('今天天气');
    expect(sink.turns, isEmpty);

    c.debugSystemStatus('done');
    expect(sink.turns, hasLength(1));
    expect(sink.turns.single.words, '今天天气');
  });

  test('对话模式：空轮安静地交给页面重听，不提示', () {
    final c = controller(mode: VoiceSessionMode.talk);
    addTearDown(c.dispose);

    c.debugEmptyTurn();

    expect(toasts, isEmpty);
    expect(sink.emptyTurns, [0]);
  });

  test('听写模式：空轮给出「没听清」', () {
    final c = controller();
    addTearDown(c.dispose);

    c.debugEmptyTurn();

    expect(toasts, ['没听清']);
    expect(sink.emptyTurns, [0]);
  });

  test('听写模式：音频太短给出时长', () {
    final c = controller();
    addTearDown(c.dispose);

    c.debugEmptyTurn(audioMs: 1200);

    expect(toasts, ['太短(1200)']);
  });

  test('不支持语音输入时 start 没有任何副作用', () async {
    final c = controller(voiceInputSupported: false);
    addTearDown(c.dispose);

    await c.start();

    expect(c.listening, isFalse);
    expect(c.recognizing, isFalse);
    expect(toasts, isEmpty);
    expect(sink.turns, isEmpty);
    expect(sink.emptyTurns, isEmpty);
  });

  test('dispose 之后 toggle 没有任何副作用', () async {
    final c = controller();
    c.dispose();

    await c.toggle();

    expect(c.listening, isFalse);
    expect(toasts, isEmpty);
    expect(sink.turns, isEmpty);
  });

  test('对话模式：插话把已经听到的词交出去', () async {
    final c = controller(mode: VoiceSessionMode.talk);
    addTearDown(c.dispose);

    c.debugSystemResult('你好');
    await c.stop();

    expect(sink.turns, hasLength(1));
    expect(sink.turns.single.words, '你好');
    expect(sink.emptyTurns, isEmpty);
  });

  test('对话模式：cancel 丢弃听到的词，也不算空轮', () async {
    final c = controller(mode: VoiceSessionMode.talk);
    addTearDown(c.dispose);

    c.debugSystemResult('你好');
    await c.cancel();

    expect(sink.turns, isEmpty);
    expect(sink.emptyTurns, isEmpty);
  });

  test('听写模式：finalResult 后再 stop 不重复交付', () async {
    final c = controller();
    addTearDown(c.dispose);

    c.debugSystemResult('你好', finalResult: true);
    await c.stop();

    expect(sink.turns, hasLength(1));
    expect(sink.turns.single.words, '你好');
  });

  test('听写模式：partial 期间主动 stop 会交付已识别词', () async {
    final c = controller();
    addTearDown(c.dispose);

    c.debugSystemResult('帮我看看日志');
    await c.stop();

    expect(sink.turns, hasLength(1));
    expect(sink.turns.single.words, '帮我看看日志');
  });

  test('预览写进输入框，并带上开麦前的草稿', () {
    final text = TextEditingController(text: '已有草稿');
    addTearDown(text.dispose);
    final c = controller(
      sinkOverride: ComposerVoiceSink(controller: text),
      draftPrefix: () => text.text,
    );
    addTearDown(c.dispose);

    c.debugSystemResult('你好');

    expect(text.text, '已有草稿 你好');
  });

  test('本地识别不写预览，只在收口时把词并进输入框', () {
    final text = TextEditingController(text: '已有草稿');
    addTearDown(text.dispose);
    final c = controller(sinkOverride: ComposerVoiceSink(controller: text));
    addTearDown(c.dispose);

    final sink = ComposerVoiceSink(controller: text);
    sink.onTurnText('你好', previewed: false, audioMs: 1600);

    expect(text.text, '已有草稿 你好');
  });

  test('start 进行中收到 cancel 会立即中止，不会产生僵尸录音或误报失败', () async {
    final c = controller(mode: VoiceSessionMode.talk);
    addTearDown(c.dispose);

    // 模拟用户刚按下就取消：start() 仍在异步初始化阶段时 cancel() 到达。
    final startFuture = c.start();
    final cancelFuture = c.cancel();
    await Future.wait([startFuture, cancelFuture]);

    expect(c.listening, isFalse);
    expect(c.recognizing, isFalse);
    expect(sink.turns, isEmpty);
    expect(sink.emptyTurns, isEmpty);
    expect(sink.failures, 0);
  });

  test('dispose 在监听等待收口时安全释放，不抛异常', () async {
    final c = controller(mode: VoiceSessionMode.talk);
    c.debugSetState(listening: true, recognizing: false, local: false);
    c.debugSystemResult('你好');

    // 同时发起 stop 与 dispose，不应卡死或抛出异常。
    final stopFuture = c.stop();
    c.dispose();
    await stopFuture;

    expect(c.listening, isFalse);
    expect(c.recognizing, isFalse);
  });
}

String _tooShort(int ms) => '太短($ms)';
String _withReason(String reason) => '识别失败：$reason';
