import 'dart:async';
import 'dart:io' show Platform;

import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';

import '../../core/chat_ui.dart'
    show
        AssistantAvatarState,
        ChatComposer,
        ChatMessageActions,
        ChatRole,
        ChatTurn,
        CitationBlock,
        DoubaoVoicePanel,
        SourceRow;
import '../../core/locale.dart';
import '../../core/theme.dart';
import '../../core/ui_kit.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_tts/flutter_tts.dart';
import 'package:image_picker/image_picker.dart';
import 'package:uuid/uuid.dart';

import '../../components/mermaid/mermaid.dart';
import '../../core/mobile_realtime.dart';
import '../../core/native_voice.dart';
import '../../core/platform.dart';
import '../../core/providers.dart';
import '../../core/speech_readback.dart';
import '../../core/speech_text.dart';
import '../../core/mic_recorder.dart';
import '../../core/voice_engine.dart';
import '../../core/voice_session.dart';
import '../../core/voice_talk.dart';
import '../bots/bots_controller.dart';
import '../ideas/idea_generator.dart';
import 'assistant_api.dart';
import 'assistant_engine_strip.dart';
import 'bot_route.dart';
import 'assistant_voice_progress.dart';
import 'assistant_sse.dart';
import 'session_drawer.dart';
import 'session_store.dart';
import 'upload_wait.dart';

class _Msg {
  final String id;
  final bool isUser;
  String text;
  bool pending;
  bool failed = false;

  /// The person stopped this turn. The answer never comes, and there is
  /// nothing to retry: the bubble says the turn was stopped.
  bool cancelled = false;

  /// The sources the answer came from. Empty means the turn did not reach
  /// the web, and the UI says so instead of leaving the person to guess.
  List<SearchSource> sources;

  /// Why the turn failed. The body keeps whatever text did arrive.
  String error = '';

  /// Bound document this user turn carried (displayed as a chip).
  final String attachment;

  /// Whether the turn was asked by voice.
  ///
  /// A reply that is heard rather than read is read out whole; one that
  /// lands on a screen the person is looking at is summarized.
  final bool fromVoice;

  /// The bot this question was addressed to, if any.
  ///
  /// 「让张三 …」 does not go to the assistant: it goes to that bot, and
  /// the bubble says so. The name is kept on the turn, so a retry keeps
  /// the same target and the transcript names the bot too.
  final String botId;
  final String botName;

  _Msg({
    required this.id,
    required this.isUser,
    this.text = '',
    this.pending = false,
    this.attachment = '',
    this.sources = const [],
    this.fromVoice = false,
    this.botId = '',
    this.botName = '',
    this.cancelled = false,
  });
}

/// The bot one question is addressed to.
class _BotTarget {
  const _BotTarget({required this.id, required this.name});

  final String id;
  final String name;
}

/// The turn that runs in the foreground.
///
/// The stream is a subscription, not an `await for`: a turn the person
/// stops has to be able to end it, and the subscription is the only
/// handle that can do that.
class _TurnHandle {
  _TurnHandle({
    required this.msg,
    required this.query,
    required this.sessionId,
  });

  /// The bubble the answer grows in.
  final _Msg msg;

  /// The question this turn runs.
  final String query;

  /// The session the question was asked in.
  final String sessionId;

  /// The live stream. Cancelling it closes the connection: the Hub sees
  /// the request go away and stops the turn on its side.
  StreamSubscription<AssistantEvent>? subscription;

  /// Ends when the turn is over: the stream ended, it failed, or the
  /// person stopped it.
  final Completer<void> done = Completer<void>();

  /// The client ended the turn: the person stopped it, or it outlived
  /// its deadline. A stopped turn never falls back to a job.
  bool stopped = false;

  /// The person stopped this turn themselves.
  bool stoppedByUser = false;

  /// Something arrived on the stream. Once it did, the Hub is already
  /// running the turn and asking again would run it twice.
  bool sawAnything = false;

  /// The failure that ended the stream.
  Object? error;

  /// The Hub job the turn fell back to, when it did.
  String jobId = '';

  /// The background task the turn became, when it ran too long.
  _AssistantTask? task;

  /// The timer that moves a long turn to the background.
  Timer? backgroundTimer;
}

/// 助手 — 免建 Bot 的直接问答（豆包式入口）。后端走 Hub
/// `/api/mobile/agent/jobs` 的整包服务端 agent：文本/图片/文档附件、
/// 语音输入（系统 ASR → 本地 SenseVoice 兜底），回复默认语音播报。
class AssistantScreen extends ConsumerStatefulWidget {
  const AssistantScreen({
    super.key,
    this.voiceInputSupported,
    this.voiceOutputSupported,
  });

  /// Whether the page offers the microphone. Null means "ask the
  /// platform"; a widget test sets it so the talk button exists on a
  /// platform without the speech plugins.
  final bool? voiceInputSupported;

  /// Whether the page reads replies out. Null means "ask the platform"; a
  /// widget test sets it so the readback runs on a host without a voice.
  final bool? voiceOutputSupported;

  /// Test seam: the voice session this page created.
  ///
  /// A widget test drives the talk flow through it — the controller's own
  /// seams replay a recognizer result — so the press-to-talk wiring is
  /// covered without the platform recognizer.
  @visibleForTesting
  static VoiceSessionController? debugVoiceSession;

  /// Test seam: the clock the talk gesture reads. A test replaces it so
  /// a held press can be simulated without waiting for real seconds.
  @visibleForTesting
  static DateTime Function() debugTalkClock = DateTime.now;

  /// Test seam: how long a turn may run in the foreground before it
  /// moves to the background. A test shortens it so the move can be
  /// watched without waiting for real minutes.
  @visibleForTesting
  static Duration debugBackgroundAfter = const Duration(seconds: 45);

  @override
  ConsumerState<AssistantScreen> createState() => _AssistantScreenState();
}

class _AssistantScreenState extends ConsumerState<AssistantScreen> {
  static const _uuid = Uuid();
  static const _pollInterval = Duration(milliseconds: 1600);
  static const _pollDeadline = Duration(minutes: 6, seconds: 30);

  /// How long a background task may run before it is given up on. The
  /// Hub runs a job for at most six minutes, so a task that outlives that
  /// is never coming back.
  static const _backgroundDeadline = Duration(minutes: 7);

  /// How many stored turns one page holds. The Hub caps a page at 200.
  ///
  /// One page is pulled when a session opens. The turns before it wait for
  /// the "加载更早" tap: pulling five pages made a session slow to appear,
  /// and nobody reads that far back on their own.
  static const _historyPageSize = 100;

  final _inputCtrl = TextEditingController();
  final _scrollCtrl = ScrollController();

  /// Lets the page close the drawer after a row is tapped.
  final _scaffoldKey = GlobalKey<ScaffoldState>();
  FlutterTts? _tts;

  /// The one voice session for this page. It owns the system recognizer, the
  /// local SenseVoice fallback, the silent-session watchdog and the PCM
  /// meter; the page only decides what a finished turn means.
  late final VoiceSessionController _voice;

  /// The shared speech engine, read once. ref is unusable inside
  /// [dispose], and the engine is a plain (never auto-disposed) provider,
  /// so the instance stays valid after the widget is gone.
  late final VoiceEngine _engine;

  final List<_Msg> _messages = [];
  final Set<String> _spoken = {};
  bool _busy = false;

  /// The Hub's push channel, while this page has something to wait for.
  ///
  /// The channel is the Hub's answer to "is it done yet?": an upload that
  /// was parsed, a background job that finished. The phone asks once per
  /// round as a net, not every second.
  StreamSubscription<RealtimeEvent>? _realtimeSub;

  /// The push channel of the account this page listens on.
  MobileRealtimeClient? _realtime;

  /// The turn that runs in the foreground.
  ///
  /// Null when no turn is in the foreground: either none runs, or the one
  /// that ran moved to the background.
  _TurnHandle? _turn;

  /// The part of the last answer that did not fit into one readback.
  ///
  /// The voice readback asks "shall I keep reading?" — the answer to that is
  /// the next words the person says, so the rest waits here.
  String _readbackRemainder = '';

  /// The background tasks of this session.
  ///
  /// A question asked while another turn runs does not wait for it: it
  /// becomes a background task. Several of them can run side by side, and
  /// every one of them can be stopped on its own.
  final List<_AssistantTask> _tasks = [];

  /// The poll of the background tasks. One timer for all of them.
  Timer? _taskTimer;

  // ---- 对讲：按住说话，松手即发送 ----

  /// The press-and-hold gesture on the mic button.
  late final TalkGesture _talk;

  /// Whether the page offers the microphone.
  bool get _voiceSupported =>
      widget.voiceInputSupported ?? supportsVoiceInput;

  /// True while a finger is on the mic button.
  bool _talking = false;

  /// The press has become a hold, so the talk ball may show. A quick
  /// tap (the words land in the composer) must not flash a 96px ball.
  bool _talkHeld = false;
  bool _talkFinalizing = false;
  AppLifecycleListener? _lifecycle;

  /// Fires when a press turns into a hold.
  Timer? _talkHoldTimer;
  Timer? _talkElapsedTimer;
  Duration _talkElapsed = Duration.zero;

  /// What the turn heard so far. The hypothesis is the live guess shown
  /// above the composer; the words are what the turn ends up sending.
  String _talkHypothesis = '';
  String _talkWords = '';

  /// Whether the recognized words are shown live in the chat.
  ///
  /// Read when the turn starts: the voice settings sheet can change it
  /// while this page is alive.
  bool _liveTranscript = true;

  /// The words heard so far, shown as a bubble while they are still being
  /// recognized. Empty when the live transcript is off.
  String get _liveWords =>
      _liveTranscript && _talking ? _talkHypothesis.trim() : '';

  /// The turn ended with nothing usable, or it could not run at all.
  bool _talkEmpty = false;
  bool _talkFailed = false;

  /// 回复自动朗读 — 默认开启（产品要求），右上可关。
  bool _readOut = true;

  /// The reply is being read out right now.
  ///
  /// The avatar shows it: a person who cannot hear the answer must still
  /// see that the assistant is talking.
  bool _speaking = false;

  /// 已上传待绑定的文档（下一句话一起发给 agent）。
  String _docDraftId = '';
  String _docName = '';
  bool _docUploading = false;

