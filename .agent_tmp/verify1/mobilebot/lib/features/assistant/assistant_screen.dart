import 'dart:async';
import 'dart:io' show Platform;

import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';

import '../../core/chat_ui.dart' show ChatComposer, ChatRole, MessageBubble;
import '../../core/locale.dart';
import '../../core/theme.dart';
import '../../core/ui_kit.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_tts/flutter_tts.dart';
import 'package:image_picker/image_picker.dart';
import 'package:uuid/uuid.dart';

import '../../components/mermaid/mermaid.dart';
import '../../core/native_voice.dart';
import '../../core/platform.dart';
import '../../core/providers.dart';
import '../../core/speech_readback.dart';
import '../../core/speech_text.dart';
import '../../core/mic_recorder.dart';
import '../../core/voice_engine.dart';
import '../../core/voice_session.dart';
import '../../core/voice_talk.dart';
import 'assistant_api.dart';
import 'assistant_engine_strip.dart';
import 'assistant_voice_progress.dart';
import 'assistant_sse.dart';
import 'assistant_sources.dart';
import 'session_drawer.dart';
import 'session_store.dart';

class _Msg {
  final String id;
  final bool isUser;
  String text;
  bool pending;
  bool failed = false;

  /// Live thinking trace while the job runs (`progress` from the job status):
  /// one short line per tool step. The answer replaces it, so it is cleared —
  /// not kept — once the reply lands: the person asked for the result, not a
  /// log of how it was produced.
  List<String> thinking = const [];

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

  _Msg({
    required this.id,
    required this.isUser,
    this.text = '',
    this.pending = false,
    this.attachment = '',
    this.sources = const [],
    this.fromVoice = false,
  });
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

  @override
  ConsumerState<AssistantScreen> createState() => _AssistantScreenState();
}

class _AssistantScreenState extends ConsumerState<AssistantScreen> {
  static const _uuid = Uuid();
  static const _pollInterval = Duration(milliseconds: 1600);
  static const _pollDeadline = Duration(minutes: 6, seconds: 30);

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
    // 先作废会话再拆输入框：stop() 的迟到回调不能写已释放的 controller。
    _voice.dispose();
    _taskTimer?.cancel();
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

