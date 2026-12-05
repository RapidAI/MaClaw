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
import '../../core/mic_recorder.dart';
import '../../core/voice_engine.dart';
import '../../core/voice_session.dart';
import '../../core/voice_talk.dart';
import 'assistant_api.dart';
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

  _Msg({
    required this.id,
    required this.isUser,
    this.text = '',
    this.pending = false,
    this.attachment = '',
    this.sources = const [],
  });
}

/// 助手 — 免建 Bot 的直接问答（豆包式入口）。后端走 Hub
/// `/api/mobile/agent/jobs` 的整包服务端 agent：文本/图片/文档附件、
/// 语音输入（系统 ASR → 本地 SenseVoice 兜底），回复默认语音播报。
class AssistantScreen extends ConsumerStatefulWidget {
  const AssistantScreen({super.key, this.voiceInputSupported});

  /// Whether the page offers the microphone. Null means "ask the
  /// platform"; a widget test sets it so the talk button exists on a
  /// platform without the speech plugins.
  final bool? voiceInputSupported;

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

  /// How many pages of stored turns are pulled when a session opens, and
  /// how many turns one page holds. The Hub caps a page at 200.
  static const _historyPages = 5;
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

  /// The turn ended with nothing usable, or it could not run at all.
  bool _talkEmpty = false;
  bool _talkFailed = false;

  /// 回复自动朗读 — 默认开启（产品要求），右上可关。
  bool _readOut = true;

  /// 已上传待绑定的文档（下一句话一起发给 agent）。
  String _docDraftId = '';
  String _docName = '';
  bool _docUploading = false;

  @override
  void initState() {
    super.initState();
    if (supportsVoiceInput && Platform.isAndroid) {
      // 先要一次录音权限：点麦克风时语音插件才串行申请权限，系统弹窗
      // 出现前界面毫无变化，看起来就是「点了没反应」。
      unawaited(_warmMic());
    }
    _engine = ref.read(voiceEngineProvider);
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
        if (mounted) setState(() {});
      };
    AssistantScreen.debugVoiceSession = _voice;
    if (supportsVoiceOutput) {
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

  List<Map<String, String>> _history() => [
    for (final m in _messages)
      if (!m.pending && !m.failed && m.text.trim().isNotEmpty)
        {'role': m.isUser ? 'user' : 'assistant', 'content': m.text},
  ].reversed.take(20).toList().reversed.toList();

  Future<void> _send() async {
    final S = context.S;
    final api = ref.read(assistantTurnProvider);
    final text = _inputCtrl.text.trim();
    if (api == null || _busy) return;
    if (text.isEmpty && _docDraftId.isEmpty) return;
    final query = text.isEmpty ? S.assistantAttachQuery : text;
    await _runTurnWith(api, query);
  }

  /// Sends one turn with an explicit text.
  ///
  /// The words of a talk turn never pass through the composer, so they
  /// arrive here instead of through the input field.
  Future<void> _sendText(String text) async {
    final api = ref.read(assistantTurnProvider);
    if (api == null || _busy) return;
    await _runTurnWith(api, text);
  }

  /// One turn: the composer text, the staged attachment and the session
  /// it belongs to are read once, before the first await.
  Future<void> _runTurnWith(AssistantTurnSource api, String query) async {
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
        _Msg(id: _uuid.v4(), isUser: true, text: query, attachment: docName),
      );
      _messages.add(_Msg(id: _uuid.v4(), isUser: false, pending: true));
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

  Future<void> _speakOnce(_Msg m) async {
    if (!_readOut || !supportsVoiceOutput || _spoken.contains(m.id)) return;
    _spoken.add(m.id);
    // 分段队列：边合成边播，第一段出声不再等整段合成完。
    await speakReplyReadback(
      _engine,
      _readbackText(m),
      onDone: () {},
      systemTts: () => _tts,
    );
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
    setState(() {
      _talkHypothesis = words;
      // The hypothesis is the best guess of what was said: a release
      // before the final result sends it rather than nothing.
      _talkWords = words;
    });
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
    _voice.mode = VoiceSessionMode.talk;
    _voice.sink = _talkSink;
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
      if (_talkHypothesis.isNotEmpty) return _talkHypothesis;
      return context.S.talkReleaseToSend;
    }
    return _voice.statusText(
      listenSystem: context.S.chatListenSystem,
      listenLocal: context.S.chatListenLocal,
      recognizingSystem: context.S.chatRecognizingSystem,
      recognizingLocal: context.S.chatRecognizingLocal,
    );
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
  /// The Hub answers with the newest page; the older pages behind it are
  /// prepended until it runs out of turns or the page budget is spent, so
  /// a long session opens with its whole history.
  Future<void> _loadSessionMessages(String sessionId) async {
    if (_busy) return;
    final api = ref.read(assistantSessionSourceProvider);
    if (api == null) return;
    try {
      final turns = <SessionMessage>[];
      final seen = <String>{};
      DateTime? before;
      var hasMore = true;
      for (var page = 0; page < _historyPages && hasMore; page++) {
        final result = await api.listMessages(
          sessionId,
          limit: _historyPageSize,
          before: before,
        );
        if (result.messages.isEmpty) break;
        for (final turn in result.messages) {
          if (seen.add(turn.id)) turns.add(turn);
        }
        hasMore = result.hasMore;
        before = result.messages.first.createdAt;
      }
      if (!mounted) return;
      // A turn started while the history was loading: the live turn owns
      // the screen, and replacing it with the stored turns would drop it.
      if (_busy) return;
      setState(() {
        _messages
          ..clear()
          ..addAll([
            for (final turn in turns)
              _Msg(
                id: turn.id,
                isUser: turn.isUser,
                text: turn.text,
                sources: turn.sources,
              ),
          ]);
        _spoken.clear();
      });
    } on Object {
      // The Hub is out of reach: keep what is on screen. The turn that is
      // running still works, it just cannot be written into a history.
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
              ),
          ],
          currentId: sessionState.currentId,
          onSelect: _selectSession,
          onCreate: _newSession,
          onRename: _renameSession,
          onDelete: _deleteSession,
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
          Expanded(
            child: _messages.isEmpty
                ? _EmptyState(
                    onAsk: (q) {
                      _inputCtrl.text = q;
                      _send();
                    },
                  )
                : ListView.builder(
                    controller: _scrollCtrl,
                    padding: const EdgeInsets.fromLTRB(12, 12, 12, 8),
                    itemCount: _messages.length,
                    itemBuilder: (context, i) => _bubble(theme, _messages[i]),
                  ),
          ),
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

  Widget _bubble(ThemeData theme, _Msg m) {
    final scheme = theme.colorScheme;
    return MessageBubble(
      role: m.isUser ? ChatRole.user : ChatRole.assistant,
      maxWidth: MediaQuery.of(context).size.width * 0.78,
      leading: m.isUser
          ? null
          : Container(
              width: 28,
              height: 28,
              margin: const EdgeInsets.only(top: 2),
              decoration: BoxDecoration(
                color: scheme.primaryContainer,
                shape: BoxShape.circle,
              ),
              child: Icon(Icons.auto_awesome, size: 15, color: scheme.primary),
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