  /// The engines this page is set to use, and the one a turn really used.
  ///
  /// Null means "not decided yet": until the preferences and the models
  /// are read, the strip falls back to the engine's own default.
  AsrEngine? _prefAsr;
  TtsEngine? _prefTts;

  /// What the last turn was recognized by. The session knows this for
  /// sure, so it wins over the preference.
  AsrEngine? _runAsr;

  @override
  void initState() {
    super.initState();
    if (supportsVoiceInput && Platform.isAndroid) {
      // 先要一次录音权限：点麦克风时语音插件才串行申请权限，系统弹窗
      // 出现前界面毫无变化，看起来就是「点了没反应」。
      unawaited(_warmMic());
    }
    _engine = ref.read(voiceEngineProvider);
    // The Hub's push channel: it says when an upload was parsed or a
    // background job finished, so the phone does not have to ask.
    _realtime = ref.read(mobileRealtimeProvider);
    _realtimeSub = _realtime?.events.listen(_onRealtimeEvent);
    // The bot list is what an address is matched against. Reading it here
    // starts the load with the page, so the first question can already
    // name a bot.
    ref.read(botsProvider);
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      final pending = ref.read(pendingIdeaPromptProvider);
      if (pending != null && pending.trim().isNotEmpty) {
        ref.read(pendingIdeaPromptProvider.notifier).state = null;
        _inputCtrl.text = pending;
        _send();
      }
    });
    // Which engines are live: the strip at the top of the page must not
    // claim Kokoro when the model is not on the device yet.
    unawaited(_refreshLiveEngines());
    _talk = TalkGesture(now: () => AssistantScreen.debugTalkClock());
    _voice = VoiceSessionController(
      engine: _engine,
      toast: _toast,
      localeId: () => speechLocaleId(Localizations.localeOf(context)),
      onLocalModelNeeded: () {
        final hub = ref.read(sessionProvider).active?.hubUrl;
        unawaited(_engine.autoEnsure(hubBase: hub));
      },
      // Evaluated per use: autoEnsure may resetProbe and re-probe after this
      // page opened, and a captured bool would hide a recovered engine.
      nativeVoiceSupported: () => NativeVoice.usable,
      voiceInputSupported: _voiceSupported,
      messages: _voiceMessages,
      mode: VoiceSessionMode.dictation,
      sink: ComposerVoiceSink(controller: _inputCtrl),
      draftPrefix: () => _inputCtrl.text,
    )..onStateChanged = () {
        // The session knows which engine answered this turn; the strip
        // follows it instead of guessing.
        _runAsr = _voice.activeAsr;
        if (mounted) setState(() {});
      };
    AssistantScreen.debugVoiceSession = _voice;
    _lifecycle = AppLifecycleListener(
      onStateChange: (state) {
        final foreground =
            state == AppLifecycleState.resumed ||
            state == AppLifecycleState.inactive;
        if (!foreground) {
          if (_talking) {
            unawaited(_talkCancel());
          } else if (_voice.listening || _voice.busy) {
            unawaited(_voice.cancel());
          }
        }
      },
    );
    // The seam decides both: whether the page reads replies out at all and
    // whether it owns a system voice to read them with.
    if (widget.voiceOutputSupported ?? supportsVoiceOutput) {
      _tts = FlutterTts();
      // Constructor replaces the process-wide channel handler. Register
      // before any await so a reply still speaking on another page ends,
      // and this page keeps the wrapper around its own completion handler.
      noteSystemTtsReceiver(_tts!);
      unawaited(_tts!.setLanguage('zh-CN').then((_) {}).catchError((_) {}));
    }
    // The sessions live on the Hub, so the phone and the desktop share
    // one list. The mirror keeps the drawer usable when the Hub is out
    // of reach; a failure here must not block the page.
    //
    // After the first frame: a provider must not be written while the
    // widget tree is building.
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      unawaited(_bootstrapSessions());
    });
  }

  /// 首次点麦克风前就把录音权限要到手。speech_to_text.initialize 与
  /// record.hasPermission 都会自己申请，但助手页第一次点麦时这两步串行
  /// 等待，系统弹窗出现前界面完全没变化，看起来就是「无反应」。
  Future<void> _warmMic() async {
    try {
      await sharedRecorder().hasPermission();
    } on Object {
      // 权限插件不可用时交给点麦时的正式路径处理。
    }
  }

  @override
  void dispose() {
    _lifecycle?.dispose();
    _lifecycle = null;
    // 先作废会话再拆输入框：stop() 的迟到回调不能写已释放的 controller。
    _voice.dispose();
    _taskTimer?.cancel();
    _talkHoldTimer?.cancel();
    _talkElapsedTimer?.cancel();
    _realtimeSub?.cancel();
    _realtimeSub = null;
    // Nobody waits for a push anymore: the channel goes with the page
    // instead of staying open on a phone that is not asking anything.
    _realtime?.stop();
    _realtime = null;
    // The turns have to let go of their streams: the Hub would otherwise
    // keep working on answers nobody will read.
    final turn = _turn;
    if (turn != null) {
      turn.stopped = true;
      turn.backgroundTimer?.cancel();
      final subscription = turn.subscription;
      turn.subscription = null;
      if (subscription != null) unawaited(subscription.cancel());
      // The turn waits on this: cancelling the subscription does not
      // deliver onDone, so without it the await hangs for good and the
      // whole chain (state, handle, message) stays alive.
      if (!turn.done.isCompleted) turn.done.complete();
    }
    for (final task in _tasks) {
      task.deadlineTimer?.cancel();
      final handle = task.handle;
      if (handle == null) continue;
      handle.stopped = true;
      handle.backgroundTimer?.cancel();
      final subscription = handle.subscription;
      handle.subscription = null;
      if (subscription != null) unawaited(subscription.cancel());
      if (!handle.done.isCompleted) handle.done.complete();
    }
    _inputCtrl.dispose();
    _scrollCtrl.dispose();
    _tts?.stop();
    unawaited(_engine.stopSpeaking());
    super.dispose();
  }

  void _toast(String msg) {
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(msg)));
  }

  /// Jumps to the end of the transcript.
  ///
  /// One jump, and only one: this runs on every streamed token, and a
  /// reader who scrolls up while the answer is still coming would be
  /// fought for it.
  void _scrollToEnd() {
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (_scrollCtrl.hasClients) {
        _scrollCtrl.jumpTo(_scrollCtrl.position.maxScrollExtent);
      }
    });
  }

  /// Jumps to the end of the transcript and waits for the list to settle.
  ///
  /// The list measures its items lazily, so the extent it reports in the
  /// first frames is an estimate. The jump repeats while that estimate
  /// moves and stops when it settles — otherwise the transcript opens a
  /// few pixels short of its last turn. Only the history load needs this:
  /// a live turn grows the list one bubble at a time, and the reader is
  /// meant to follow it.
  void _scrollToEndSettled() {
    WidgetsBinding.instance.addPostFrameCallback((_) {
      double? last;
      var tries = 0;
      void jump() {
        if (!_scrollCtrl.hasClients) return;
        final max = _scrollCtrl.position.maxScrollExtent;
        _scrollCtrl.jumpTo(max);
        tries++;
        if (tries >= 5 || last == max) return;
        last = max;
        WidgetsBinding.instance.addPostFrameCallback((_) => jump());
      }
      jump();
    });
  }

  /// Whether older turns are still behind the ones on screen.
  bool _historyHasMore = false;

  /// The cursor for the next older page: the turns older than it.
  DateTime? _historyBefore;

  /// Whether an older page is on its way.
  bool _loadingHistory = false;

  /// How close to the top the reader has to be for the older turns to
  /// simply appear above them.
  ///
  /// The "load earlier" row sits at the top of the history, so a reader
  /// who tapped it was there. The row is about as tall as this slack:
  /// inside it, the new turns are what the reader wants to see.
  static const double _loadEarlierTopSlack = 56;

  List<Map<String, String>> _history() => [
    for (final m in _messages)
      if (!m.pending && !m.failed && m.text.trim().isNotEmpty)
        {'role': m.isUser ? 'user' : 'assistant', 'content': m.text},
  ].reversed.take(20).toList().reversed.toList();

  Future<void> _send({_BotTarget? target}) async {
    final S = context.S;
    final api = ref.read(assistantTurnProvider);
    final text = _inputCtrl.text.trim();
    if (api == null) return;
    if (text.isEmpty && _docDraftId.isEmpty) return;
    // 「让张三 帮我查天气」 asks that bot, not the assistant. The address
    // is not part of the question the bot reads.
    final route = target == null ? _resolveBotRoute(text) : null;
    final bot = target ??
        (route == null
            ? null
            : _BotTarget(id: route.bot.id, name: route.bot.title));
    final query = route != null
        ? route.query
        : (text.isEmpty ? S.assistantAttachQuery : text);
    // A turn is already running. The new question does not wait for it:
    // it becomes a background task, and one session can hold several.
    if (_busy) {
      await _startTask(api, query, bot: bot);
      return;
    }
    await _runTurnWith(api, query, bot: bot);
  }

  /// The bot a question is addressed to, if any.
  ///
  /// Only the person's own bots are targets: a name that is not one of
  /// them is just a word in the question.
  BotRoute? _resolveBotRoute(String text) {
    if (text.isEmpty) return null;
    return parseBotRoute(text, ref.read(botsProvider).bots);
  }

  /// Sends one turn with an explicit text.
  ///
  /// The words of a talk turn never pass through the composer, so they
  /// arrive here instead of through the input field.
  Future<void> _sendText(String text) async {
    // "继续" after a readback that stopped early means "keep reading", not
    // a new question. The words are short and the rest of the answer is
    // waiting — then the rest is spoken instead of sent to the agent.
    if (_readbackRemainder.isNotEmpty && isContinueReadingCue(text)) {
      await _speakRemainder();
      return;
    }
    final api = ref.read(assistantTurnProvider);
    if (api == null) return;
    // The spoken words are a question too — and they may be addressed to
    // a bot: 「让张三 帮我查天气」 says the same when it is spoken.
    final route = _resolveBotRoute(text);
    final bot = route == null
        ? null
        : _BotTarget(id: route.bot.id, name: route.bot.title);
    final query = route?.query ?? text;
    // It joins the background tasks when the assistant is still busy with
    // another one.
    if (_busy) {
      await _startTask(api, query, bot: bot);
      return;
    }
    await _runTurnWith(api, query, fromVoice: true, bot: bot);
  }

  /// Starts a question in the background.
  ///
  /// The Hub runs it as a job: the answer joins the conversation when it is
  /// done, and the card above the composer shows it until then.
  Future<void> _startTask(
    AssistantTurnSource api,
    String query, {
    _BotTarget? bot,
  }) async {
    final docId = _docDraftId;
    final docName = _docName;
    // Read before the first await: the task must run in the session it
    // was asked in.
    final sessionId = ref.read(assistantSessionsProvider).currentId;
    // The per-turn key. The same question asked again under the same key
    // is the same run, not a second one.
    final turnId = _uuid.v4();
    _inputCtrl.clear();
    final task = _AssistantTask(
      query: query,
      // The Hub gives a job six minutes; a task that outlives it is lost.
      deadline: DateTime.now().add(_backgroundDeadline),
      sessionId: sessionId,
    );
    setState(() {
      _docDraftId = '';
      _docName = '';
      _messages.add(
        _Msg(
          id: _uuid.v4(),
          isUser: true,
          text: query,
          attachment: docName,
          botId: bot?.id ?? '',
          botName: bot?.name ?? '',
        ),
      );
      _tasks.add(task);
    });
    _scrollToEnd();
    try {
      final job = await api.createJob(
        query: query,
        messages: _history(),
        documentId: docId,
        sessionId: sessionId,
        botId: bot?.id ?? '',
        clientMessageId: turnId,
      );
      if (!mounted) return;
      setState(() {
        task.jobId = job.jobId;
        task.status = job.status.isEmpty ? 'queued' : job.status;
      });
      _armTaskPoll();
      _syncRealtime();
    } on Object {
      if (!mounted) return;
      setState(() => _tasks.remove(task));
      _toast(context.S.asstAnswerFailed);
      _syncRealtime();
    }
  }

  /// The Hub pushed something about one of our jobs.
  void _onRealtimeEvent(RealtimeEvent event) {
    if (!mounted) return;
    if (event.type != 'assistant_job') return;
    final jobId = event.taskId;
    if (jobId.isEmpty) return;
    _AssistantTask? found;
    for (final task in _tasks) {
      if (task.jobId == jobId) {
        found = task;
        break;
      }
    }
    if (found == null) return;
    final task = found;
    final status = (event.data['status'] ?? '').toString().trim();
    if (status == 'ready') {
      // The Hub says the job is done: fetch the answer once.
      unawaited(_landJobTask(task));
      return;
    }
    setState(() {
      if (status.isNotEmpty) task.status = status;
    });
  }

  /// Fetches the answer of a job the Hub said was ready.
  Future<void> _landJobTask(_AssistantTask task) async {
    if (task.landing) return;
    task.landing = true;
    final api = ref.read(assistantTurnProvider);
    if (api == null || task.jobId.isEmpty) {
      task.landing = false;
      return;
    }
    try {
      final job = await api.getJob(task.jobId);
      if (!mounted) return;
      if (job.isReady) {
        _landTask(task, job.answer);
      } else if (job.isFailed) {
        setState(() => _tasks.remove(task));
        _toast(job.message.isEmpty ? context.S.asstAnswerFailed : job.message);
        _syncRealtime();
      }
    } on Object {
      // The poll still watches the task.
    } finally {
      task.landing = false;
    }
  }

  /// Opens the realtime channel while this page has something to wait for.
  ///
  /// A push channel nobody waits on is just a socket: the phone closes it
  /// again.
  void _syncRealtime() {
    // The same channel this page listens on: a push that goes to another
    // instance is a push nobody hears.
    final realtime = _realtime;
    if (realtime == null) return;
    final waiting = _docUploading || _tasks.any((t) => t.isActive);
    if (waiting) {
      realtime.start();
    } else {
      realtime.stop();
    }
  }

  /// Polls the background tasks.
  ///
  /// One timer for all of them: the Hub runs the work, the phone only
  /// watches how far it got.
  void _armTaskPoll() {
    _taskTimer ??= Timer.periodic(
      const Duration(seconds: 2),
      (_) => unawaited(_pollTasks()),
    );
  }

  void _stopTaskPoll() {
    _taskTimer?.cancel();
    _taskTimer = null;
  }

  Future<void> _pollTasks() async {
    final api = ref.read(assistantTurnProvider);
    if (api == null) return;
    // A live task is not a Hub job: it is still on its stream, so
    // there is nothing to poll for.
    final running = [for (final t in _tasks) if (t.isActive && !t.live) t];
    if (running.isEmpty) {
      _stopTaskPoll();
      return;
    }
    for (final task in running) {
      if (task.jobId.isEmpty) continue;
      final AgentJob job;
      try {
        job = await api.getJob(task.jobId);
      } on Object {
        // The next tick tries again: one failed poll is not a failed task.
        task.failures++;
        if (task.failures >= 3 || DateTime.now().isAfter(task.deadline)) {
          _dropTask(task);
        }
        continue;
      }
      if (!mounted) return;
      if (job.isReady) {
        _landTask(task, job.answer);
        continue;
      }
      if (job.isFailed) {
        setState(() => _tasks.remove(task));
        _toast(job.message.isEmpty ? context.S.asstAnswerFailed : job.message);
        continue;
      }
      setState(() {
        task.status = job.status;
      });
    }
  }

  /// The task is gone: the Hub lost it or it outlived its deadline.
  void _dropTask(_AssistantTask task) {
    // A live task is the turn itself: the stream has to go with it, or
    // the Hub keeps working for an answer nobody will read.
    final handle = task.handle;
    if (handle != null) {
      handle.stopped = true;
      final subscription = handle.subscription;
      handle.subscription = null;
      if (subscription != null) unawaited(subscription.cancel());
      if (!handle.done.isCompleted) handle.done.complete();
    }
    task.deadlineTimer?.cancel();
    if (!mounted) return;
    setState(() => _tasks.remove(task));
    _toast(context.S.asstTaskLost);
    if (_tasks.every((t) => !t.isActive)) _stopTaskPoll();
    _syncRealtime();
  }

  /// The task is done: its answer joins the conversation.
  ///
  /// The answer of a turn that ran in the foreground belongs where its
  /// question was asked; the answer of a job task joins the end.
  void _landTask(_AssistantTask task, String answer, {_Msg? msg}) {
    // The task is gone: the answer already landed (the push and the poll
    // can both see it).
    if (!_tasks.contains(task)) return;
    final bubble = msg ?? _Msg(id: _uuid.v4(), isUser: false, text: answer);
    task.deadlineTimer?.cancel();
    if (!mounted) return;
    final here = _taskBelongsHere(task);
    setState(() {
      _tasks.remove(task);
      // The answer belongs to the session the question was asked in. When
      // the person has moved to another session since, the Hub recorded
      // it there — putting it into the conversation on screen would put
      // it in the wrong place.
      if (here) _insertAt(task.place, bubble);
    });
    if (here) _scrollToEnd();
    if (_tasks.every((t) => !t.isActive)) _stopTaskPoll();
    _syncRealtime();
  }

  /// Whether the answer of a task belongs to the conversation on screen.
  bool _taskBelongsHere(_AssistantTask task) {
    if (task.sessionId.isEmpty) return true;
    return task.sessionId == ref.read(assistantSessionsProvider).currentId;
  }

  /// Puts a bubble where its question was asked.
  void _insertAt(int place, _Msg bubble) {
    if (place >= 0 && place <= _messages.length) {
      _messages.insert(place, bubble);
    } else {
      _messages.add(bubble);
    }
  }

  /// The background task failed: the card leaves the strip.
  void _failTask(_AssistantTask task, String message) {
    task.deadlineTimer?.cancel();
    if (!mounted) return;
    setState(() => _tasks.remove(task));
    _toast(message.isEmpty ? context.S.asstAnswerFailed : message);
    if (_tasks.every((t) => !t.isActive)) _stopTaskPoll();
    _syncRealtime();
  }

  /// Stops one background task. The others keep running.
  Future<void> _cancelTask(_AssistantTask task) async {
    final api = ref.read(assistantTurnProvider);
    if (api == null) return;
    if (task.live) {
      // A live task is the turn itself: the stream is what has to stop.
      _stopLiveTask(task);
      return;
    }
    if (task.jobId.isEmpty) return;
    try {
      await api.cancelJob(task.jobId);
    } on Object {
      // The task is gone anyway; the card leaves the strip either way.
    }
    if (!mounted) return;
    setState(() => _tasks.remove(task));
    _toast(context.S.asstTaskCancelled);
    if (_tasks.every((t) => !t.isActive)) _stopTaskPoll();
    _syncRealtime();
  }

  /// A turn that runs too long moves to the background.
  ///
  /// The person does not have to wait for it: the answer joins the
  /// conversation when it is done, and the card above the composer shows
  /// it until then. Only a turn that has not started its answer yet
  /// moves — a turn that is already writing needs no second surface.
  void _demoteTurn(_TurnHandle handle) {
    if (!mounted) return;
    if (handle.stopped || handle.done.isCompleted) return;
    if (!identical(_turn, handle)) return;
    if (handle.msg.text.trim().isNotEmpty) return;
    final task = _AssistantTask(
      query: handle.query,
      deadline: DateTime.now().add(_backgroundDeadline),
      sessionId: handle.sessionId,
      live: true,
    )
      // A live task is not waiting for its turn: it is running.
      ..status = 'running'
      ..handle = handle;
    handle.task = task;
    setState(() {
      // The answer has a place of its own in the conversation: the card
      // carries it until it is done.
      task.place = _messages.indexOf(handle.msg);
      _messages.remove(handle.msg);
      _tasks.add(task);
      // The composer is free again: the person can ask the next question
      // while this one runs.
      _busy = false;
      _turn = null;
    });
    // A task that never comes back must not keep its card forever.
    task.deadlineTimer = Timer(
      task.deadline.difference(DateTime.now()),
      () => _dropTask(task),
    );
  }

  /// Stops the turn that runs in the foreground.
  ///
  /// The stream is cancelled, so the connection closes and the Hub stops
  /// the turn on its side. The answer is not read out, and the turn does
  /// not come back as a background task.
  Future<void> _stopForegroundTurn() async {
    final handle = _turn;
    if (handle == null) return;
    handle.stopped = true;
    handle.stoppedByUser = true;
    final subscription = handle.subscription;
    handle.subscription = null;
    if (subscription != null) {
      // Cancelling the subscription closes the connection. The Hub reads
      // the request context and gives up on the turn.
      //
      // The cancel is not awaited: a subscription only finishes its
      // cancel when the stream is closed, and the turn must not wait
      // for that. Closing the connection is what matters, and that
      // happens right away.
      unawaited(subscription.cancel());
    }
    // A turn that fell back to a job is stopped on the Hub as well.
    if (handle.jobId.isNotEmpty) {
      final api = ref.read(assistantTurnProvider);
      if (api != null) {
        try {
          await api.cancelJob(handle.jobId);
        } on Object {
          // The job is gone anyway.
        }
      }
    }
    if (!handle.done.isCompleted) handle.done.complete();
    if (!mounted) return;
    setState(() {
      handle.msg.pending = false;
      handle.msg.cancelled = true;
      _busy = false;
      _turn = null;
    });
  }

  /// Stops a background turn that is still on its stream.
  void _stopLiveTask(_AssistantTask task) {
    final handle = task.handle;
    if (handle != null) {
      handle.stopped = true;
      handle.stoppedByUser = true;
      final subscription = handle.subscription;
      handle.subscription = null;
      if (subscription != null) unawaited(subscription.cancel());
      if (!handle.done.isCompleted) handle.done.complete();
    }
    task.deadlineTimer?.cancel();
    if (!mounted) return;
    setState(() {
      _tasks.remove(task);
      // The question stays in the conversation; the answer says it was
      // stopped — where the question was asked.
      _insertAt(task.place, _Msg(id: _uuid.v4(), isUser: false, cancelled: true));
    });
    if (_tasks.every((t) => !t.isActive)) _stopTaskPoll();
    _syncRealtime();
  }

  /// One turn: the composer text, the staged attachment and the session
  /// it belongs to are read once, before the first await.
  Future<void> _runTurnWith(
    AssistantTurnSource api,
    String query, {
    bool fromVoice = false,
    _BotTarget? bot,
  }) async {
    final docId = _docDraftId;
    final docName = _docName;
    // Read before the first await: `ref` is unusable once the widget is
    // gone, and the turn must land in the session it started in.
    final sessionId = ref.read(assistantSessionsProvider).currentId;
    // The per-turn key. A phone that falls back from the stream route to
    // the job route asks the same question under the same key, so the
    // work is not done twice.
    final turnId = _uuid.v4();
    _inputCtrl.clear();
    final pending = _Msg(
      id: _uuid.v4(),
      isUser: false,
      pending: true,
      fromVoice: fromVoice,
    );
    setState(() {
      _busy = true;
      _docDraftId = '';
      _docName = '';
      _messages.add(
        _Msg(
          id: _uuid.v4(),
          isUser: true,
          text: query,
          attachment: docName,
          fromVoice: fromVoice,
          botId: bot?.id ?? '',
          botName: bot?.name ?? '',
        ),
      );
      _messages.add(pending);
    });
    _scrollToEnd();
    final handle = _TurnHandle(
      msg: pending,
      query: query,
      sessionId: sessionId,
    );
    _turn = handle;
    try {
      await _runTurn(api, handle, query, docId, sessionId,
          bot: bot, clientMessageId: turnId);
    } on Object catch (error) {
      if (!mounted) return;
      // A turn the person stopped does not fail: it was stopped.
      if (handle.stopped) return;
      setState(() {
        pending.pending = false;
        pending.failed = true;
        pending.error = error.toString();
      });
    } finally {
      // The turn may have moved to the background: then another turn is
      // the one in the foreground, and this one must not touch it.
      if (mounted && identical(_turn, handle)) {
        setState(() => _busy = false);
        _scrollToEnd();
        _turn = null;
      }
      // The Hub recorded the turn: the session carries a new message
      // count and a newer timestamp now.
      unawaited(_refreshSessions());
    }
  }

  /// Runs one turn over server-sent events.
  ///
  /// The Hub pushes the answer while it is written, so the first word lands
  /// on screen right away instead of after the whole answer is done. The
  /// sources arrive on the same stream; the tool frames arrive too and are
  /// deliberately ignored — see [_applyEvent].
  Future<void> _runTurn(
    AssistantTurnSource api,
    _TurnHandle handle,
    String query,
    String docId,
    String sessionId, {
    _BotTarget? bot,
    String clientMessageId = '',
  }) async {
    final pending = handle.msg;
    final subscription = api
        .streamAnswer(
          query: query,
          messages: _history(),
          documentId: docId,
          sessionId: sessionId,
          botId: bot?.id ?? '',
          clientMessageId: clientMessageId,
        )
        .listen(
      (event) => _applyEvent(handle, event),
      onError: (Object error, StackTrace _) => handle.error = error,
      onDone: () {
        if (!handle.done.isCompleted) handle.done.complete();
      },
    );
    handle.subscription = subscription;
    // A turn that runs too long does not hold the person hostage: it
    // moves to the background, and its answer joins the conversation
    // when it is done.
    handle.backgroundTimer = Timer(
      AssistantScreen.debugBackgroundAfter,
      () => _demoteTurn(handle),
    );
    await handle.done.future;
    handle.backgroundTimer?.cancel();
    handle.backgroundTimer = null;
    if (handle.stopped) {
      // The turn was stopped: the bubble says so, and nothing is read
      // out. It never comes back as a background job.
      return;
    }
    final error = handle.error;
    if (error != null) {
      if (!handle.sawAnything) {
        // Nothing arrived at all: the Hub may not have the streaming route.
        // Once anything arrived the Hub is already running the turn, and a
        // second one would ask the same question twice.
        await _runJobTurn(api, handle, query, docId, sessionId,
            bot: bot, clientMessageId: clientMessageId);
        return;
      }
      if (!mounted) return;
      setState(() {
        pending.pending = false;
        pending.failed = true;
        pending.error = error.toString();
      });
      return;
    }
    if (!mounted) return;
    setState(() {
      pending.pending = false;
      if (pending.text.trim().isEmpty && !pending.failed) {
        pending.failed = true;
        pending.error = context.S.asstAnswerFailed;
      }
    });
    final task = handle.task;
    if (task != null) {
      // The turn moved to the background: the answer joins the
      // conversation now, and the card leaves the strip.
      if (pending.failed) {
        _failTask(task, pending.error);
      } else {
        _landTask(task, pending.text, msg: pending);
      }
      return;
    }
    if (!pending.failed) _speakOnce(pending);
  }

  /// One event of the running turn.
  void _applyEvent(_TurnHandle handle, AssistantEvent event) {
    if (!mounted) return;
    final pending = handle.msg;
    handle.sawAnything = true;
    if (event is AssistantMeta) {
      setState(() => pending.sources = event.citations);
    } else if (event is AssistantDelta) {
      if (handle.task != null) {
        // The turn moved to the background: its answer is not on the
        // page any more, it joins the conversation when it lands.
        // Rebuilding the transcript for every token would fight the
        // reader for the scroll position, and the text is not on the
        // page to be read anyway.
        pending.text += event.text;
      } else {
        setState(() => pending.text += event.text);
        _scrollToEnd();
      }
    } else if (event is AssistantDone) {
      setState(() {
        pending.pending = false;
        if (event.answer.trim().isNotEmpty) pending.text = event.answer;
        if (event.citations.isNotEmpty) pending.sources = event.citations;
      });
    } else if (event is AssistantError) {
      setState(() {
        pending.pending = false;
        pending.failed = true;
        pending.error = event.message.isEmpty
            ? context.S.asstAnswerFailed
            : event.message;
      });
    }
  }

  /// The job endpoint: the same agent, answered in one piece.
  ///
  /// Kept for a Hub without the streaming route, and for the paths that
  /// still need a background job.
  Future<void> _runJobTurn(
    AssistantTurnSource api,
    _TurnHandle handle,
    String query,
    String docId,
    String sessionId, {
    _BotTarget? bot,
    String clientMessageId = '',
  }) async {
    final pending = handle.msg;
    var job = await api.createJob(
      query: query,
      messages: _history(),
      documentId: docId,
      sessionId: sessionId,
      botId: bot?.id ?? '',
      clientMessageId: clientMessageId,
    );
    handle.jobId = job.jobId;
    // The person stopped the turn while the job was on its way: the job
    // has to stop too, or it keeps running on the Hub with nobody
    // waiting for it.
    if (handle.stopped) {
      try {
        await api.cancelJob(job.jobId);
      } on Object {
        // The job is gone anyway.
      }
      return;
    }
    final deadline = DateTime.now().add(_pollDeadline);
    while (job.isActive && DateTime.now().isBefore(deadline)) {
      await Future<void>.delayed(_pollInterval);
      if (!mounted) return;
      // The person stopped the turn: the job on the Hub is stopped too.
      if (handle.stopped) return;
      job = await api.getJob(job.jobId);
      if (!mounted || !pending.pending) break;
    }
    if (!mounted) return;
    if (handle.stopped) return;
    setState(() {
      pending.pending = false;
      if (job.isReady && job.answer.trim().isNotEmpty) {
        pending.text = job.answer;
      } else {
        pending.failed = true;
        pending.error = job.isFailed
            ? (job.message.isNotEmpty
                  ? job.message
                  : context.S.asstAnswerFailed)
            : context.S.asstAnswerTimeout;
      }
    });
    if (!pending.failed) _speakOnce(pending);
  }

  void _retry(_Msg failed) {
    final i = _messages.indexOf(failed);
    String query = '';
    String botId = '';
    String botName = '';
    for (var j = i - 1; j >= 0; j--) {
      if (_messages[j].isUser) {
        query = _messages[j].text;
        botId = _messages[j].botId;
        botName = _messages[j].botName;
        break;
      }
    }
    if (query.isEmpty || _busy) return;
    setState(() => _messages.remove(failed));
    _inputCtrl.text = query;
    // The retry keeps the bot the question was addressed to: the address
    // is gone from the bubble text, the target is on the turn.
    _send(
      target: botId.isEmpty ? null : _BotTarget(id: botId, name: botName),
    );
  }

  // ---- 附件：拍照/相册/文件 → 上传 → 绑定到下一轮提问 ----

  Future<void> _attach() async {
    if (_busy || _docUploading) return;
    final choice = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (context) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            ListTile(
              leading: const Icon(Icons.photo_camera_outlined),
              title: Text(context.S.chatAttachCamera),
              onTap: () => Navigator.of(context).pop('camera'),
            ),
            ListTile(
              leading: const Icon(Icons.photo_library_outlined),
              title: Text(context.S.chatAttachGallery),
              onTap: () => Navigator.of(context).pop('gallery'),
            ),
            ListTile(
              leading: const Icon(Icons.attach_file),
              title: Text(context.S.chatAttachFile),
              onTap: () => Navigator.of(context).pop('file'),
            ),
            const SizedBox(height: 8),
          ],
        ),
      ),
    );
    if (choice == null || !mounted) return;
    String? path;
    String? name;
    if (choice == 'camera' || choice == 'gallery') {
      final xfile = await ImagePicker().pickImage(
        source: choice == 'camera' ? ImageSource.camera : ImageSource.gallery,
        maxWidth: 2048,
        maxHeight: 2048,
        imageQuality: 85,
      );
      if (xfile == null) return;
      path = xfile.path;
      name = xfile.name;
    } else {
      final picked = await FilePicker.pickFiles();
      if (picked.isEmpty) return;
      path = picked.first.path;
      name = picked.first.name;
    }
    if (path == null || !mounted) return;
    await _uploadAndBind(path, name);
  }

  Future<void> _uploadAndBind(String path, String name) async {
    final S = context.S;
    final api = ref.read(assistantApiProvider);
    if (api == null) return;
    setState(() {
      _docUploading = true;
      _docName = name;
    });
    try {
      final uploaded = await api.uploadDocument(path);
      // The Hub pushes the parsed draft over the realtime channel: the
      // answer comes when it is done. The poll stays as the net for a
      // channel that is not up.
      final task = await waitForDocumentUpload(
        uploaded,
        poll: api.getUploadTask,
        realtime: ref.read(mobileRealtimeProvider),
      );
      if (!mounted) return;
      if (task.isReady && task.draftId.isNotEmpty) {
        setState(() => _docDraftId = task.draftId);
        _toast(S.asstAttached(name));
      } else {
        _toast(task.isFailed ? S.asstAttachFailed : S.asstAttachTimeout);
      }
    } on Object catch (error) {
      _toast(S.asstAttachUploadFailed(error.toString()));
    } finally {
      if (mounted) {
        setState(() => _docUploading = false);
        _syncRealtime();
      }
    }
  }

  // ---- 语音输入：统一由 core/voice_session.dart 的 VoiceSessionController 承担 ----

  /// Toast wording for this page, read at each use so a language change
  /// needs no new controller.
  DictationMessages _voiceMessages() {
    final S = context.S;
    return DictationMessages(
      missingEngine: S.vsEngineMissing,
      missingEngineWith: S.chatAsrFailedWith,
      downloading: S.chatAsrUnavailableDownloading,
      notHeard: S.chatNotHeard,
      tooShortWith: S.chatAudioTooShort,
      transcribeFailed: S.chatAsrFailed,
      transcribeFailedWith: S.chatAsrFailedWith,
      micPermission: S.chatMicPermissionDenied,
      micOpenFailed: S.chatMicOpenFailed,
    );
  }

  // ---- 语音播报：默认开，Kokoro → 系统 TTS 兜底 ----

  /// Reads the voice preferences and asks the engine which local engines
  /// can run right now.
  ///
  /// The strip at the top of the page must not claim Kokoro when the
  /// model is missing: the readback would fall back to the system voice
  /// and the label would be a lie.
  Future<void> _refreshLiveEngines() async {
    await _engine.ensurePrefs();
    final kokoro = await _engine.useKokoro;
    final localAsr =
        _engine.asrEngine == AsrEngine.local && await _engine.localAsrReady();
    if (!mounted) return;
    setState(() {
      _prefTts = kokoro ? TtsEngine.kokoro : TtsEngine.system;
      _prefAsr = localAsr ? AsrEngine.local : AsrEngine.system;
    });
  }


  Future<void> _speakOnce(_Msg m) async {
    final canSpeak = widget.voiceOutputSupported ?? supportsVoiceOutput;
    if (!_readOut || !canSpeak || _spoken.contains(m.id)) return;
    _spoken.add(m.id);
    if (mounted) setState(() => _speaking = true);
    // 分段队列：边合成边播，第一段出声不再等整段合成完。
    await speakReplyReadback(
      _engine,
      _readbackText(m),
      onDone: () {
        if (mounted) setState(() => _speaking = false);
      },
      systemTts: () => _tts,
      // A reply that is heard rather than read is read out whole; one that
      // lands on a screen the person is looking at is summarized.
      scope: m.fromVoice ? SpeechScope.voice : SpeechScope.screen,
      onRemainder: (rest) => _readbackRemainder = rest,
    );
    // Kokoro may have failed and fallen back to the system voice; the
    // strip follows what really read the reply.
    unawaited(_refreshLiveEngines());
    if (mounted) setState(() => _speaking = false);
  }

  /// Speaks the part of the last answer that did not fit.
  ///
  /// The readback asked "shall I keep reading?" — this is the answer to it.
  /// What does not fit again waits for the next time.
  Future<void> _speakRemainder() async {
    final remainder = _readbackRemainder;
    _readbackRemainder = '';
    if (remainder.trim().isEmpty) return;
    if (mounted) setState(() => _speaking = true);
    await speakReplyReadback(
      _engine,
      remainder,
      onDone: () {
        if (mounted) setState(() => _speaking = false);
      },
      systemTts: () => _tts,
      scope: SpeechScope.voice,
      onRemainder: (rest) => _readbackRemainder = rest,
    );
    if (mounted) setState(() => _speaking = false);
  }

  /// The spoken text names the sources: an answer read out without them
  /// sounds like a guess.
  String _readbackText(_Msg m) {
    if (m.sources.isEmpty) return m.text;
    final domains = <String>[];
    for (final s in m.sources) {
      final domain = s.domain;
      if (domain.isEmpty || domains.contains(domain)) continue;
      domains.add(domain);
      if (domains.length >= 2) break;
    }
    if (domains.isEmpty) return m.text;
    final separator = Localizations.localeOf(context).languageCode == 'zh'
        ? '、'
        : ', ';
    final intro = context.S.asstSpeakSources(domains.join(separator));
    return '$intro${m.text}';
  }

  // ---- 对讲：按住说话，松手即发送；上滑取消；朗读中可打断 ----

  /// The sink of a hold-to-talk turn.
  ///
  /// The live hypothesis never reaches the composer — the person is
  /// talking, not typing. It is shown as a line above the composer, and
  /// the words themselves are sent when the finger goes up.
  late final TalkVoiceSink _talkSink = TalkVoiceSink(
    onHypothesis: _onTalkHypothesis,
    onWords: _onTalkWords,
    onEmpty: _onTalkEmpty,
    onFailed: _onTalkFailed,
  );

  void _onTalkHypothesis(String words) {
    if (!mounted) return;
    final appears = _talkHypothesis.isEmpty;
    setState(() {
      _talkHypothesis = words;
      // The hypothesis is the best guess of what was said: a release
      // before the final result sends it rather than nothing.
      _talkWords = words;
    });
    // The live words are the newest thing on the page and they sit at the
    // bottom, so the page follows them — but only when the person was
    // already at the bottom (otherwise they are reading something else on
    // purpose).
    if (appears || _atBottom) _scrollToEnd();
  }

  /// Whether the transcript is scrolled to the bottom.
  bool get _atBottom {
    if (!_scrollCtrl.hasClients) return true;
    final pos = _scrollCtrl.position;
    return pos.maxScrollExtent - pos.pixels < 48;
  }

  void _onTalkWords(String words) {
    if (!mounted) return;
    setState(() => _talkWords = words);
  }

  void _onTalkEmpty() {
    if (!mounted) return;
    // The turn reported nothing usable. It is reported to the person
    // when the turn ends, not here: the finger may still be down and
    // the words may already have arrived.
    setState(() => _talkEmpty = true);
  }

  void _onTalkFailed() {
    if (!mounted) return;
    // The controller already said why (no engine, no permission).
    setState(() {
      _talkFailed = true;
      _talkEmpty = false;
    });
  }

  /// The finger went down on the mic.
  Future<void> _talkStart() async {
    // A turn is already running or finalizing: a second press must not restart it.
    if (_busy || _talking || _talkFinalizing || _voice.recognizing) return;
    FocusScope.of(context).unfocus();
    // Barge-in: a reply that is still being read out has to stop the
    // moment the person starts talking.
    _tts?.stop();
    unawaited(_engine.stopSpeaking());
    _talking = true;
    // The talk ball appears once the press is a hold, not on the first
    // touch: a quick tap (the words land in the composer) must not flash
    // a 96px ball for a third of a second.
    _talkHeld = false;
    _talkElapsed = Duration.zero;
    _talkHoldTimer?.cancel();
    _talkElapsedTimer?.cancel();
    _talkHoldTimer = Timer(_talk.holdDuration, () {
      if (!mounted || !_talking) return;
      setState(() => _talkHeld = true);
      _talkElapsedTimer?.cancel();
      _talkElapsedTimer = Timer.periodic(const Duration(seconds: 1), (_) {
        if (!mounted || !_talkHeld) return;
        setState(() => _talkElapsed += const Duration(seconds: 1));
      });
    });
    _talkEmpty = false;
    _talkFailed = false;
    _talkHypothesis = '';
    _talkWords = '';
    // The gesture starts here: without it every release would read as
    // a tap and the words would never be sent.
    _talk.start();
    _voice.holdToTalk = true;
    _voice.mode = VoiceSessionMode.talk;
    _voice.sink = _talkSink;
    // The voice settings sheet can turn the live transcript off while this
    // page is alive, so the choice is read when the turn starts — and the
    // preferences are read first, or a turn that starts before the page
    // settled would use the default.
    await _engine.ensurePrefs();
    // Finger may have been lifted or cancelled while prefs loaded; never
    // start a zombie microphone session after release.
    if (!mounted || !_talking) return;
    _liveTranscript = _engine.liveTranscript;
    setState(() {});
    await _voice.start();
  }

  /// The finger moved on the mic: sliding up arms the cancel.
  void _talkMove(double upward) {
    if (!_talking) return;
    final wasArmed = _talk.cancelArmed;
    _talk.move(-upward);
    // The page only rebuilds when the cancel actually flips. A finger
    // sliding on the mic sends move events at frame rate, and rebuilding
    // the whole transcript for each of them is wasted work.
    if (_talk.cancelArmed != wasArmed && mounted) {
      setState(() {});
    }
  }

  /// The finger went up: the turn is over.
  Future<void> _talkEnd() async {
    if (!_talking) return;
    _talking = false;
    final wasHeld = _talkHeld;
    _talkHeld = false;
    _voice.holdToTalk = false;
    _talkHoldTimer?.cancel();
    _talkElapsedTimer?.cancel();
    _talkElapsed = Duration.zero;
    final outcome = _talk.end();
    switch (outcome) {
      case TalkPressOutcome.cancelled:
        _talkFinalizing = false;
        if (mounted) setState(() {});
        final cancelled = context.S.talkTurnCancelled;
        await _voice.cancel();
        _resetTalk();
        _toast(cancelled);
      case TalkPressOutcome.hold:
        _talkFinalizing = wasHeld;
        if (mounted) setState(() {});
        try {
          await _voice.stop();
          if (!mounted) return;
          _finishTalk(send: true);
        } finally {
          _talkFinalizing = false;
        }
      case TalkPressOutcome.tap:
        _talkFinalizing = false;
        if (mounted) setState(() {});
        await _voice.stop();
        if (!mounted) return;
        _finishTalk(send: false);
    }
    if (mounted) setState(() {});
  }

  /// The pointer was cancelled: the turn is dropped.
  Future<void> _talkCancel() async {
    if (!_talking) return;
    _talking = false;
    _talkHeld = false;
    _talkFinalizing = false;
    _voice.holdToTalk = false;
    _talkHoldTimer?.cancel();
    _talkElapsedTimer?.cancel();
    _talkElapsed = Duration.zero;
    _talk.abort();
    await _voice.cancel();
    _resetTalk();
    if (mounted) setState(() {});
  }

  /// Ends the turn: a held press sends the words, a quick tap drops them
  /// into the composer so the person can still edit them.
  void _finishTalk({required bool send}) {
    final words = _talkWords.trim();
    final empty = _talkEmpty;
    final failed = _talkFailed;
    _resetTalk();
    if (words.isEmpty) {
      if (empty && !failed) _toast(context.S.chatNotHeard);
      return;
    }
    if (!send) {
      _inputCtrl.value = TextEditingValue(
        text: words,
        selection: TextSelection.collapsed(offset: words.length),
      );
      return;
    }
    unawaited(_sendText(words));
  }

  void _resetTalk() {
    _talkHypothesis = '';
    _talkWords = '';
    _talkEmpty = false;
    _talkFailed = false;
  }

  /// The one line above the composer.
  ///
  /// While the person talks it shows what was heard; what releasing
  /// the button will do is on the talk ball. Otherwise it keeps the
  /// engine line.
  String? _listenStatus() {
    if (_talking) {
      // The talk ball carries the 'what releasing will do' line; this
      // line only carries the words being heard — and only when the
      // live transcript is off (with it on, the words are already a
      // bubble in the chat).
      if (!_liveTranscript && _talkHypothesis.isNotEmpty) {
        return _talkHypothesis;
      }
      return null;
    }
    return _voice.statusText(
      listenSystem: context.S.chatListenSystem,
      listenLocal: context.S.chatListenLocal,
      recognizingSystem: context.S.chatRecognizingSystem,
      recognizingLocal: context.S.chatRecognizingLocal,
      preparing: context.S.chatPreparingModel,
    );
  }

  /// What the assistant is doing right now.
  ///
  /// The avatar carries it: three states, no line to read.
  AssistantAvatarState get _avatarState {
    if (_talking || _voice.listening) return AssistantAvatarState.listening;
    if (_speaking) return AssistantAvatarState.speaking;
    if (_busy) return AssistantAvatarState.thinking;
    return AssistantAvatarState.idle;
  }

  // ---- 会话：列表、切换、新建、重命名、删除 ----

  /// Loads the session list, then the history of the session in view.
  Future<void> _bootstrapSessions() async {
    await _refreshSessions();
    if (!mounted) return;
    await _loadSessionMessages(ref.read(assistantSessionsProvider).currentId);
  }

  /// Re-reads the session list: counts, titles and timestamps.
  Future<void> _refreshSessions() async {
    if (!mounted) return;
    await ref.read(assistantSessionsProvider.notifier).refresh();
  }

  /// Replaces the message list with the stored turns of one session.
  ///
  /// The Hub answers with the newest page; the turns before it wait for
  /// the "加载更早" tap. The page itself comes oldest first, so one page is
  /// already in reading order — the older pages are prepended in front of
  /// it, never appended behind it.
  Future<void> _loadSessionMessages(String sessionId) async {
    if (_busy) return;
    final api = ref.read(assistantSessionSourceProvider);
    if (api == null) return;
    try {
      final result = await api.listMessages(
        sessionId,
        limit: _historyPageSize,
      );
      if (!mounted) return;
      // A turn started while the history was loading: the live turn owns
      // the screen, and replacing it with the stored turns would drop it.
      if (_busy) return;
      setState(() {
        _messages
          ..clear()
          ..addAll([
            for (final turn in result.messages)
              _Msg(
                id: turn.id,
                isUser: turn.isUser,
                text: turn.text,
                sources: turn.sources,
                botId: turn.botId,
                botName: turn.botName,
              ),
          ]);
        _spoken.clear();
        _historyHasMore = result.hasMore;
        _historyBefore = result.messages.isEmpty
            ? null
            : result.messages.first.createdAt;
      });
      // A chat opens at the newest turn: the person came back for the last
      // answer, not for the first one.
      if (result.messages.isNotEmpty) _scrollToEndSettled();
    } on Object {
      // The Hub is out of reach: keep what is on screen. The turn that is
      // running still works, it just cannot be written into a history.
    }
  }

  /// Loads the turns before the oldest one on screen.
  ///
  /// The page is prepended, so the list grows upwards. A person sitting at
  /// the top sees exactly what they asked for; one reading further down
  /// keeps their place.
  Future<void> _loadEarlierMessages() async {
    if (_loadingHistory || !_historyHasMore) return;
    final before = _historyBefore;
    if (before == null) return;
    final api = ref.read(assistantSessionSourceProvider);
    if (api == null) return;
    final sessionId = ref.read(assistantSessionsProvider).currentId;
    setState(() {
      _loadingHistory = true;
    });
    try {
      final result = await api.listMessages(
        sessionId,
        limit: _historyPageSize,
        before: before,
      );
      if (!mounted) return;
      // The person switched sessions while the page was on its way: those
      // turns belong to another conversation. The flag has to go back, or
      // the new session's button stays disabled.
      if (ref.read(assistantSessionsProvider).currentId != sessionId) {
        setState(() {
          _loadingHistory = false;
        });
        return;
      }
      final known = {for (final m in _messages) m.id};
      final older = [
        for (final turn in result.messages)
          if (known.add(turn.id)) turn,
      ];
      // The reader was at the top: the turns they asked for are now the
      // topmost ones, so the viewport stays where it is and they see
      // them. Only a reader who moved away needs their place kept.
      final atTop = !_scrollCtrl.hasClients ||
          _scrollCtrl.position.pixels <= _loadEarlierTopSlack;
      final previousMax = _scrollCtrl.hasClients
          ? _scrollCtrl.position.maxScrollExtent
          : 0.0;
      setState(() {
        _messages.insertAll(0, [
          for (final turn in older)
            _Msg(
              id: turn.id,
              isUser: turn.isUser,
              text: turn.text,
              sources: turn.sources,
            ),
        ]);
        // A page that brought nothing new means the end of the history.
        _historyHasMore = result.hasMore && older.isNotEmpty;
        if (older.isNotEmpty) {
          _historyBefore = result.messages.first.createdAt;
        }
        _loadingHistory = false;
      });
      if (atTop) return;
      // The list grew upwards: keep the place of a person who was reading
      // further down.
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (!_scrollCtrl.hasClients) return;
        final delta = _scrollCtrl.position.maxScrollExtent - previousMax;
        if (delta <= 0) return;
        _scrollCtrl.jumpTo(_scrollCtrl.offset + delta);
      });
    } on Object {
      if (!mounted) return;
      setState(() {
        _loadingHistory = false;
      });
      _toast(context.S.asstSessionLoadEarlierFailed);
    }
  }

  /// Switches to another session and loads its history.
  Future<void> _selectSession(String id) async {
    if (_busy || id.isEmpty) return;
    _scaffoldKey.currentState?.closeDrawer();
    ref.read(assistantSessionsProvider.notifier).select(id);
    _clearConversation();
    await _loadSessionMessages(id);
  }

  /// Starts a new session.
  Future<void> _newSession() async {
    if (_busy) return;
    _scaffoldKey.currentState?.closeDrawer();
    // The Hub creates the session and the controller switches to it.
    // When the Hub is out of reach the create fails and the old
    // behaviour stands: an empty conversation on this device.
    await ref.read(assistantSessionsProvider.notifier).create();
    if (!mounted) return;
    _clearConversation();
  }

  /// Renames one session.
  Future<void> _renameSession(String id, String title) async {
    if (id.isEmpty || title.trim().isEmpty) return;
    await ref.read(assistantSessionsProvider.notifier).rename(id, title.trim());
  }

  /// Pins or unpins one session.
  ///
  /// The Hub keeps the pinned sessions at the top of the list, so the
  /// client only has to ask and let the list come back in order.
  Future<void> _pinSession(String id, bool pinned) async {
    if (id.isEmpty) return;
    await ref.read(assistantSessionsProvider.notifier).pin(id, pinned);
  }

  /// Deletes one session. The main session cannot be deleted.
  Future<void> _deleteSession(String id) async {
    if (id.isEmpty) return;
    _scaffoldKey.currentState?.closeDrawer();
    final current = ref.read(assistantSessionsProvider).currentId;
    final ok = await ref.read(assistantSessionsProvider.notifier).remove(id);
    if (!mounted || !ok) return;
    if (current != id) return;
    // The open session is gone: fall back to the one the list points at.
    _clearConversation();
    await _loadSessionMessages(ref.read(assistantSessionsProvider).currentId);
  }

  void _clearConversation() {
    if (!mounted) return;
    setState(() {
      _messages.clear();
      _spoken.clear();
      _docDraftId = '';
      _docName = '';
      // The paging cursor belongs to the session that is on screen: the
      // next one brings its own first page.
      _historyHasMore = false;
      _historyBefore = null;
      _loadingHistory = false;
    });
  }

  /// The name of the session in view. The main session keeps the title
  /// its first question gave it; an empty one still reads as the main
  /// session.
  String _sessionTitle(AssistantSessionsState state) {
    final session = state.current;
    if (session == null) return context.S.tabAssistant;
    if (session.title.trim().isEmpty) return context.S.asstSessionMain;
    return session.title;
  }

  @override
  Widget build(BuildContext context) {
    // The channel belongs to the account: an account switch replaces it,
    // and this page has to listen to the new one instead of waiting on a
    // channel nobody answers on.
    ref.listen<MobileRealtimeClient?>(mobileRealtimeProvider, (previous, next) {
      _realtimeSub?.cancel();
      _realtimeSub = null;
      previous?.stop();
      _realtime = next;
      _realtimeSub = next?.events.listen(_onRealtimeEvent);
      // The new channel is closed until somebody opens it: without this
      // the push is off until the next task lifecycle event.
      _syncRealtime();
    });
    ref.listen<String?>(pendingIdeaPromptProvider, (prev, next) {
      if (next == null || next.trim().isEmpty) return;
      ref.read(pendingIdeaPromptProvider.notifier).state = null;
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (!mounted) return;
        _inputCtrl.text = next;
        _send();
      });
    });
    final theme = Theme.of(context);
    final sessionState = ref.watch(assistantSessionsProvider);
    return Scaffold(
      key: _scaffoldKey,
      // The Scaffold only animates the drawer; the surface and the width
      // come from the Drawer widget itself.
      drawer: Drawer(
        child: SessionDrawer(
          sessions: [
            for (final session in sessionState.sessions)
              SessionRow(
                id: session.id,
                title: session.title.trim().isEmpty
                    ? context.S.asstSessionMain
                    : session.title,
                isMain: session.isMain,
                messageCount: session.messageCount,
                activeTasks: session.activeTasks,
                isCurrent: session.id == sessionState.currentId,
                pinned: session.pinned,
              ),
          ],
          currentId: sessionState.currentId,
          onSelect: _selectSession,
          onCreate: _newSession,
          onRename: _renameSession,
          onDelete: _deleteSession,
          onPin: _pinSession,
        ),
      ),
      appBar: AppBar(
        leading: Navigator.of(context).canPop()
            ? IconButton(
                icon: const Icon(Icons.arrow_back_rounded),
                tooltip: MaterialLocalizations.of(context).backButtonTooltip,
                onPressed: () => Navigator.of(context).pop(),
              )
            : Builder(
                builder: (context) => IconButton(
                  icon: const Icon(Icons.menu),
                  tooltip: context.S.asstSessions,
                  onPressed: () => Scaffold.of(context).openDrawer(),
                ),
              ),
        title: Text(_sessionTitle(sessionState)),
        actions: [
          if (Navigator.of(context).canPop())
            Builder(
              builder: (context) => IconButton(
                icon: const Icon(Icons.history_rounded),
                tooltip: context.S.asstSessions,
                onPressed: () => Scaffold.of(context).openDrawer(),
              ),
            ),
          if (supportsVoiceOutput)
            IconButton(
              tooltip: _readOut
                  ? context.S.asstReadOutDisable
                  : context.S.asstReadOutEnable,
              icon: Icon(
                _readOut ? Icons.volume_up : Icons.volume_off_outlined,
              ),
              onPressed: () {
                setState(() => _readOut = !_readOut);
                if (!_readOut) {
                  _tts?.stop();
                  unawaited(_engine.stopSpeaking());
                }
              },
            ),
          IconButton(
            tooltip: context.S.asstSessionNew,
            icon: const Icon(Icons.add_comment_outlined),
            onPressed: _busy ? null : _newSession,
          ),
        ],
      ),
      body: Column(
        children: [
          AssistantVoiceProgress(
            engine: _engine,
            onRetry: () {
              final hub = ref.read(sessionProvider).active?.hubUrl;
              unawaited(_engine.autoEnsure(hubBase: hub));
            },
          ),
          if (NativeVoice.usable)
            AssistantEngineStrip(
              asr: _runAsr ?? _prefAsr ?? _engine.asrEngine,
              tts: _prefTts ?? _engine.ttsEngine,
            ),
          Expanded(
            child: _messages.isEmpty && (_liveWords.isEmpty || _talkHeld)
                ? _EmptyState(
                    // watch so account switch remounts chips against the
                    // new credential instead of keeping the previous goals.
                    api: ref.watch(assistantApiProvider),
                    onAsk: (q) {
                      _inputCtrl.text = q;
                      _send();
                    },
                  )
                : ListView.builder(
                    controller: _scrollCtrl,
                    keyboardDismissBehavior:
                        ScrollViewKeyboardDismissBehavior.onDrag,
                    padding: const EdgeInsets.fromLTRB(12, 12, 12, 8),
                    // The "load earlier" row sits on top of the history
                    // and the live bubble stays last: a running turn is
                    // never buried under the turns before it. When the
                    // hold-to-talk DoubaoVoicePanel is visible, it already
                    // displays the live transcript so we avoid duplicating it.
                    itemCount: _messages.length +
                        (_liveWords.isNotEmpty && !_talkHeld ? 1 : 0) +
                        (_historyHasMore ? 1 : 0),
                    itemBuilder: (context, i) {
                      if (_historyHasMore && i == 0) {
                        return _LoadEarlierRow(
                          loading: _loadingHistory,
                          onTap: _loadEarlierMessages,
                        );
                      }
                      final index = i - (_historyHasMore ? 1 : 0);
                      if (index < _messages.length) {
                        return _bubble(theme, _messages[index]);
                      }
                      return _liveBubble(theme, _liveWords);
                    },
                  ),
          ),
          // The talk panel floats above the composer while holding and stays
          // visible in its transcribing state until recognition finishes.
          if (_talkHeld ||
              _talkFinalizing ||
              _voice.recognizing ||
              _voice.preparing)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 8),
              child: DoubaoVoicePanel(
                level: _voice.level,
                cancelArmed: _talk.cancelArmed,
                transcript: _liveWords,
                elapsed: _talkElapsed,
                recognizing: _voice.recognizing || _talkFinalizing,
                preparing: _voice.preparing,
                engineLabel: _voice.activeAsr == AsrEngine.local
                    ? context.S.vsAsrLocal
                    : context.S.vsAsrSystem,
              ),
            ),
          if (_tasks.isNotEmpty)
            _TaskStrip(tasks: _tasks, onCancel: _cancelTask),
          if (_docName.isNotEmpty || _docUploading)
            Padding(
              padding: const EdgeInsets.fromLTRB(12, 0, 12, 4),
              child: Align(
                alignment: Alignment.centerLeft,
                child: InputChip(
                  avatar: _docUploading
                      ? const SizedBox(
                          width: 16,
                          height: 16,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        )
                      : const Icon(Icons.attach_file, size: 18),
                  label: Text(_docName),
                  onDeleted: _docUploading
                      ? null
                      : () => setState(() {
                          _docDraftId = '';
                          _docName = '';
                        }),
                ),
              ),
            ),
          ChatComposer(
            controller: _inputCtrl,
            hint: _voice.listening
                ? context.S.chatVoiceListening
                : context.S.asstComposerHint,
            sending: _busy,
            // A question asked while a turn runs becomes a background
            // task: one session can hold several at once.
            queueWhileSending: true,
            onSend: _send,
            onSubmitted: (_) => _send(),
            // The turn in the foreground can be stopped: the stream is
            // cancelled and the Hub gives up on the answer.
            onStop: _busy ? () => unawaited(_stopForegroundTurn()) : null,
            onAttach: _busy || _docUploading ? null : _attach,
            attachTooltip: context.S.asstAttachTooltip,
            // The mic is a hold-to-talk button: press to speak, release
            // to send, slide up to cancel.
            onTalkStart: _voiceSupported ? _talkStart : null,
            onTalkMove: _talkMove,
            onTalkEnd: _talkEnd,
            onTalkCancel: _talkCancel,
            talkCancelArmed: _talk.cancelArmed,
            talkActive: _talking,
            enableVoiceBarToggle: _voiceSupported,
            listening: _voice.listening,
            recognizing: _voice.recognizing || _voice.preparing,
            level: _voice.level,
            listenStatus: _listenStatus(),
          ),
        ],
      ),
    );
  }

  /// The live transcript: the words heard so far, still growing.
  ///
  /// It sits where the person's own turn will sit, so the page reads as one
  /// conversation — what is being said, then the answer.
  Widget _liveBubble(ThemeData theme, String words) {
    return ChatTurn(
      role: ChatRole.user,
      child: Row(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.end,
        children: [
          Flexible(child: Text(words)),
          const SizedBox(width: 6),
          Icon(Icons.mic, size: 14, color: theme.colorScheme.onPrimary),
        ],
      ),
    );
  }

  Widget _bubble(ThemeData theme, _Msg m) {
    final scheme = theme.colorScheme;
    return ChatTurn(
      role: m.isUser ? ChatRole.user : ChatRole.assistant,
      // Only the newest answer carries the live state: an older answer
      // is not doing anything.
      state: identical(m, _messages.last)
          ? _avatarState
          : AssistantAvatarState.idle,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (m.isUser && m.botName.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(bottom: 4),
              child: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Icon(
                    Icons.smart_toy_outlined,
                    size: 14,
                    color: scheme.onPrimary.withValues(alpha: 0.82),
                  ),
                  const SizedBox(width: 4),
                  Flexible(
                    child: Text(
                      m.botName,
                      style: theme.textTheme.bodySmall?.copyWith(
                        color: scheme.onPrimary.withValues(alpha: 0.82),
                      ),
                      overflow: TextOverflow.ellipsis,
                    ),
                  ),
                ],
              ),
            ),
          if (m.attachment.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(bottom: 4),
              child: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  const Icon(Icons.attach_file, size: 14),
                  const SizedBox(width: 4),
                  Flexible(
                    child: Text(
                      m.attachment,
                      style: theme.textTheme.bodySmall,
                      overflow: TextOverflow.ellipsis,
                    ),
                  ),
                ],
              ),
            ),
          if (m.pending)
            Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: [
                // The turn runs, but how it runs is not what was asked for:
                // the spinner says it is working, the answer below is the
                // result. No tool log sits between the two.
                Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    const Padding(
                      padding: EdgeInsets.only(top: 1),
                      child: SizedBox(
                        width: 18,
                        height: 18,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      ),
                    ),
                    const SizedBox(width: AppSpacing.sm),
                    Flexible(
                      child: Text(
                        context.S.rtThinkingStreaming,
                        style: theme.textTheme.labelSmall?.copyWith(
                          color: scheme.onSurfaceVariant,
                        ),
                      ),
                    ),
                  ],
                ),
                // The answer while it is written: the person reads the
                // first line instead of waiting for the whole run.
                if (m.text.isNotEmpty) ...[
                  const SizedBox(height: AppSpacing.sm),
                  MermaidMarkdown(data: m.text, selectable: true),
                ],
              ],
            )
          else if (m.isUser)
            Text(m.text)
          else if (m.cancelled) ...[
            // The person stopped this turn: what already arrived stays
            // (it did reach the phone), and the bubble says what happened
            // on top of it.
            if (m.text.isNotEmpty)
              MermaidMarkdown(data: m.text, selectable: true),
            if (m.text.isNotEmpty) const SizedBox(height: AppSpacing.sm),
            Text(
              context.S.asstTurnStopped,
              style: theme.textTheme.bodySmall?.copyWith(
                color: scheme.onSurfaceVariant,
              ),
            ),
          ]
          else ...[
            if (m.text.isNotEmpty)
              MermaidMarkdown(data: m.text, selectable: true),
            if (m.sources.isNotEmpty) ...[
              const SizedBox(height: AppSpacing.sm),
              CitationBlock(
                rows: [
                  for (final s in m.sources)
                    SourceRow(
                      title: s.title,
                      url: s.url,
                      snippet: s.snippet,
                    ),
                ],
                onOpen: openExternalUrl,
              ),
            ] else if (!m.pending && !m.failed) ...[
              const SizedBox(height: AppSpacing.sm),
              Text(
                context.S.asstNoWeb,
                style: theme.textTheme.bodySmall?.copyWith(
                  color: scheme.onSurfaceVariant,
                ),
              ),
            ],
            if (m.error.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 4),
                child: Text(
                  m.error,
                  style: theme.textTheme.bodySmall?.copyWith(
                    color: scheme.error,
                  ),
                ),
              ),
            if (m.failed)
              TextButton.icon(
                onPressed: () => _retry(m),
                icon: const Icon(Icons.refresh, size: 16),
                label: Text(context.S.retry),
              ),
            if (!m.pending && !m.failed && m.text.isNotEmpty)
              ChatMessageActions(copyText: m.text),
          ],
        ],
      ),
    );
  }
}