  void _scrollToEnd() {
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (_scrollCtrl.hasClients) {
        _scrollCtrl.jumpTo(_scrollCtrl.position.maxScrollExtent);
      }
    });
  }

  /// Whether older turns are still behind the ones on screen.
  bool _historyHasMore = false;

  /// The cursor for the next older page: the turns older than it.
  DateTime? _historyBefore;

  /// Whether an older page is on its way.
  bool _loadingHistory = false;

  List<Map<String, String>> _history() => [
    for (final m in _messages)
      if (!m.pending && !m.failed && m.text.trim().isNotEmpty)
        {'role': m.isUser ? 'user' : 'assistant', 'content': m.text},
  ].reversed.take(20).toList().reversed.toList();

  Future<void> _send() async {
    final S = context.S;
    final api = ref.read(assistantTurnProvider);
    final text = _inputCtrl.text.trim();
    if (api == null) return;
    if (text.isEmpty && _docDraftId.isEmpty) return;
    final query = text.isEmpty ? S.assistantAttachQuery : text;
    // A turn is already running. The new question does not wait for it:
    // it becomes a background task, and one session can hold several.
    if (_busy) {
      await _startTask(api, query);
      return;
    }
    await _runTurnWith(api, query);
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
    // The spoken words are a question too: it joins the background tasks
    // when the assistant is still busy with another one.
    if (_busy) {
      await _startTask(api, text);
      return;
    }
    await _runTurnWith(api, text, fromVoice: true);
  }

  /// Starts a question in the background.
  ///
  /// The Hub runs it as a job: the answer joins the conversation when it is
  /// done, and the card above the composer shows it until then.
  Future<void> _startTask(AssistantTurnSource api, String query) async {
    final docId = _docDraftId;
    final docName = _docName;
    // Read before the first await: the task must run in the session it
    // was asked in.
    final sessionId = ref.read(assistantSessionsProvider).currentId;
    _inputCtrl.clear();
    final task = _AssistantTask(
      query: query,
      // The Hub gives a job six minutes; a task that outlives it is lost.
      deadline: DateTime.now().add(const Duration(minutes: 7)),
    );
    setState(() {
      _docDraftId = '';
      _docName = '';
      _messages.add(
        _Msg(id: _uuid.v4(), isUser: true, text: query, attachment: docName),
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
      );
      if (!mounted) return;
      setState(() {
        task.jobId = job.jobId;
        task.status = job.status.isEmpty ? 'queued' : job.status;
      });
      _armTaskPoll();
    } on Object {
      if (!mounted) return;
      setState(() => _tasks.remove(task));
      _toast(context.S.asstAnswerFailed);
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
    final running = [for (final t in _tasks) if (t.isActive) t];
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
        task.thinking = job.progress;
      });
    }
  }

  /// The task is gone: the Hub lost it or it outlived its deadline.
  void _dropTask(_AssistantTask task) {
    if (!mounted) return;
    setState(() => _tasks.remove(task));
    _toast(context.S.asstTaskLost);
    if (_tasks.every((t) => !t.isActive)) _stopTaskPoll();
  }

  /// The task is done: its answer joins the conversation.
  void _landTask(_AssistantTask task, String answer) {
    setState(() {
      _tasks.remove(task);
      _messages.add(_Msg(id: _uuid.v4(), isUser: false, text: answer));
    });
    _scrollToEnd();
    if (_tasks.every((t) => !t.isActive)) _stopTaskPoll();
  }

  /// Stops one background task. The others keep running.
  Future<void> _cancelTask(_AssistantTask task) async {
    final api = ref.read(assistantTurnProvider);
    if (api == null || task.jobId.isEmpty) return;
    try {
      await api.cancelJob(task.jobId);
    } on Object {
      // The task is gone anyway; the card leaves the strip either way.
    }
    if (!mounted) return;
    setState(() => _tasks.remove(task));
    _toast(context.S.asstTaskCancelled);
    if (_tasks.every((t) => !t.isActive)) _stopTaskPoll();
  }

  /// One turn: the composer text, the staged attachment and the session
  /// it belongs to are read once, before the first await.
  Future<void> _runTurnWith(
    AssistantTurnSource api,
    String query, {
    bool fromVoice = false,
  }) async {
    final docId = _docDraftId;
    final docName = _docName;
    // Read before the first await: `ref` is unusable once the widget is
    // gone, and the turn must land in the session it started in.
    final sessionId = ref.read(assistantSessionsProvider).currentId;
    _inputCtrl.clear();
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
        ),
      );
      _messages.add(
        _Msg(id: _uuid.v4(), isUser: false, pending: true, fromVoice: fromVoice),
      );
    });
    _scrollToEnd();
    final pending = _messages.last;
    try {
      await _runTurn(api, pending, query, docId, sessionId);
    } on Object catch (error) {
      if (!mounted) return;
      setState(() {
        pending.pending = false;
        pending.failed = true;
        pending.error = error.toString();
      });
    } finally {
      if (mounted) {
        setState(() => _busy = false);
        _scrollToEnd();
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
  /// tool steps and the sources arrive on the same stream.
  Future<void> _runTurn(
    AssistantTurnSource api,
    _Msg pending,
    String query,
    String docId,
    String sessionId,
  ) async {
    var sawAnything = false;
    try {
      await for (final event in api.streamAnswer(
        query: query,
        messages: _history(),
        documentId: docId,
        sessionId: sessionId,
      )) {
        if (!mounted) return;
        sawAnything = true;
        if (event is AssistantMeta) {
          setState(() => pending.sources = event.citations);
        } else if (event is AssistantToolCall) {
          _appendStep(pending, event.name);
        } else if (event is AssistantDelta) {
          setState(() => pending.text += event.text);
          _scrollToEnd();
        } else if (event is AssistantDone) {
          setState(() {
            pending.pending = false;
            if (event.answer.trim().isNotEmpty) pending.text = event.answer;
            if (event.citations.isNotEmpty) pending.sources = event.citations;
            if (pending.thinking.isEmpty) {
              pending.thinking = [
                for (final step in event.steps)
                  context.S.asstToolCalled(step.name),
              ];
            }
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
    } on Object catch (error) {
      if (!sawAnything) {
        // Nothing arrived at all: the Hub may not have the streaming route.
        // Once anything arrived the Hub is already running the turn, and a
        // second one would ask the same question twice.
        await _runJobTurn(api, pending, query, docId, sessionId);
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
    if (!pending.failed) _speakOnce(pending);
  }

  /// The job endpoint: the same agent, answered in one piece.
  ///
  /// Kept for a Hub without the streaming route, and for the paths that
  /// still need a background job.
  Future<void> _runJobTurn(
    AssistantTurnSource api,
    _Msg pending,
    String query,
    String docId,
    String sessionId,
  ) async {
    var job = await api.createJob(
      query: query,
      messages: _history(),
      documentId: docId,
      sessionId: sessionId,
    );
    final deadline = DateTime.now().add(_pollDeadline);
    while (job.isActive && DateTime.now().isBefore(deadline)) {
      await Future<void>.delayed(_pollInterval);
      if (!mounted) return;
      job = await api.getJob(job.jobId);
      if (!mounted || !pending.pending) break;
      if (job.progress.isNotEmpty &&
          !_sameLines(pending.thinking, job.progress)) {
        setState(() => pending.thinking = job.progress);
      }
    }
    if (!mounted) return;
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

  /// One tool step, appended to the trace. The raw tool output is noise on
  /// a phone: the step line already says which tool ran.
  void _appendStep(_Msg pending, String name) {
    if (name.isEmpty) return;
    setState(() {
      pending.thinking = [
        ...pending.thinking,
        context.S.asstToolCalled(name),
      ];
    });
  }

  /// 轮询回来的进度只在变化时 setState，避免每 1.6 秒重建整页。
  static bool _sameLines(List<String> a, List<String> b) {
    if (a.length != b.length) return false;
    for (var i = 0; i < a.length; i++) {
      if (a[i] != b[i]) return false;
    }
    return true;
  }

  void _retry(_Msg failed) {
    final i = _messages.indexOf(failed);
    String query = '';
    for (var j = i - 1; j >= 0; j--) {
      if (_messages[j].isUser) {
        query = _messages[j].text;
        break;
      }
    }
    if (query.isEmpty || _busy) return;
    setState(() => _messages.remove(failed));
    _inputCtrl.text = query;
    _send();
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
      var task = await api.uploadDocument(path);
      final deadline = DateTime.now().add(const Duration(minutes: 3));
      while (task.taskId.isNotEmpty &&
          !task.isReady &&
          !task.isFailed &&
          DateTime.now().isBefore(deadline)) {
        await Future<void>.delayed(const Duration(milliseconds: 1200));
        if (!mounted) return;
        task = await api.getUploadTask(task.taskId);
      }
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
      if (mounted) setState(() => _docUploading = false);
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
    if (_busy) return;
    // Barge-in: a reply that is still being read out has to stop the
    // moment the person starts talking.
    _tts?.stop();
    unawaited(_engine.stopSpeaking());
    _talking = true;
    _talkEmpty = false;
    _talkFailed = false;
    _talkHypothesis = '';
    _talkWords = '';
    // The gesture starts here: without it every release would read as
    // a tap and the words would never be sent.
    _talk.start();
    _voice.mode = VoiceSessionMode.talk;
    _voice.sink = _talkSink;
    // The voice settings sheet can turn the live transcript off while this
    // page is alive, so the choice is read when the turn starts — and the
    // preferences are read first, or a turn that starts before the page
    // settled would use the default.
    await _engine.ensurePrefs();
    _liveTranscript = _engine.liveTranscript;
    if (mounted) setState(() {});
    await _voice.start();
  }

  /// The finger moved on the mic: sliding up arms the cancel.
  void _talkMove(double upward) {
    if (!_talking) return;
    _talk.move(-upward);
    if (mounted) setState(() {});
  }

  /// The finger went up: the turn is over.
  Future<void> _talkEnd() async {
    if (!_talking) return;
    _talking = false;
    final outcome = _talk.end();
    switch (outcome) {
      case TalkPressOutcome.cancelled:
        final cancelled = context.S.talkTurnCancelled;
        await _voice.cancel();
        _resetTalk();
        _toast(cancelled);
      case TalkPressOutcome.hold:
        await _voice.stop();
        _finishTalk(send: true);
      case TalkPressOutcome.tap:
        await _voice.stop();
        _finishTalk(send: false);
    }
    if (mounted) setState(() {});
  }

  /// The pointer was cancelled: the turn is dropped.
  Future<void> _talkCancel() async {
    if (!_talking) return;
    _talking = false;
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
  /// While the person talks it shows what was heard — or what releasing
  /// the button will do — and otherwise it keeps the engine line.
  String? _listenStatus() {
    if (_talking) {
      if (_talk.cancelArmed) return context.S.talkReleaseCancel;
      // With the live transcript on, the words are already in the chat as
      // a bubble; the line above the composer then says what releasing the
      // button will do instead of repeating them.
      if (!_liveTranscript && _talkHypothesis.isNotEmpty) {
        return _talkHypothesis;
      }
      return context.S.talkReleaseToSend;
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
  _AssistantAvatarState get _avatarState {
    if (_talking || _voice.listening) return _AssistantAvatarState.listening;
    if (_speaking) return _AssistantAvatarState.speaking;
    if (_busy) return _AssistantAvatarState.thinking;
    return _AssistantAvatarState.idle;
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
              ),
          ]);
        _spoken.clear();
        _historyHasMore = result.hasMore;
        _historyBefore = result.messages.isEmpty
            ? null
            : result.messages.first.createdAt;
      });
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
      // turns belong to another conversation.
      if (ref.read(assistantSessionsProvider).currentId != sessionId) return;
      final known = {for (final m in _messages) m.id};
      final older = [
        for (final turn in result.messages)
          if (known.add(turn.id)) turn,
      ];
      final atTop =
          !_scrollCtrl.hasClients || _scrollCtrl.position.pixels <= 1;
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
        leading: Builder(
          builder: (context) => IconButton(
            icon: const Icon(Icons.menu),
            tooltip: context.S.asstSessions,
            onPressed: () => Scaffold.of(context).openDrawer(),
          ),
        ),
        title: Text(_sessionTitle(sessionState)),
        actions: [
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
            child: _messages.isEmpty && _liveWords.isEmpty
                ? _EmptyState(
                    onAsk: (q) {
                      _inputCtrl.text = q;
                      _send();
                    },
                  )
                : ListView.builder(
                    controller: _scrollCtrl,
                    padding: const EdgeInsets.fromLTRB(12, 12, 12, 8),
                    // The "load earlier" row sits on top of the history
                    // and the live bubble stays last: a running turn is
                    // never buried under the turns before it.
                    itemCount: _messages.length +
                        (_liveWords.isEmpty ? 0 : 1) +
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
            onAttach: _busy || _docUploading ? null : _attach,
            attachTooltip: context.S.asstAttachTooltip,
            // The mic is a hold-to-talk button: press to speak, release
            // to send, slide up to cancel.
            onTalkStart: _voiceSupported ? _talkStart : null,
            onTalkMove: _talkMove,
            onTalkEnd: _talkEnd,
            onTalkCancel: _talkCancel,
            talkCancelArmed: _talk.cancelArmed,
            listening: _voice.listening,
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
    return MessageBubble(
      role: ChatRole.user,
      maxWidth: MediaQuery.of(context).size.width * 0.78,
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
      margin: const EdgeInsets.symmetric(vertical: 4),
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
    return MessageBubble(
      role: m.isUser ? ChatRole.user : ChatRole.assistant,
      maxWidth: MediaQuery.of(context).size.width * 0.78,
      leading: m.isUser
          ? null
          : _AssistantAvatar(
              // Only the newest answer carries the live state: an older
              // answer is not doing anything.
              state: identical(m, _messages.last)
                  ? _avatarState
                  : _AssistantAvatarState.idle,
            ),
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
      margin: const EdgeInsets.symmetric(vertical: 4),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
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
                if (m.thinking.isNotEmpty) ...[
                  const SizedBox(width: AppSpacing.sm),
                  Flexible(child: _ThinkingTrace(lines: m.thinking)),
                ],
              ],
            )
          else if (m.isUser)
            Text(m.text)
          else ...[
            if (m.text.isNotEmpty)
              MermaidMarkdown(data: m.text, selectable: true),
            if (m.thinking.isNotEmpty) ...[
              const SizedBox(height: AppSpacing.sm),
              _ToolSteps(lines: m.thinking),
            ],
            if (m.sources.isNotEmpty) ...[
              const SizedBox(height: AppSpacing.sm),
              AssistantSources(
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
          ],
        ],
      ),
    );
  }
}

/// What the assistant is doing right now.
///
/// The avatar carries it, so the person does not have to read a line to
/// know that the assistant listens, thinks or talks.
enum _AssistantAvatarState { idle, listening, speaking, thinking }

/// The assistant's avatar.
///
/// One circle, three states: the microphone is open, the answer is read
/// out, or a turn runs. The fill carries the state as well, so it reads
/// at a glance.
class _AssistantAvatar extends StatelessWidget {
  const _AssistantAvatar({required this.state});

  final _AssistantAvatarState state;

  /// The diameter of the circle.
  static const double size = 28;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final active =
        state == _AssistantAvatarState.listening ||
        state == _AssistantAvatarState.speaking;
    final background = active ? scheme.primary : scheme.primaryContainer;
    final foreground = active ? scheme.onPrimary : scheme.primary;
    return Container(
      key: const Key('assistant-avatar'),
      width: size,
      height: size,
      margin: const EdgeInsets.only(top: 2),
      decoration: BoxDecoration(color: background, shape: BoxShape.circle),
      child: Center(
        child: switch (state) {
          _AssistantAvatarState.listening => Icon(
            Icons.mic,
            size: size * 0.55,
            color: foreground,
          ),
          _AssistantAvatarState.speaking => Icon(
            Icons.volume_up,
            size: size * 0.55,
            color: foreground,
          ),
          _AssistantAvatarState.thinking => SizedBox(
            width: size * 0.5,
            height: size * 0.5,
            child: CircularProgressIndicator(
              strokeWidth: 2,
              color: foreground,
            ),
          ),
          _AssistantAvatarState.idle => Icon(
            Icons.auto_awesome,
            size: size * 0.55,
            color: foreground,
          ),
        },
      ),
    );
  }
}

/// One background task of the session.
///
/// A question that runs on the Hub while the assistant is busy with
/// another one. It has its own progress and its own stop button.
class _AssistantTask {
  _AssistantTask({required this.query, required this.deadline});

  /// The question this task runs.
  final String query;

  /// The Hub job id. Empty until the job is enqueued.
  String jobId = '';

  /// How many polls in a row failed. A job the Hub lost (a restart) never
  /// comes back, and the card must not wait for it forever.
  int failures = 0;

  /// When the task is given up on. The Hub runs a job for at most six
  /// minutes, so a task that outlives that is never coming back.
  final DateTime deadline;

  /// The live status of the job.
  String status = 'queued';

  /// The live thinking trace of the job.
  List<String> thinking = const [];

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
                  children: [
                    SizedBox(
                      width: 14,
                      height: 14,
                      child: CircularProgressIndicator(
                        strokeWidth: 2,
                        color: scheme.primary,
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
                                : context.S.asstTaskRunning,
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

/// 回答落地后的工具过程：折叠起来的一行，展开看每一步。
/// 等待期间用的是 _ThinkingTrace（滚动的实时列表）。
class _ToolSteps extends StatelessWidget {
  const _ToolSteps({required this.lines});

  final List<String> lines;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Theme(
      data: theme.copyWith(dividerColor: Colors.transparent),
      child: ExpansionTile(
        dense: true,
        tilePadding: EdgeInsets.zero,
        childrenPadding: EdgeInsets.zero,
        shape: const Border(),
        collapsedShape: const Border(),
        leading: Icon(
          Icons.psychology_outlined,
          size: 14,
          color: theme.colorScheme.onSurfaceVariant,
        ),
        title: Text(
          context.S.asstThinkingTitle,
          style: theme.textTheme.labelSmall?.copyWith(
            color: theme.colorScheme.onSurfaceVariant,
          ),
        ),
        children: [
          for (final line in lines)
            Padding(
              padding: const EdgeInsets.only(top: 2),
              child: Text(
                line,
                style: theme.textTheme.bodySmall?.copyWith(
                  color: theme.colorScheme.onSurfaceVariant,
                ),
              ),
            ),
        ],
      ),
    );
  }
}

/// 等待期间的思考过程：一条浅色竖线上滚动的步骤行，最后一行高亮。
/// 结果一落地这一块整个撤掉（调用方把 thinking 清空），不留日志。
class _ThinkingTrace extends StatelessWidget {
  const _ThinkingTrace({required this.lines});

  final List<String> lines;

  /// 同时显示的行数：再多就只保留末尾，避免气泡撑满整屏。
  static const _visible = 3;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final shown = lines.length > _visible
        ? lines.sublist(lines.length - _visible)
        : lines;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(
              Icons.psychology_outlined,
              size: 13,
              color: scheme.onSurfaceVariant,
            ),
            const SizedBox(width: 4),
            Text(
              context.S.rtThinkingStreaming,
              style: theme.textTheme.labelSmall?.copyWith(
                color: scheme.primary,
              ),
            ),
          ],
        ),
        const SizedBox(height: 2),
        for (var i = 0; i < shown.length; i++)
          Padding(
            padding: const EdgeInsets.only(top: 2),
            child: Text(
              shown[i],
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              style: theme.textTheme.bodySmall?.copyWith(
                color: i == shown.length - 1
                    ? scheme.onSurface
                    : scheme.onSurfaceVariant,
              ),
            ),
          ),
      ],
    );
  }
}

class _EmptyState extends StatelessWidget {
  final void Function(String) onAsk;

  const _EmptyState({required this.onAsk});

  @override
  Widget build(BuildContext context) {
    final suggestions = [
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
                OutlinedButton(onPressed: () => onAsk(s), child: Text(s)),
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