/// One background task of the session.
///
/// A question that runs on the Hub while the assistant is busy with
/// another one. It has its own progress and its own stop button.
class _AssistantTask {
  _AssistantTask({
    required this.query,
    required this.deadline,
    this.sessionId = '',
    this.live = false,
  });

  /// The question this task runs.
  final String query;

  /// The session the question was asked in.
  final String sessionId;

  /// A live task is a turn that ran too long in the foreground: it is
  /// still on its stream, not on a Hub job.
  final bool live;

  /// The turn behind a live task.
  _TurnHandle? handle;

  /// Where the answer belongs: the place its question was asked.
  int place = -1;

  /// The timer that gives the task up when it outlives its deadline.
  Timer? deadlineTimer;

  /// The Hub job id. Empty until the job is enqueued.
  String jobId = '';

  /// The answer of this task is on its way: the Hub said it is ready and
  /// the phone is fetching it. One fetch at a time.
  bool landing = false;

  /// How many polls in a row failed. A job the Hub lost (a restart) never
  /// comes back, and the card must not wait for it forever.
  int failures = 0;

  /// When the task is given up on. The Hub runs a job for at most six
  /// minutes, so a task that outlives that is never coming back.
  final DateTime deadline;

  /// The live status of the job.
  String status = 'queued';

  /// Whether the task is still waiting for its turn on the Hub.
  bool get isQueued => status.toLowerCase() == 'queued';

  /// Whether the task is still running on the Hub.
  bool get isActive {
    final s = status.toLowerCase();
    return s == 'queued' || s == 'running' || s == 'processing';
  }
}

/// The background tasks of the session.
///
/// One session can hold several tasks at once: every card is one question
/// that runs on the Hub, with its own progress and its own stop button.
class _TaskStrip extends StatelessWidget {
  const _TaskStrip({required this.tasks, required this.onCancel});

  final List<_AssistantTask> tasks;
  final void Function(_AssistantTask task) onCancel;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    return Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        for (final task in tasks)
          Padding(
            padding: const EdgeInsets.fromLTRB(12, 0, 12, 4),
            child: Material(
              // A faint wash on the canvas plus one hairline — no shadow, so
              // the card never floats above the conversation.
              color: scheme.surfaceContainerHighest.withValues(alpha: 0.3),
              shape: RoundedRectangleBorder(
                borderRadius: BorderRadius.circular(AppRadius.sm),
                side: BorderSide(
                  color: scheme.outlineVariant.withValues(alpha: 0.7),
                ),
              ),
              child: Padding(
                padding: const EdgeInsets.fromLTRB(10, 6, 6, 6),
                child: Row(
                  // The action belongs to the top of the card: the card
                  // names the question and its state, and nothing else.
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Padding(
                      padding: const EdgeInsets.only(top: 2),
                      child: SizedBox(
                        width: 14,
                        height: 14,
                        child: CircularProgressIndicator(
                          strokeWidth: 2,
                          color: scheme.primary,
                        ),
                      ),
                    ),
                    const SizedBox(width: 8),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Text(
                            task.query,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: theme.textTheme.bodySmall,
                          ),
                          Text(
                            task.isQueued
                                ? context.S.asstTaskQueued
                                : (task.live
                                      ? context.S.asstTaskBackground
                                      : context.S.asstTaskRunning),
                            style: theme.textTheme.labelSmall?.copyWith(
                              color: scheme.onSurfaceVariant,
                            ),
                          ),
                        ],
                      ),
                    ),
                    TextButton(
                      onPressed: () => onCancel(task),
                      child: Text(context.S.cancel),
                    ),
                  ],
                ),
              ),
            ),
          ),
      ],
    );
  }
}

class _EmptyState extends ConsumerStatefulWidget {
  final AssistantApi? api;
  final void Function(String) onAsk;

  const _EmptyState({required this.onAsk, this.api});

  @override
  ConsumerState<_EmptyState> createState() => _EmptyStateState();
}

class _EmptyStateState extends ConsumerState<_EmptyState> {
  List<String>? _profileSuggestions;
  // Drop in-flight replies from a previous account / clear so a slow Hub
  // cannot paint the last person's goals after a switch.
  int _profileLoadGen = 0;
  // Cooldown retry is a cancellable Timer (not Future.delayed) so dispose
  // cancels it: a pending 30s timer after the tree dies trips the
  // !timersPending invariant in widget tests.
  Timer? _profileRetryTimer;
  static const _profileSoftFailCooldown = Duration(seconds: 30);

  @override
  void dispose() {
    _profileRetryTimer?.cancel();
    super.dispose();
  }

  @override
  void initState() {
    super.initState();
    unawaited(_loadProfileSuggestions());
  }

  @override
  void didUpdateWidget(covariant _EmptyState oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.api != widget.api) {
      _profileSuggestions = null;
      unawaited(_loadProfileSuggestions());
    }
  }

  Future<void> _loadProfileSuggestions() async {
    final api = widget.api;
    if (api == null) return;
    final gen = ++_profileLoadGen;
    _profileRetryTimer?.cancel();
    _profileRetryTimer = null;
    try {
      final doc = await api.fetchDesktopUserProfile();
      if (!mounted || gen != _profileLoadGen) return;
      final fallback = [
        context.S.asstSuggestWeekly,
        context.S.asstSuggestExplain,
        context.S.asstSuggestSummarize,
      ];
      setState(() {
        _profileSuggestions = AssistantApi.suggestionChipsFromProfile(
          doc,
          fallback: fallback,
        );
      });
    } catch (_) {
      if (!mounted || gen != _profileLoadGen) return;
      // Keep built-in chips; cooldown-retry so a brief Hub blip can recover
      // without hammering every rebuild.
      _profileRetryTimer = Timer(_profileSoftFailCooldown, () {
        _profileRetryTimer = null;
        if (!mounted || gen != _profileLoadGen) return;
        if (_profileSuggestions != null) return;
        unawaited(_loadProfileSuggestions());
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    ref.listen<int>(profileHintsEpochProvider, (previous, next) {
      if (previous != next) {
        _profileSuggestions = null;
        unawaited(_loadProfileSuggestions());
      }
    });
    final suggestions = _profileSuggestions ??
        [
          context.S.asstSuggestWeekly,
          context.S.asstSuggestExplain,
          context.S.asstSuggestSummarize,
        ];
    return ListView(
      padding: const EdgeInsets.all(24),
      children: [
        const SizedBox(height: 40),
        EmptyState(
          icon: Icons.auto_awesome,
          title: context.S.asstEmptyTitle,
          hint: context.S.asstEmptyHint,
          action: Wrap(
            spacing: 8,
            runSpacing: 8,
            alignment: WrapAlignment.center,
            children: [
              for (final s in suggestions)
                OutlinedButton(onPressed: () => widget.onAsk(s), child: Text(s)),
            ],
          ),
        ),
      ],
    );
  }
}


/// The row that loads the turns before the oldest one on screen.
///
/// It sits at the top of the history: the person scrolls up, finds it and
/// gets the turns they were looking for.
class _LoadEarlierRow extends StatelessWidget {
  const _LoadEarlierRow({required this.loading, required this.onTap});

  /// Whether a page is on its way.
  final bool loading;

  /// Called when the row is tapped.
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Padding(
      padding: const EdgeInsets.only(bottom: AppSpacing.sm),
      child: Center(
        child: TextButton(
          key: const ValueKey('assistant-load-earlier'),
          onPressed: loading ? null : onTap,
          style: TextButton.styleFrom(
            visualDensity: VisualDensity.compact,
            padding: const EdgeInsets.symmetric(horizontal: AppSpacing.md),
            minimumSize: const Size(0, 32),
            tapTargetSize: MaterialTapTargetSize.shrinkWrap,
          ),
          child: loading
              ? const SizedBox(
                  width: 14,
                  height: 14,
                  child: CircularProgressIndicator(strokeWidth: 2),
                )
              : Text(
                  context.S.asstSessionLoadEarlier,
                  style: theme.textTheme.bodySmall,
                ),
        ),
      ),
    );
  }
}