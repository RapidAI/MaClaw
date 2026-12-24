import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:file_picker/file_picker.dart';
import 'package:image_picker/image_picker.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:path_provider/path_provider.dart';
import 'package:share_plus/share_plus.dart';
import 'package:flutter_tts/flutter_tts.dart';

import '../../components/mermaid/mermaid.dart';
import '../../core/asr_fallback.dart';
import '../../core/native_voice.dart';
import '../../core/platform.dart';
import '../../core/providers.dart';
import '../../core/speech_readback.dart';
import '../../core/speech_text.dart';
import '../../core/voice_engine.dart';
import '../../core/voice_session.dart';
import '../../core/voice_talk.dart';
import '../../core/chat_ui.dart'
    show
        ChatComposer,
        ChatMessageActions,
        ChatRole,
        ChatTurn,
        DoubaoVoicePanel,
        MuseOptionList,
        ScrollToBottomButton,
        VoiceCallOverlayBar,
        chatBubbleWidthFactor;
import '../../core/locale.dart';
import '../../l10n/gen/app_localizations.dart';
import 'package:flutter_markdown_plus/flutter_markdown_plus.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import 'bot_chat_controller.dart';
import 'bot_models.dart';
import 'bots_controller.dart';
import 'send_trace.dart';
import '../goals/goals_screen.dart';
import '../ideas/ideas_screen.dart';
import '../rooms/rooms_screen.dart';
import '../../core/theme.dart';
import '../../core/ui_kit.dart'
    show
        EmptyState,
        LinkifiedText,
        SkeletonMessages,
        linkifyMarkdownUrls,
        openExternalUrl;
import 'widgets.dart';

/// One bot's workspace — the mobile version of the desktop GUI's
/// DesktopBotWorkspace: chat transcript + composer, with the desktop view,
/// work status and settings one tap away.
class BotChatScreen extends ConsumerStatefulWidget {
  final Bot bot;

  const BotChatScreen({super.key, required this.bot});

  @override
  ConsumerState<BotChatScreen> createState() => _BotChatScreenState();
}

class _BotChatScreenState extends ConsumerState<BotChatScreen> {
  final _inputCtrl = TextEditingController();
  final _scrollCtrl = ScrollController();
  final _scaffoldKey = GlobalKey<ScaffoldState>();
  double? _uploadProgress;
  String _uploadingName = '';

  /// 这一页唯一的一场语音会话（core/voice_session.dart）。
  ///
  /// 输入框的麦克风是听写模式：识别词进输入框，人来编辑和发送。
  /// 语音助手是对话模式：识别词直接发送，播报完再听下一轮。
  /// 两个模式共用这一场会话，切换只换 mode 和 sink，不重开麦克风。
  late final VoiceSessionController _voice;

  /// The shared speech engine, read once. `ref` is unusable inside
  /// [dispose], and the engine is a plain (never auto-disposed) provider,
  /// so the instance stays valid after the widget is gone.
  late final VoiceEngine _engine;

  /// 语音助手（对话模式）的落地：识别词直接发送；空轮安静地重听；
  /// 没有可用引擎时退出语音助手，别再空转。
  late final VoiceSessionSink _talkSink = _BotTalkSink(this);

  /// 按住说话（豆包式单轮对讲）的落地：实时预览识别词，松开即发。
  late final VoiceSessionSink _holdTalkSink = _BotHoldTalkSink(this);
  final _talk = TalkGesture();
  bool _talkHeld = false;
  bool _talkFinalizing = false;
  Timer? _talkHoldTimer;
  String _talkTranscript = '';
  String _holdPendingWords = '';
  bool _holdPendingEmpty = false;
  Timer? _talkTimer;
  Duration _talkElapsed = Duration.zero;

  /// MacLaw GUI 同步：先规划再执行 (`BotPhase.plan`) 开关。
  bool _planMode = false;

  /// 长对话滚动脱离底部时显示回底悬浮按钮。
  bool _showScrollToBottom = false;

  /// 单条消息朗读状态（非语音通话模式下的快捷朗读）。
  String _speakingMessageId = '';
  int _speakSeq = 0;

  /// 本轮按住说话结束时是否直接发送（长按直接发送，短点进输入框编辑）。
  bool _holdSendOnFinish = true;

  /// 语音助手模式（豆包式）：开启后自动聆听→识别即发送→朗读回复→再聆听。
  FlutterTts? _tts;
  bool _voiceMode = false;
  bool _ttsBusy = false;
  bool _relistenQueued = false;
  String _voiceCallPreview = '';

  /// 重听被丢弃后的重试次数（上一轮还在本地转写时）。
  int _relistenRetries = 0;
  String _lastSpokenMsgId = '';

  late final AppLifecycleListener _lifecycle;

  @override
  void initState() {
    super.initState();
    _engine = ref.read(voiceEngineProvider);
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
      voiceInputSupported: supportsVoiceInput,
      messages: _voiceMessages,
      mode: VoiceSessionMode.dictation,
      sink: ComposerVoiceSink(controller: _inputCtrl),
      draftPrefix: () =>
          _voice.mode == VoiceSessionMode.dictation ? _inputCtrl.text : '',
    )..onStateChanged = () {
        if (mounted) setState(() {});
      };
    // Pause the journal long-poll and run polling while pocketed — an
    // unseen chat must not hold a 25s connection open. Resuming re-arms
    // both so new lines and the in-flight turn resume instantly.
    _lifecycle = AppLifecycleListener(
      onStateChange: (state) {
        final foreground =
            state == AppLifecycleState.resumed ||
            state == AppLifecycleState.inactive;
        ref.read(botChatProvider.notifier).setForeground(foreground);
        if (!foreground) {
          _stopVoiceMode();
          if (_talk.active) _onTalkCancel();
        }
      },
    );
    // 发送键跟随输入框内容：有字就可点。
    _inputCtrl.addListener(_onInputChanged);
    _scrollCtrl.addListener(_onScroll);
  }

  // 输入框重绘只为一件事：有字时发送键可点（见 build 里的 sending）。
  void _onInputChanged() {
    if (mounted) setState(() {});
  }

  void _onScroll() {
    if (!_scrollCtrl.hasClients) return;
    final pos = _scrollCtrl.position;
    final far = pos.maxScrollExtent - pos.pixels > 200;
    if (far != _showScrollToBottom && mounted) {
      setState(() => _showScrollToBottom = far);
    }
  }

  @override
  void dispose() {
    _lifecycle.dispose();
    _talkHoldTimer?.cancel();
    _talkTimer?.cancel();
    // 先作废会话再拆输入框：stop() 的迟到回调不能写已释放的 controller。
    _voice.dispose();
    _tts?.stop();
    unawaited(_engine.stopSpeaking());
    _inputCtrl.removeListener(_onInputChanged);
    _inputCtrl.dispose();
    _scrollCtrl.removeListener(_onScroll);
    _scrollCtrl.dispose();
    super.dispose();
  }

  /// 发送一条消息，自动附带当前的「先规划再执行」模式开关。
  void _sendText(String raw, {BotPhase? phaseOverride}) {
    final text = raw.trim();
    if (text.isEmpty) return;
    final phase = phaseOverride ?? (_planMode ? BotPhase.plan : null);
    ref.read(botChatProvider.notifier).send(text, phase: phase);
  }

  /// 按住说话开始：切到对讲 sink，开启计时与实时转写浮层。
  void _onTalkStart() {
    if (_voiceMode) {
      _voiceMic();
      return;
    }
    if (!supportsVoiceInput || _talkFinalizing || _voice.busy || _voice.listening) return;
    FocusScope.of(context).unfocus();
    _stopSingleReadback();
    _talk.start();
    _talkHeld = false;
    _talkFinalizing = false;
    _holdSendOnFinish = true;
    _talkTranscript = '';
    _holdPendingWords = '';
    _holdPendingEmpty = false;
    _talkElapsed = Duration.zero;
    _talkHoldTimer?.cancel();
    _talkHoldTimer = Timer(const Duration(milliseconds: 180), () {
      if (!mounted || !_talk.active) return;
      setState(() => _talkHeld = true);
    });
    _talkTimer?.cancel();
    _talkTimer = Timer.periodic(const Duration(seconds: 1), (_) {
      if (!mounted || !_talk.active) return;
      setState(() => _talkElapsed += const Duration(seconds: 1));
    });
    _voice.holdToTalk = true;
    _voice.mode = VoiceSessionMode.talk;
    _voice.sink = _holdTalkSink;
    setState(() {});
    unawaited(_voice.start());
  }

  void _onTalkMove(double upward) {
    if (!_talk.active) return;
    final before = _talk.cancelArmed;
    // TalkGesture.move expects negative dy when sliding upward.
    _talk.move(-upward);
    if (_talk.cancelArmed != before && mounted) {
      setState(() {});
    }
  }

  void _onTalkEnd() {
    if (!_talk.active) return;
    _talkHoldTimer?.cancel();
    _talkTimer?.cancel();
    final wasHeld = _talkHeld;
    _talkHeld = false;
    _voice.holdToTalk = false;
    final outcome = _talk.end();
    final pendingWords = _holdPendingWords;
    final pendingEmpty = _holdPendingEmpty;
    _holdPendingWords = '';
    _holdPendingEmpty = false;
    switch (outcome) {
      case TalkPressOutcome.cancelled:
        _talkFinalizing = false;
        _talkTranscript = '';
        setState(() {});
        _toast(context.S.talkTurnCancelled);
        unawaited(_voice.cancel());
      case TalkPressOutcome.hold:
        _holdSendOnFinish = true;
        if (pendingWords.isNotEmpty) {
          _talkFinalizing = false;
          _talkTranscript = '';
          setState(() {});
          _deliverHoldTalkWords(pendingWords, send: true);
          unawaited(_voice.cancel());
          return;
        }
        if (pendingEmpty) {
          _talkFinalizing = false;
          _talkTranscript = '';
          setState(() {});
          _toast(context.S.chatNotHeard);
          unawaited(_voice.cancel());
          return;
        }
        _talkFinalizing = wasHeld;
        setState(() {});
        unawaited(_voice.stop().whenComplete(() {
          if (mounted && _talkFinalizing) {
            setState(() => _talkFinalizing = false);
          }
        }));
      case TalkPressOutcome.tap:
        _holdSendOnFinish = false;
        _talkFinalizing = false;
        if (pendingWords.isNotEmpty) {
          _talkTranscript = '';
          setState(() {});
          _deliverHoldTalkWords(pendingWords, send: false);
          unawaited(_voice.cancel());
          return;
        }
        if (pendingEmpty) {
          _talkTranscript = '';
          setState(() {});
          _toast(context.S.chatNotHeard);
          unawaited(_voice.cancel());
          return;
        }
        setState(() {});
        unawaited(_voice.stop());
    }
  }

  void _onTalkCancel() {
    if (!_talk.active) return;
    _talkHoldTimer?.cancel();
    _talkTimer?.cancel();
    _talkHeld = false;
    _talkFinalizing = false;
    _holdPendingWords = '';
    _holdPendingEmpty = false;
    _voice.holdToTalk = false;
    _talk.abort();
    _talkTranscript = '';
    setState(() {});
    unawaited(_voice.cancel());
  }

  void _onHoldTalkPartial(String text) {
    if (!mounted || !_talk.active) return;
    if (text != _talkTranscript) {
      setState(() => _talkTranscript = text);
    }
  }

  void _deliverHoldTalkWords(String text, {required bool send}) {
    if (send) {
      _sendText(text);
      return;
    }
    final current = _inputCtrl.text;
    final merged = current.isEmpty ? text : '$current $text';
    _inputCtrl.value = TextEditingValue(
      text: merged,
      selection: TextSelection.collapsed(offset: merged.length),
    );
  }

  void _onHoldTalkFinished(String words) {
    final text = words.trim();
    // If the finger is still held down (e.g. system ASR finalized on a pause),
    // buffer the result until release so the user can still slide up to cancel.
    if (_talk.active) {
      if (text.isNotEmpty) {
        _holdPendingWords = text;
        _holdPendingEmpty = false;
        if (mounted && text != _talkTranscript) {
          setState(() => _talkTranscript = text);
        }
      } else if (_holdPendingWords.isEmpty) {
        _holdPendingEmpty = true;
      }
      return;
    }
    _talkHoldTimer?.cancel();
    _talkTimer?.cancel();
    _talkHeld = false;
    _talkFinalizing = false;
    _talkTranscript = '';
    if (!mounted) return;
    setState(() {});
    if (text.isEmpty) {
      _toast(context.S.chatNotHeard);
      return;
    }
    _deliverHoldTalkWords(text, send: _holdSendOnFinish);
  }

  void _onHoldTalkFailed() {
    _talkHoldTimer?.cancel();
    _talkTimer?.cancel();
    _talkHeld = false;
    _talkFinalizing = false;
    _holdPendingWords = '';
    _holdPendingEmpty = false;
    if (_talk.active) _talk.abort();
    _talkTranscript = '';
    if (mounted) setState(() {});
  }

  void _stopSingleReadback() {
    _speakSeq++;
    if (_speakingMessageId.isEmpty) return;
    _speakingMessageId = '';
    _tts?.stop();
    unawaited(_engine.stopSpeaking());
    if (mounted) setState(() {});
  }

  Future<void> _toggleSpeakMessage(ChatMessage msg) async {
    if (_speakingMessageId == msg.id) {
      _stopSingleReadback();
      return;
    }
    if (!supportsVoiceOutput) return;
    if (_voiceMode) _stopVoiceMode();
    final text = plainTextForSpeech(msg.content);
    if (text.isEmpty) return;
    final seq = ++_speakSeq;
    _tts?.stop();
    unawaited(_engine.stopSpeaking());
    final tts = _tts ??= FlutterTts();
    noteSystemTtsReceiver(tts);
    try {
      await tts.setLanguage('zh-CN');
      if (!mounted || seq != _speakSeq) return;
      tts.setCompletionHandler(() {
        if (mounted && seq == _speakSeq && _speakingMessageId == msg.id) {
          setState(() => _speakingMessageId = '');
        }
      });
      tts.setErrorHandler((_) {
        if (mounted && seq == _speakSeq && _speakingMessageId == msg.id) {
          setState(() => _speakingMessageId = '');
        }
      });
      noteSystemTtsReceiver(tts);
    } catch (_) {
      // Fall back to local engine path inside speakReplyReadback.
    }
    if (!mounted || seq != _speakSeq) return;
    setState(() => _speakingMessageId = msg.id);
    final err = await speakReplyReadback(
      _engine,
      text,
      onDone: () {
        if (mounted && seq == _speakSeq && _speakingMessageId == msg.id) {
          setState(() => _speakingMessageId = '');
        }
      },
      systemTts: () => _tts,
    );
    if (err != null &&
        err.isNotEmpty &&
        mounted &&
        seq == _speakSeq &&
        _speakingMessageId == msg.id) {
      setState(() => _speakingMessageId = '');
    }
  }

  /// Toast wording for this page, read at each use so a language change
  /// needs no new controller.
  DictationMessages _voiceMessages() {
    final S = context.S;
    return DictationMessages(
      missingEngine: S.chatAsrUnavailableDownloading,
      missingEngineWith: S.chatAsrFailedWith,
      downloading: S.chatAsrUnavailableDownloading,
      notHeard: S.chatNotHeard,
      transcribeFailed: S.chatAsrFailed,
      transcribeFailedWith: S.chatAsrFailedWith,
      micPermission: S.chatMicPermissionDenied,
      micOpenFailed: S.chatMicOpenFailed,
    );
  }

  /// Engine at work, never a reason why another was skipped: the local
  /// engine taking over is the normal path here, not an error. A failure
  /// with no engine left is a toast.
  String? _listenStatusText() {
    if (_talk.active) return null;
    final S = context.S;
    return _voice.statusText(
      listenSystem: S.chatListenSystem,
      listenLocal: S.chatListenLocal,
      recognizingSystem: S.chatRecognizingSystem,
      recognizingLocal: S.chatRecognizingLocal,
      preparing: S.chatPreparingModel,
    );
  }

  /// 语音助手开关。开：立即进入聆听循环；关：停 ASR+TTS，回到手动输入。
  Future<void> _toggleVoiceMode() async {
    if (_voiceMode) {
      _stopVoiceMode();
      return;
    }
    if (!supportsVoiceInput || !supportsVoiceOutput) return;
    if (_talk.active) _onTalkCancel();
    _stopSingleReadback();
    final S = context.S;
    final tts = _tts ??= FlutterTts();
    // Constructor replaces the process-wide channel handler. Register before
    // the language await so the other page's in-flight readback still ends.
    noteSystemTtsReceiver(tts);
    try {
      await tts.setLanguage('zh-CN');
      tts.setCompletionHandler(_onVoiceTurnDone);
      tts.setErrorHandler((_) => _onVoiceTurnDone());
      // setCompletionHandler replaces the wrapper installed above. Re-wrap
      // before the next await, or a reply still speaking on the other page
      // ends and this page's own completion handler is gone.
      noteSystemTtsReceiver(tts);
      // 基线：开启时已有回复不再朗读，只读开启后的新回复。
      _lastSpokenMsgId = _latestAssistantId(ref.read(botChatProvider));
    } catch (_) {
      _toast(S.chatVoiceInitFailed);
      return;
    }
    setState(() => _voiceMode = true);
    _toast(S.chatVoiceAssistantStarted);
    _voiceListen();
  }

  void _stopVoiceMode() {
    if (!_voiceMode) return;
    _voiceMode = false;
    _relistenQueued = false;
    _ttsBusy = false;
    _voiceCallPreview = '';
    // 丢弃这一轮听到的字：退出语音助手不该把半句话发出去。
    unawaited(_voice.cancel());
    // 回到输入框听写：麦克风键又是「识别词进输入框」。
    _voice.mode = VoiceSessionMode.dictation;
    _voice.sink = ComposerVoiceSink(controller: _inputCtrl);
    _tts?.stop();
    ref.read(voiceEngineProvider).stopSpeaking();
    if (mounted) setState(() {});
  }

  String _latestAssistantId(ChatState state) {
    for (final m in state.messages.reversed) {
      if (!m.isUser && !m.pending) return m.id;
    }
    return '';
  }

  /// The header's status line: the live step phrase when Hub reports one,
  /// otherwise the generic "working" label; idle when no run is in flight.
  String _headerStatus(ChatState state) {
    if (state.sending || state.activeRunId != null) {
      return state.activity.isNotEmpty ? state.activity : context.S.chatProcessing;
    }
    return context.S.chatOnline;
  }

  void _onVoiceCallPreview(String preview) {
    if (!mounted || !_voiceMode) return;
    final trimmed = preview.trim();
    if (trimmed != _voiceCallPreview) {
      setState(() => _voiceCallPreview = trimmed);
    }
  }

  /// 一轮聆听的收口：识别词非空→自动发送；空（静默/超时）→稍后重新聆听。
  void _onTalkWords(String words, {required bool previewed}) {
    if (!mounted) return;
    if (_voiceCallPreview.isNotEmpty) {
      setState(() => _voiceCallPreview = '');
    }
    final text = words.trim();
    // 实时 partial 只是预览。自动发送的是识别词，输入框回到开麦前的草稿，
    // 避免同一句再被手动发出去。
    if (previewed) {
      final restored = restoreComposerAfterHypothesis(
        prefix: _voice.turnPrefix,
        recognizedWords: text,
        draft: _inputCtrl.text,
      );
      if (restored != _inputCtrl.text) {
        _inputCtrl.value = TextEditingValue(
          text: restored,
          selection: TextSelection.collapsed(offset: restored.length),
        );
      }
    }
    if (text.isEmpty) {
      _scheduleVoiceRelisten();
      return;
    }
    _sendText(text);
  }

  /// 语音助手的一轮聆听：开麦 → 识别 → 自动发送 → 播报 → 再聆听。
  Future<void> _voiceListen() async {
    if (!_voiceMode || _voice.listening || _ttsBusy) return;
    _voice.holdToTalk = false;
    _voice.mode = VoiceSessionMode.talk;
    _voice.sink = _talkSink;
    await _voice.start();
  }

  /// 语音模式下输入栏的麦克风=插话键：播报中→打断立即说话；
  /// 聆听中→提前结束这一轮并发送；空闲→开始聆听。
  void _voiceMic() {
    if (_ttsBusy) {
      _tts?.stop();
      ref.read(voiceEngineProvider).stopSpeaking();
      _onVoiceTurnDone();
      return;
    }
    if (_voice.listening) {
      // 插话：提前收口这一轮，说到的字就是要发的那句。
      unawaited(_voice.stop());
      return;
    }
    _voiceListen();
  }

  void _onVoiceTurnDone() {
    _ttsBusy = false;
    if (mounted) setState(() {});
    _scheduleVoiceRelisten();
  }

  void _scheduleVoiceRelisten() {
    if (_relistenQueued || !_voiceMode || _voice.listening || _ttsBusy) return;
    _relistenQueued = true;
    Future.delayed(const Duration(milliseconds: 400), () {
      _relistenQueued = false;
      if (!mounted || !_voiceMode || _ttsBusy) return;
      if (_voice.listening) return;
      if (_voice.busy && _relistenRetries < 10) {
        // 上一轮还在收尾（本地转写中）：控制器会丢掉并发的开麦请求，
        // 这一轮若就此结束，语音助手就没有下一轮了。等它收完再开。
        _relistenRetries++;
        _scheduleVoiceRelisten();
        return;
      }
      _relistenRetries = 0;
      _voiceListen();
    });
  }

  /// 新落地的助手回复 → 播报。pending 期间不读（还在流式生成）。
  void _onVoiceChatUpdate(ChatState next) {
    if (!_voiceMode) return;
    for (final m in next.messages.reversed) {
      if (m.isUser) continue;
      if (m.pending || m.id == _lastSpokenMsgId) return;
      _lastSpokenMsgId = m.id;
      var text = plainTextForSpeech(m.content);
      if (text.isEmpty && m.question.isAnswerable) {
        text = plainTextForSpeech(m.question.question);
      }
      if (text.isNotEmpty) {
        _speak(text);
      } else {
        _scheduleVoiceRelisten();
      }
      return;
    }
  }

  /// 分段播报：Kokoro 边合成边播，第一段出声不再等整段合成完；失败落到系统 TTS。
  /// 无论哪条路径结束都走 [_onVoiceTurnDone]，恢复聆听。
  Future<void> _speak(String text) async {
    final engine = ref.read(voiceEngineProvider);
    // Stop any active mic capture before speaking so TTS audio cannot feed
    // back into ASR and trigger an echo loop.
    if (_voice.listening || _voice.busy) {
      unawaited(_voice.cancel());
    }
    _voiceCallPreview = '';
    _ttsBusy = true;
    if (mounted) setState(() {});
    final err = await speakReplyReadback(
      engine,
      text,
      onDone: () {
        if (mounted) {
          _onVoiceTurnDone();
        } else {
          _ttsBusy = false;
        }
      },
      systemTts: () => _tts,
    );
    if (err != null && err.isNotEmpty) {
      // 两条路径都没出声：解除忙态，否则麦克风再也不开。
      _ttsBusy = false;
      if (mounted) setState(() {});
      _scheduleVoiceRelisten();
    }
  }

  void _retryLatestFailed() {
    final failed = ref
        .read(botChatProvider)
        .messages
        .where((m) => m.failed && m.isUser);
    if (failed.isEmpty) return;
    ref.read(botChatProvider.notifier).retry(failed.last);
  }

  Future<void> _copySendTrace(String fallback) async {
    final copied = context.S.chatSendTraceCopied;
    final chat = ref.read(botChatProvider);
    final failed = chat.messages.where((m) => m.failed && m.isUser);
    final messageId = failed.isEmpty ? '' : failed.last.id;
    final fromBuffer = SendTrace.instance.text(messageId: messageId);
    final text = fromBuffer.isNotEmpty
        ? fromBuffer
        : (fallback.isNotEmpty ? fallback : chat.sendTrace);
    if (text.isEmpty) return;
    await Clipboard.setData(ClipboardData(text: text));
    if (!mounted) return;
    _toast(copied);
  }

  void _toast(String msg) {
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(msg)));
  }

  /// Add a supplementary instruction to the run still in flight
  /// (`POST /runs/{id}/supplement`) and toast the outcome Hub reports.
  Future<void> _supplement() async {
    final S = context.S;
    final ctrl = TextEditingController();
    String? text;
    try {
      text = await showDialog<String>(
        context: context,
        builder: (context) => AlertDialog(
          title: Text(S.composerSupplement),
          content: TextField(
            controller: ctrl,
            autofocus: true,
            minLines: 1,
            maxLines: 4,
            decoration: InputDecoration(
              hintText: S.chatSupplementHint,
            ),
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context),
              child: Text(S.cancel),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(context, ctrl.text),
              child: Text(S.chatSupplementAppend),
            ),
          ],
        ),
      );
    } finally {
      ctrl.dispose();
    }
    if (text == null || text.trim().isEmpty || !mounted) return;
    final result = await ref
        .read(botChatProvider.notifier)
        .supplement(text.trim());
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(
        content: Text(
          result == null
              ? ref.read(botChatProvider).error.isNotEmpty
                    ? ref.read(botChatProvider).error
                    : S.chatSupplementFailed
              : result.accepted
              ? S.chatSupplementAccepted
              : (result.detail.isNotEmpty
                    ? result.detail
                    : S.chatSupplementRejected),
        ),
      ),
    );
  }

  /// Pick files and push them to the bot's desktop as material
  /// (`POST /bots/{id}/desktop/files`, chunked). The landing path is left
  /// in the composer so the person can send it with context.
  /// 附件入口 — 拍照 / 相册 / 文件三选一。图片经 image_picker（带压缩），
  /// 其余走通用文件选择器；都落到 Bot 电脑的素材目录。
  Future<void> _attach() async {
    if (_uploadProgress != null || !botHasComputer(widget.bot.desktopMode)) {
      return;
    }
    final S = context.S;
    final choice = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (context) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            ListTile(
              leading: const Icon(Icons.photo_camera_outlined),
              title: Text(S.chatAttachCamera),
              onTap: () => Navigator.of(context).pop('camera'),
            ),
            ListTile(
              leading: const Icon(Icons.photo_library_outlined),
              title: Text(S.chatAttachGallery),
              onTap: () => Navigator.of(context).pop('gallery'),
            ),
            ListTile(
              leading: const Icon(Icons.attach_file),
              title: Text(S.chatAttachFile),
              onTap: () => Navigator.of(context).pop('file'),
            ),
            const SizedBox(height: 8),
          ],
        ),
      ),
    );
    if (choice == null || !mounted) return;
    if (choice == 'camera' || choice == 'gallery') {
      final xfile = await ImagePicker().pickImage(
        source: choice == 'camera' ? ImageSource.camera : ImageSource.gallery,
        // 2048px/85%: enough for vision reads, keeps the upload lean.
        maxWidth: 2048,
        maxHeight: 2048,
        imageQuality: 85,
      );
      if (xfile == null || !mounted) return;
      await _uploadOne(xfile.name, File(xfile.path), null);
      return;
    }
    final picked = await FilePicker.pickFiles();
    if (picked.isEmpty || !mounted) return;
    for (final file in picked) {
      // Path-backed picks stream from disk (no full-file buffer); content
      // URIs without a path still need one in-memory read.
      File? disk;
      final localPath = file.path;
      if (localPath != null) {
        final candidate = File(localPath);
        try {
          disk = await candidate.length() > 0 ? candidate : null;
        } on Object {
          disk = null;
        }
      }
      Uint8List? bytes;
      if (disk == null) {
        try {
          bytes = await file.readAsBytes();
        } on Object {
          bytes = null;
        }
        if (bytes == null || bytes.isEmpty) continue;
      }
      await _uploadOne(file.name, disk, bytes);
    }
  }

  Future<void> _uploadOne(String name, File? disk, Uint8List? bytes) async {
    final S = context.S;
    final api = ref.read(botApiProvider);
    if (api == null || !mounted) return;
    setState(() {
      _uploadingName = name;
      _uploadProgress = 0;
    });
    try {
      void onProgress(int sent, int total) {
        if (mounted && total > 0) {
          setState(() => _uploadProgress = sent / total);
        }
      }

      final path = disk != null
          ? await api.uploadMaterialFile(
              widget.bot.id,
              name,
              disk,
              onProgress: onProgress,
            )
          : await api.uploadMaterial(
              widget.bot.id,
              name,
              bytes!,
              onProgress: onProgress,
            );
      if (!mounted) return;
      final line = path.isNotEmpty
          ? path
          : S.chatMaterialFallbackPath(widget.bot.name, name);
      final current = _inputCtrl.text;
      final notice = S.chatMaterialSent(line);
      _inputCtrl.text = current.isEmpty ? notice : '$current\n$notice';
      _inputCtrl.selection = TextSelection.collapsed(
        offset: _inputCtrl.text.length,
      );
    } on Object catch (error) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(S.chatUploadFailed(name, error.toString()))),
        );
      }
    } finally {
      if (mounted) {
        setState(() {
          _uploadProgress = null;
          _uploadingName = '';
        });
      }
    }
  }

  void _jumpToBottom() {
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!_scrollCtrl.hasClients) return;
      // Standard chat convention: only follow the transcript when the
      // person is already near the bottom — someone reading older history
      // must not be yanked down on every long-poll merge.
      final position = _scrollCtrl.position;
      final gap = position.maxScrollExtent - position.pixels;
      if (gap > 400) return;
      if (gap <= 200 && _showScrollToBottom && mounted) {
        setState(() => _showScrollToBottom = false);
      }
      _scrollCtrl.animateTo(
        position.maxScrollExtent,
        duration: const Duration(milliseconds: 200),
        curve: Curves.easeOut,
      );
    });
  }

  void _scrollToBottomNow() {
    if (_showScrollToBottom && mounted) {
      setState(() => _showScrollToBottom = false);
    }
    if (!_scrollCtrl.hasClients) return;
    _scrollCtrl.animateTo(
      _scrollCtrl.position.maxScrollExtent,
      duration: const Duration(milliseconds: 240),
      curve: Curves.easeOutCubic,
    );
  }

  Future<void> _confirmClearLocalChat() async {
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(isZh ? '清空本地聊天记录' : 'Clear local chat'),
        content: Text(
          isZh
              ? '仅清空本机屏幕上的历史消息，不会删除桌面端或云端的历史记录。'
              : 'Clears the messages shown on this device only. History on the desktop stays intact.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: Text(context.S.cancel),
          ),
          FilledButton(
            style: FilledButton.styleFrom(
              backgroundColor: Theme.of(context).colorScheme.error,
              foregroundColor: Theme.of(context).colorScheme.onError,
            ),
            onPressed: () {
              HapticFeedback.mediumImpact();
              Navigator.pop(context, true);
            },
            child: Text(isZh ? '清空' : 'Clear'),
          ),
        ],
      ),
    );
    if (ok == true && mounted) {
      if (_showScrollToBottom) {
        setState(() => _showScrollToBottom = false);
      }
      await ref.read(botChatProvider.notifier).send('/clear');
    }
  }

  @override
  Widget build(BuildContext context) {
    // Keep the transcript pinned to the newest message as it grows.
    ref.listen<int>(chatScrollTickProvider, (_, _) => _jumpToBottom());
    ref.listen<ChatState>(
      botChatProvider,
      (_, next) => _onVoiceChatUpdate(next),
    );
    final state = ref.watch(botChatProvider);
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final hasComputer = botHasComputer(widget.bot.desktopMode);
    final isRunning = state.sending || state.activeRunId != null;

    return Scaffold(
      key: _scaffoldKey,
      drawer: Drawer(
        child: _BotListDrawer(
          currentBotId: widget.bot.id,
          currentBotRunning: isRunning,
        ),
      ),
      appBar: AppBar(
        leading: IconButton(
          tooltip: context.S.cloudSessionList,
          onPressed: () {
            ref.read(botsProvider.notifier).refresh();
            _scaffoldKey.currentState?.openDrawer();
          },
          icon: const Icon(Icons.segment),
        ),
        titleSpacing: 0,
        title: Row(
          children: [
            BotAvatar(
              bot: widget.bot,
              radius: 16,
              running: isRunning,
            ),
            const SizedBox(width: AppSpacing.sm + 2),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    widget.bot.title,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                  ),
                  Text(
                    _voiceMode
                        ? (_ttsBusy
                              ? context.S.chatVoiceSpeaking
                              : context.S.chatVoiceListening)
                        : _headerStatus(state),
                    style: Theme.of(context).textTheme.bodySmall?.copyWith(
                      color: (isRunning || _voiceMode)
                          ? Theme.of(context).colorScheme.primary
                          : Theme.of(context).colorScheme.onSurfaceVariant,
                    ),
                  ),
                ],
              ),
            ),
          ],
        ),
        actions: [
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 10),
            child: Material(
              color: Theme.of(context).brightness == Brightness.dark
                  ? const Color(0xFF23262F)
                  : Theme.of(context).colorScheme.surfaceContainerHigh,
              borderRadius: BorderRadius.circular(18),
              child: InkWell(
                key: const ValueKey('bot-chat-invite-pill'),
                borderRadius: BorderRadius.circular(18),
                onTap: () {
                  HapticFeedback.selectionClick();
                  Navigator.of(context).push(
                    MaterialPageRoute<void>(
                      builder: (_) => RoomsScreen(
                        initialInvitedBotId: widget.bot.id,
                      ),
                    ),
                  );
                },
                child: Padding(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 12,
                    vertical: 6,
                  ),
                  child: Text(
                    isZh ? '邀请' : 'Invite',
                    style: Theme.of(context).textTheme.labelMedium?.copyWith(
                      fontWeight: FontWeight.w600,
                    ),
                  ),
                ),
              ),
            ),
          ),
          if (hasComputer)
            IconButton(
              tooltip: context.S.botsDesktopTooltip,
              icon: const Icon(Icons.desktop_windows_outlined),
              onPressed: () {
                HapticFeedback.selectionClick();
                context.push(
                  '/bot/${Uri.encodeComponent(widget.bot.id)}/desktop',
                );
              },
            ),
          if (_voiceMode && supportsVoiceInput && supportsVoiceOutput)
            IconButton(
              tooltip: context.S.chatVoiceAssistantOff,
              icon: Icon(
                Icons.headset,
                color: Theme.of(context).colorScheme.primary,
              ),
              onPressed: _toggleVoiceMode,
            ),
          PopupMenuButton<String>(
            tooltip: isZh ? '更多操作' : 'More',
            icon: const Icon(Icons.more_horiz_rounded),
            onSelected: (value) {
              HapticFeedback.selectionClick();
              switch (value) {
                case 'ideas':
                  Navigator.of(context).push(
                    MaterialPageRoute<void>(
                      builder: (_) => IdeasScreen(
                        botTitle: widget.bot.title,
                        onPickPrompt: (prompt) => _sendText(prompt),
                      ),
                    ),
                  );
                case 'goals':
                  Navigator.of(context).push(
                    MaterialPageRoute<void>(
                      builder: (_) => GoalsScreen(
                        botTitle: widget.bot.title,
                        onPickPrompt: (prompt) => _sendText(prompt),
                      ),
                    ),
                  );
                case 'voice':
                  _toggleVoiceMode();
                case 'status':
                  context.push(
                    '/bot/${Uri.encodeComponent(widget.bot.id)}/status',
                  );
                case 'settings':
                  context.push(
                    '/bot/${Uri.encodeComponent(widget.bot.id)}/settings',
                  );
                case 'clear':
                  unawaited(_confirmClearLocalChat());
              }
            },
            itemBuilder: (context) => [
              PopupMenuItem(
                value: 'ideas',
                child: ListTile(
                  dense: true,
                  contentPadding: EdgeInsets.zero,
                  leading: const Icon(Icons.lightbulb_outline_rounded, size: 20),
                  title: Text(isZh ? '点子灵感' : 'Ideas'),
                ),
              ),
              PopupMenuItem(
                value: 'goals',
                child: ListTile(
                  dense: true,
                  contentPadding: EdgeInsets.zero,
                  leading: const Icon(Icons.check_box_outlined, size: 20),
                  title: Text(isZh ? '目标追踪' : 'Goals'),
                ),
              ),
              if (supportsVoiceInput && supportsVoiceOutput)
                PopupMenuItem(
                  value: 'voice',
                  child: ListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    leading: Icon(
                      _voiceMode ? Icons.headset : Icons.headset_outlined,
                      size: 20,
                    ),
                    title: Text(
                      _voiceMode
                          ? context.S.chatVoiceAssistantOff
                          : context.S.chatVoiceAssistantOn,
                    ),
                  ),
                ),
              const PopupMenuDivider(),
              PopupMenuItem(
                value: 'status',
                child: ListTile(
                  dense: true,
                  contentPadding: EdgeInsets.zero,
                  leading: const Icon(Icons.fact_check_outlined, size: 20),
                  title: Text(context.S.chatStatusTooltip),
                ),
              ),
              PopupMenuItem(
                value: 'settings',
                child: ListTile(
                  dense: true,
                  contentPadding: EdgeInsets.zero,
                  leading: const Icon(Icons.settings_outlined, size: 20),
                  title: Text(context.S.chatSettingsTooltip),
                ),
              ),
              PopupMenuItem(
                value: 'clear',
                child: ListTile(
                  dense: true,
                  contentPadding: EdgeInsets.zero,
                  leading: const Icon(Icons.cleaning_services_outlined, size: 20),
                  title: Text(isZh ? '清空本地记录' : 'Clear local chat'),
                ),
              ),
            ],
          ),
        ],
      ),
      body: Column(
        children: [
          if (_voiceMode)
            VoiceCallOverlayBar(
              statusText: _ttsBusy
                  ? '${context.S.chatVoiceSpeaking} · ${isZh ? '点击可打断' : 'Tap to interrupt'}'
                  : _voice.preparing
                      ? context.S.chatPreparingModel
                      : _voice.recognizing
                          ? (_voice.activeAsr == AsrEngine.local
                              ? context.S.chatRecognizingLocal
                              : context.S.chatRecognizingSystem)
                          : _voiceCallPreview.isNotEmpty
                              ? _voiceCallPreview
                              : context.S.chatVoiceListening,
              speaking: _ttsBusy,
              listening: _voice.listening,
              level: _voice.level,
              onInterrupt: _ttsBusy ? _voiceMic : null,
              onExit: _stopVoiceMode,
            ),
          if (state.error.isNotEmpty)
            MaterialBanner(
              content: Text(state.error),
              actions: [
                TextButton(
                  onPressed: () =>
                      ref.read(botChatProvider.notifier).clearError(),
                  child: Text(context.S.chatAcknowledge),
                ),
              ],
            ),
          Expanded(
            child: Stack(
              children: [
                Positioned.fill(
                  child: state.loadingHistory
                      ? const SkeletonMessages()
                      : _MessageList(
                          scrollCtrl: _scrollCtrl,
                          bot: widget.bot,
                          speakingMessageId: _speakingMessageId,
                          onToggleSpeak: supportsVoiceOutput
                              ? _toggleSpeakMessage
                              : null,
                          onPickPrompt: (prompt, {bool plan = false}) {
                            _sendText(
                              prompt,
                              phaseOverride: plan ? BotPhase.plan : null,
                            );
                          },
                        ),
                ),
                if (_showScrollToBottom &&
                    !_talkHeld &&
                    state.messages.isNotEmpty)
                  Positioned(
                    right: 14,
                    bottom: 12,
                    child: ScrollToBottomButton(onTap: _scrollToBottomNow),
                  ),
                if ((_talk.active && _talkHeld) ||
                    _talkFinalizing ||
                    (!_voiceMode && (_voice.recognizing || _voice.preparing)))
                  Positioned.fill(
                    child: IgnorePointer(
                      child: Container(
                        color: Theme.of(context)
                            .colorScheme
                            .scrim
                            .withValues(alpha: 0.24),
                        alignment: Alignment.bottomCenter,
                        padding: const EdgeInsets.fromLTRB(20, 20, 20, 28),
                        child: FittedBox(
                          fit: BoxFit.scaleDown,
                          alignment: Alignment.bottomCenter,
                          child: DoubaoVoicePanel(
                            level: _voice.level,
                            cancelArmed: _talk.cancelArmed,
                            transcript: _talkTranscript,
                            elapsed: _talkElapsed,
                            recognizing: _voice.recognizing || _talkFinalizing,
                            preparing: _voice.preparing,
                            engineLabel: _voice.activeAsr == AsrEngine.local
                                ? context.S.vsAsrLocal
                                : context.S.vsAsrSystem,
                          ),
                        ),
                      ),
                    ),
                  ),
              ],
            ),
          ),
          if (_uploadProgress != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 0),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    context.S.chatUploading(_uploadingName),
                    style: Theme.of(context).textTheme.bodySmall,
                  ),
                  LinearProgressIndicator(value: _uploadProgress),
                ],
              ),
            ),
          if (state.channelError.isNotEmpty)
            _ChannelDownBar(
              message: state.channelError,
              onDismiss: () =>
                  ref.read(botChatProvider.notifier).dismissChannelError(),
              onRetry: _retryLatestFailed,
              onCopyTrace: () => _copySendTrace(state.sendTrace),
            ),
          if (state.continueThread.isNotEmpty)
            Material(
              color: Theme.of(context).colorScheme.secondaryContainer,
              child: Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 14,
                  vertical: 4,
                ),
                child: Row(
                  children: [
                    const Icon(Icons.replay, size: 16),
                    const SizedBox(width: 8),
                    Expanded(
                      child: Text(
                        context.S.chatContinueThreadHint,
                        style: Theme.of(context).textTheme.bodySmall?.copyWith(
                          color: Theme.of(
                            context,
                          ).colorScheme.onSecondaryContainer,
                        ),
                      ),
                    ),
                    TextButton(
                      onPressed: () =>
                          ref.read(botChatProvider.notifier).continueTask(''),
                      child: Text(
                        context.S.cancel,
                        style: const TextStyle(fontSize: 12),
                      ),
                    ),
                  ],
                ),
              ),
            ),
          ChatComposer(
            controller: _inputCtrl,
            hint: _voice.listening
                ? context.S.chatVoiceListening
                : _planMode
                    ? (isZh
                        ? '描述任务目标，先生成执行计划…'
                        : 'Describe your task to plan first…')
                    : context.S.chatComposerHint,
            sending: state.sending && _inputCtrl.text.trim().isEmpty,
            onSend: () {
              final text = _inputCtrl.text;
              if (text.trim().isEmpty) return;
              _inputCtrl.clear();
              _sendText(text);
            },
            textInputAction: TextInputAction.newline,
            topSlot: _ComposerModeBar(
              planMode: _planMode,
              onTogglePlan: () {
                HapticFeedback.selectionClick();
                setState(() => _planMode = !_planMode);
              },
              hasComputer: hasComputer,
              onOpenDesktop: () => context.push(
                '/bot/${Uri.encodeComponent(widget.bot.id)}/desktop',
              ),
              showVoiceCallShortcut:
                  supportsVoiceInput && supportsVoiceOutput && !_voiceMode,
              onStartVoiceCall: _toggleVoiceMode,
            ),
            onAttach: hasComputer && _uploadProgress == null ? _attach : null,
            attachTooltip: context.S.chatAttachTooltip,
            onMic: supportsVoiceInput && _voiceMode ? _voiceMic : null,
            onTalkStart: supportsVoiceInput && !_voiceMode ? _onTalkStart : null,
            onTalkMove: supportsVoiceInput && !_voiceMode ? _onTalkMove : null,
            onTalkEnd: supportsVoiceInput && !_voiceMode ? _onTalkEnd : null,
            onTalkCancel:
                supportsVoiceInput && !_voiceMode ? _onTalkCancel : null,
            talkCancelArmed: _talk.cancelArmed,
            talkActive: _talk.active,
            enableVoiceBarToggle: supportsVoiceInput && !_voiceMode,
            listening: _voice.listening,
            recognizing: _voice.recognizing || _voice.preparing,
            level: _voice.level,
            listenStatus: _listenStatusText(),
            onSupplement: state.activeRunId != null ? _supplement : null,
            onStop: state.activeRunId != null
                ? () => ref.read(botChatProvider.notifier).cancelActiveRun()
                : null,
          ),
        ],
      ),
    );
  }
}

/// 语音助手（对话模式）的落地：识别词直接发送；空轮安静地重听；
/// 没有可用引擎时退出语音助手，别再空转。
class _BotTalkSink extends VoiceSessionSink {
  _BotTalkSink(this._state);

  final _BotChatScreenState _state;

  @override
  void onPreview(String preview) => _state._onVoiceCallPreview(preview);

  @override
  void onTurnText(
    String words, {
    required bool previewed,
    required int audioMs,
  }) =>
      _state._onTalkWords(words, previewed: previewed);

  @override
  void onEmptyTurn({required int audioMs}) => _state._scheduleVoiceRelisten();

  @override
  void onTurnFailed() => _state._stopVoiceMode();
}

/// 按住说话（单轮对讲）的落地：实时流式预览识别词，松开直接发送。
class _BotHoldTalkSink extends VoiceSessionSink {
  _BotHoldTalkSink(this._state);

  final _BotChatScreenState _state;

  @override
  void onPreview(String preview) => _state._onHoldTalkPartial(preview);

  @override
  void onTurnText(
    String words, {
    required bool previewed,
    required int audioMs,
  }) =>
      _state._onHoldTalkFinished(words);

  @override
  void onEmptyTurn({required int audioMs}) => _state._onHoldTalkFinished('');

  @override
  void onTurnFailed() => _state._onHoldTalkFailed();
}

/// MacLaw GUI 同步的输入栏顶部快捷模式条：先规划再执行、电脑画面、语音通话。
class _ComposerModeBar extends StatelessWidget {
  const _ComposerModeBar({
    required this.planMode,
    required this.onTogglePlan,
    required this.hasComputer,
    required this.onOpenDesktop,
    required this.showVoiceCallShortcut,
    required this.onStartVoiceCall,
  });

  final bool planMode;
  final VoidCallback onTogglePlan;
  final bool hasComputer;
  final VoidCallback onOpenDesktop;
  final bool showVoiceCallShortcut;
  final VoidCallback onStartVoiceCall;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');

    Widget pill({
      Key? key,
      required IconData icon,
      required String label,
      required bool active,
      required VoidCallback onTap,
    }) {
      final bg = active
          ? scheme.primaryContainer
          : scheme.surfaceContainerHigh.withValues(alpha: 0.72);
      final fg = active ? scheme.primary : scheme.onSurfaceVariant;
      return Material(
        color: bg,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(16),
          side: BorderSide(
            color: active
                ? scheme.primary.withValues(alpha: 0.45)
                : scheme.outlineVariant.withValues(alpha: 0.6),
          ),
        ),
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          key: key,
          onTap: onTap,
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(icon, size: 14, color: fg),
                const SizedBox(width: 5),
                Text(
                  label,
                  style: theme.textTheme.labelSmall?.copyWith(
                    color: fg,
                    fontWeight: active ? FontWeight.w700 : FontWeight.w500,
                  ),
                ),
              ],
            ),
          ),
        ),
      );
    }

    return SingleChildScrollView(
      scrollDirection: Axis.horizontal,
      child: Row(
        children: [
          pill(
            key: const ValueKey('composer-plan-mode-pill'),
            icon: Icons.account_tree_outlined,
            label: isZh ? '先规划再执行' : 'Plan first',
            active: planMode,
            onTap: onTogglePlan,
          ),
          if (hasComputer) ...[
            const SizedBox(width: 8),
            pill(
              icon: Icons.desktop_windows_outlined,
              label: isZh ? '电脑画面' : 'Desktop',
              active: false,
              onTap: onOpenDesktop,
            ),
          ],
          if (showVoiceCallShortcut) ...[
            const SizedBox(width: 8),
            pill(
              icon: Icons.headset_mic_outlined,
              label: isZh ? '实时语音' : 'Voice call',
              active: false,
              onTap: onStartVoiceCall,
            ),
          ],
        ],
      ),
    );
  }
}

/// 豆包式空态快捷任务卡片网格。
class _QuickPromptGrid extends StatelessWidget {
  const _QuickPromptGrid({
    required this.hasComputer,
    required this.onPick,
  });

  final bool hasComputer;
  final void Function(String prompt, {bool plan}) onPick;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final items = hasComputer
        ? [
            (
              Icons.account_tree_outlined,
              isZh ? '先规划再执行' : 'Plan a task',
              isZh ? '帮我拆解一个复杂任务，先出步骤再执行' : 'Break down a complex task step-by-step first',
              isZh ? '帮我先制定一个执行计划：整理桌面文档并按类型归档。' : 'Create a plan first: organize desktop files by type.',
              true,
            ),
            (
              Icons.desktop_windows_outlined,
              isZh ? '检查电脑状态' : 'Check desktop',
              isZh ? '查看当前运行状态和最近工作文件' : 'Inspect current status and recent files',
              isZh ? '帮我看看电脑当前的工作目录和正在运行的任务状态。' : 'Check the current workspace and running tasks on my computer.',
              false,
            ),
            (
              Icons.table_chart_outlined,
              isZh ? '整理数据表格' : 'Build a sheet',
              isZh ? '汇总资料生成结构化表格或报告' : 'Summarize notes into a clean table or report',
              isZh ? '帮我整理一份结构化工作进度表格。' : 'Help me prepare a structured project status table.',
              false,
            ),
            (
              Icons.travel_explore_outlined,
              isZh ? '调研并总结' : 'Research & brief',
              isZh ? '搜集资料并提炼核心结论与建议' : 'Gather sources and distill key takeaways',
              isZh ? '帮我调研一下最新行业动态，并整理成要点简报。' : 'Research the latest industry trends and write a concise brief.',
              false,
            ),
          ]
        : [
            (
              Icons.account_tree_outlined,
              isZh ? '拆解工作计划' : 'Plan a project',
              isZh ? '列出里程碑、风险点与行动项' : 'List milestones, risks, and next actions',
              isZh ? '帮我拆解一份清晰的周度工作计划。' : 'Help me break down a clear weekly work plan.',
              true,
            ),
            (
              Icons.edit_note_rounded,
              isZh ? '润色消息文档' : 'Polish writing',
              isZh ? '把零散想法改写得专业、自然' : 'Rewrite rough notes clearly and naturally',
              isZh ? '帮我润色一段对外沟通的说明文案。' : 'Help me polish an external announcement draft.',
              false,
            ),
            (
              Icons.summarize_outlined,
              isZh ? '快速总结要点' : 'Summarize fast',
              isZh ? '提炼长文结论与待办清单' : 'Extract key conclusions and action items',
              isZh ? '请帮我把接下来的会议内容整理成结论和待办清单。' : 'Turn my upcoming meeting notes into decisions and action items.',
              false,
            ),
            (
              Icons.lightbulb_outline_rounded,
              isZh ? '头脑风暴方案' : 'Brainstorm ideas',
              isZh ? '多角度对比利弊与落地建议' : 'Compare options with pros and trade-offs',
              isZh ? '帮我针对新功能做一轮方案对比和落地建议。' : 'Help me compare options and trade-offs for a new feature.',
              false,
            ),
          ];

    return ConstrainedBox(
      constraints: const BoxConstraints(maxWidth: 440),
      child: LayoutBuilder(
        builder: (context, constraints) {
          final cardWidth = ((constraints.maxWidth - 10) / 2).clamp(
            132.0,
            200.0,
          );
          return Wrap(
            spacing: 10,
            runSpacing: 10,
            alignment: WrapAlignment.center,
            children: [
              for (final item in items)
                SizedBox(
                  width: cardWidth,
              child: Material(
                color: theme.brightness == Brightness.dark
                    ? scheme.surfaceContainerHigh
                    : scheme.surfaceContainerLowest,
                shape: RoundedRectangleBorder(
                  borderRadius: BorderRadius.circular(16),
                  side: BorderSide(
                    color: scheme.outlineVariant.withValues(alpha: 0.65),
                  ),
                ),
                clipBehavior: Clip.antiAlias,
                child: InkWell(
                  onTap: () => onPick(item.$4, plan: item.$5),
                  child: Padding(
                    padding: const EdgeInsets.all(12),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Row(
                          children: [
                            Icon(item.$1, size: 16, color: scheme.primary),
                            const SizedBox(width: 6),
                            Expanded(
                              child: Text(
                                item.$2,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: theme.textTheme.labelLarge?.copyWith(
                                  fontWeight: FontWeight.w600,
                                ),
                              ),
                            ),
                          ],
                        ),
                        const SizedBox(height: 4),
                        Text(
                          item.$3,
                          maxLines: 2,
                          overflow: TextOverflow.ellipsis,
                          style: theme.textTheme.bodySmall?.copyWith(
                            color: scheme.onSurfaceVariant,
                            height: 1.3,
                          ),
                        ),
                      ],
                    ),
                  ),
                ),
              ),
            ),
            ],
          );
        },
      ),
    );
  }
}

/// Bumped whenever the transcript should scroll — driven by message count.
// Declared dependencies keep this scoped into the bot route's ProviderScope
// together with botChatProvider instead of mounting at the root container.
final chatScrollTickProvider = Provider<int>((ref) {
  final state = ref.watch(botChatProvider);
  return state.messages.length * 100000 +
      state.messages.fold<int>(0, (acc, m) => acc + m.content.length);
}, dependencies: [botChatProvider]);

class _MessageList extends ConsumerWidget {
  final ScrollController scrollCtrl;
  final Bot bot;
  final String speakingMessageId;
  final ValueChanged<ChatMessage>? onToggleSpeak;
  final void Function(String prompt, {bool plan}) onPickPrompt;

  const _MessageList({
    required this.scrollCtrl,
    required this.bot,
    required this.speakingMessageId,
    required this.onToggleSpeak,
    required this.onPickPrompt,
  });

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final messages = ref.watch(botChatProvider).messages;
    if (messages.isEmpty) {
      // The same empty state as every other page: the bot's avatar takes
      // the place of the tinted icon circle.
      final theme = Theme.of(context);
      return EmptyState(
        icon: Icons.smart_toy_outlined,
        leading: BotAvatar(bot: bot, radius: 30),
        title: context.S.chatEmptyGreeting(bot.title),
        titleStyle: theme.textTheme.titleMedium?.copyWith(
          fontSize: 17,
          height: 1.45,
          color: theme.colorScheme.onSurface,
        ),
        hint: bot.description.isEmpty ? null : bot.description,
        hintMaxLines: 3,
        footer: _QuickPromptGrid(
          hasComputer: botHasComputer(bot.desktopMode),
          onPick: onPickPrompt,
        ),
      );
    }
    return ListView.builder(
      controller: scrollCtrl,
      keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
      padding: const EdgeInsets.fromLTRB(
        AppSpacing.lg,
        AppSpacing.md,
        AppSpacing.lg,
        AppSpacing.sm,
      ),
      itemCount: messages.length,
      itemBuilder: (context, index) {
        final msg = messages[index];
        final prev = index > 0 ? messages[index - 1] : null;
        final showTimestamp = _shouldShowTimestamp(prev?.at, msg.at);
        final inferredSelected = _inferSelectedOption(messages, index);
        final bubble = _MessageBubble(
          message: msg,
          bot: bot,
          speaking: speakingMessageId == msg.id,
          onToggleSpeak: onToggleSpeak == null
              ? null
              : () => onToggleSpeak!(msg),
          inferredSelectedOption: inferredSelected,
          // foldPlanConfirmation: a later confirm sentence folds the plan's
          // run-it chip — the arrangement was already approved once.
          planConfirmed: messages
              .skip(index + 1)
              .any((m) => m.isUser && m.content == botConfirmTaskText),
        );
        if (!showTimestamp || msg.at == null) return bubble;
        return Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            _MuseTimeDivider(at: msg.at!),
            bubble,
          ],
        );
      },
    );
  }

  static bool _shouldShowTimestamp(DateTime? prev, DateTime? current) {
    if (current == null) return false;
    if (prev == null) return true;
    return current.difference(prev).inMinutes.abs() >= 5;
  }

  /// Backward-compatible fallback: if an older synced message has
  /// `optionsUsed == true` without `selectedOption`, match the next user turn.
  static String _inferSelectedOption(List<ChatMessage> messages, int index) {
    final msg = messages[index];
    if (msg.selectedOption.trim().isNotEmpty) return msg.selectedOption.trim();
    if (msg.options.isEmpty) return '';
    for (var i = index + 1; i < messages.length; i++) {
      final candidate = messages[i];
      if (!candidate.isUser) continue;
      final text = candidate.content.trim();
      for (final opt in msg.options) {
        if (opt.trim() == text) return opt.trim();
      }
      break;
    }
    return '';
  }
}

class _MuseTimeDivider extends StatelessWidget {
  final DateTime at;

  const _MuseTimeDivider({required this.at});

  @override
  Widget build(BuildContext context) {
    final local = at.toLocal();
    final hh = local.hour.toString().padLeft(2, '0');
    final mm = local.minute.toString().padLeft(2, '0');
    return Padding(
      padding: const EdgeInsets.only(top: 4, bottom: 10),
      child: Center(
        child: Text(
          '$hh:$mm',
          style: Theme.of(context).textTheme.labelSmall?.copyWith(
            color: Theme.of(context).colorScheme.onSurfaceVariant.withValues(
              alpha: 0.72,
            ),
            fontSize: 11.5,
          ),
        ),
      ),
    );
  }
}

class _MessageBubble extends ConsumerWidget {
  final ChatMessage message;
  final Bot bot;
  final bool planConfirmed;
  final bool speaking;
  final VoidCallback? onToggleSpeak;
  final String inferredSelectedOption;

  const _MessageBubble({
    required this.message,
    required this.bot,
    this.planConfirmed = false,
    this.speaking = false,
    this.onToggleSpeak,
    this.inferredSelectedOption = '',
  });

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
    final isUser = message.isUser;
    final textColor = isUser
        ? theme.colorScheme.onPrimary
        : theme.colorScheme.onSurface;
    final bubbleWidth =
        MediaQuery.of(context).size.width * chatBubbleWidthFactor;
    final bubble = ChatTurn(
      role: isUser ? ChatRole.user : ChatRole.assistant,
      color: message.failed ? theme.colorScheme.errorContainer : null,
      leading: isUser
          ? null
          : Padding(
              padding: const EdgeInsets.only(top: 2),
              child: BotAvatar(bot: bot, radius: 15),
            ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (message.content.isNotEmpty)
            isUser
                ? SelectionArea(
                    child: LinkifiedText(
                      message.content,
                      style: TextStyle(color: textColor, height: 1.4),
                      linkStyle: TextStyle(
                        color: textColor,
                        height: 1.4,
                        fontWeight: FontWeight.w600,
                        decoration: TextDecoration.underline,
                        decorationColor: textColor,
                      ),
                    ),
                  )
                : MermaidMarkdown(
                    data: linkifyMarkdownUrls(message.content),
                    selectable: true,
                    onTapLink: (text, href, title) {
                      if (href != null) openExternalUrl(href);
                    },
                    styleSheet: MarkdownStyleSheet.fromTheme(theme).copyWith(
                      p: theme.textTheme.bodyMedium?.copyWith(
                        color: textColor,
                        height: 1.45,
                      ),
                      a: theme.textTheme.bodyMedium?.copyWith(
                        color: theme.colorScheme.primary,
                        fontWeight: FontWeight.w600,
                        decoration: TextDecoration.underline,
                      ),
                    ),
                  ),
          if (message.pending && !message.failed)
            Padding(
              padding: const EdgeInsets.only(top: 6),
              child: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  SizedBox(
                    width: 12,
                    height: 12,
                    child: CircularProgressIndicator(
                      strokeWidth: 1.5,
                      color: textColor,
                    ),
                  ),
                  const SizedBox(width: 6),
                  Text(
                    context.S.chatSending,
                    style: TextStyle(fontSize: 11, color: textColor),
                  ),
                ],
              ),
            ),
          if (message.queued && !message.failed)
            Padding(
              padding: const EdgeInsets.only(top: 4),
              child: Text(
                _queueTag(message, context.S),
                style: TextStyle(fontSize: 11, color: textColor),
              ),
            ),
          if (!isUser &&
              !message.failed &&
              !planConfirmed &&
              message.phase == 'plan' &&
              message.content.isNotEmpty)
            Align(
              alignment: Alignment.centerLeft,
              child: ActionChip(
                avatar: const Icon(Icons.play_arrow, size: 16),
                label: Text(
                  context.S.chatRunPlan,
                  style: const TextStyle(fontSize: 12),
                ),
                onPressed: () => ref
                    .read(botChatProvider.notifier)
                    .send(botConfirmTaskText, phase: BotPhase.execute),
              ),
            ),
          if (!isUser && message.conversation.startsWith('${bot.id}#'))
            Align(
              alignment: Alignment.centerLeft,
              child: ActionChip(
                avatar: const Icon(Icons.replay, size: 16),
                label: Text(
                  context.S.chatContinueTask,
                  style: const TextStyle(fontSize: 12),
                ),
                onPressed: () => ref
                    .read(botChatProvider.notifier)
                    .continueTask(message.conversation),
              ),
            ),
          for (final image in message.images) _ReplyImage(image: image),
          for (final file in message.files) _ReplyFileChip(file: file),
          if (!isUser &&
              message.files.isEmpty &&
              message.localFilePaths.isNotEmpty)
            _LocalFileRow(message: message),
          if (message.question.isAnswerable && !message.askResolved)
            isDesktopHandoffAsk(message)
                ? _TakeoverCard(message: message, bot: bot)
                : _AskCard(message: message),
          if (message.options.isNotEmpty)
            MuseOptionList(
              options: message.options,
              used: message.optionsUsed || inferredSelectedOption.isNotEmpty,
              selectedOption: message.selectedOption.trim().isNotEmpty
                  ? message.selectedOption
                  : inferredSelectedOption,
              onSelect: (option) => ref
                  .read(botChatProvider.notifier)
                  .pickOption(message, option),
            ),
          // A pending handoff ask already shows the takeover card — the
          // banner would repeat the same reason under it. The banner stays
          // for replies without a question, and for resolved asks.
          if (botHasComputer(bot.desktopMode) &&
              (message.handoffUrl.isNotEmpty ||
                  message.attentionReason.isNotEmpty) &&
              !(message.question.isAnswerable &&
                    !message.askResolved &&
                    isDesktopHandoffAsk(message)))
            _HandoffBanner(message: message, bot: bot),
          if (!isUser && !message.pending && message.content.trim().isNotEmpty)
            ChatMessageActions(
              copyText: message.content,
              speaking: speaking,
              onToggleSpeak: message.failed ? null : onToggleSpeak,
            ),
        ],
      ),
    );
    final copyableBubble = message.content.trim().isEmpty
        ? bubble
        : GestureDetector(
            behavior: HitTestBehavior.translucent,
            onLongPress: () async {
              final isZh = Localizations.localeOf(context)
                  .languageCode
                  .startsWith('zh');
              await Clipboard.setData(
                ClipboardData(text: message.content.trim()),
              );
              HapticFeedback.lightImpact();
              if (!context.mounted) return;
              ScaffoldMessenger.of(context).showSnackBar(
                SnackBar(content: Text(isZh ? '已复制消息' : 'Message copied')),
              );
            },
            child: bubble,
          );
    if (!message.failed && !(isUser && message.content.trim().isNotEmpty)) {
      return copyableBubble;
    }
    return Column(
      crossAxisAlignment: isUser
          ? CrossAxisAlignment.end
          : CrossAxisAlignment.start,
      children: [
        copyableBubble,
        if (isUser && message.content.trim().isNotEmpty)
          Padding(
            padding: const EdgeInsets.only(right: 4),
            child: ChatMessageActions(copyText: message.content),
          ),
        if (message.failed)
          _FailedSendLine(message: message, maxWidth: bubbleWidth),
      ],
    );
  }
}

class _ReplyImage extends StatelessWidget {
  final BotReplyImage image;

  const _ReplyImage({required this.image});

  @override
  Widget build(BuildContext context) {
    final bytes = _decodeImage(image.data);
    if (bytes == null) return const SizedBox.shrink();
    return Padding(
      padding: const EdgeInsets.only(top: 8),
      child: ClipRRect(
        borderRadius: BorderRadius.circular(8),
        child: GestureDetector(
          onTap: () => showDialog(
            context: context,
            builder: (_) =>
                Dialog(child: InteractiveViewer(child: Image.memory(bytes))),
          ),
          child: Image.memory(bytes, fit: BoxFit.cover),
        ),
      ),
    );
  }

  Uint8List? _decodeImage(String data) {
    try {
      return base64Decode(data);
    } on Object {
      return null;
    }
  }
}

/// Persistent line above the composer when the last send never reached
/// the server. Dismissible, and retry resends the latest failed bubble.
/// It does not block the next send.
class _ChannelDownBar extends StatelessWidget {
  final String message;
  final VoidCallback onDismiss;
  final VoidCallback onRetry;
  final VoidCallback onCopyTrace;

  const _ChannelDownBar({
    required this.message,
    required this.onDismiss,
    required this.onRetry,
    required this.onCopyTrace,
  });

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Material(
      color: scheme.errorContainer,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(12, 6, 4, 6),
        child: Row(
          children: [
            Icon(Icons.cloud_off, size: 18, color: scheme.onErrorContainer),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                message,
                key: const ValueKey('channel-down'),
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: Theme.of(context).textTheme.bodySmall?.copyWith(
                  color: scheme.onErrorContainer,
                ),
              ),
            ),
            TextButton(
              onPressed: onRetry,
              style: TextButton.styleFrom(
                visualDensity: VisualDensity.compact,
                foregroundColor: scheme.onErrorContainer,
              ),
              child: Text(context.S.retry),
            ),
            IconButton(
              key: const ValueKey('copy-send-trace'),
              onPressed: onCopyTrace,
              visualDensity: VisualDensity.compact,
              icon: Icon(
                Icons.content_copy,
                size: 18,
                color: scheme.onErrorContainer,
              ),
              tooltip: context.S.chatCopySendTrace,
            ),
            IconButton(
              onPressed: onDismiss,
              visualDensity: VisualDensity.compact,
              icon: Icon(Icons.close, size: 18, color: scheme.onErrorContainer),
              tooltip: context.S.chatAcknowledge,
            ),
          ],
        ),
      ),
    );
  }
}

class _FailedSendLine extends ConsumerWidget {
  final ChatMessage message;
  final double maxWidth;

  const _FailedSendLine({required this.message, required this.maxWidth});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final errorColor = Theme.of(context).colorScheme.error;
    final raw = message.failureReason.trim();
    final reason = raw.isEmpty ? '' : userFacingSendFailure(message: raw);
    return ConstrainedBox(
      constraints: BoxConstraints(maxWidth: maxWidth),
      child: Padding(
        padding: const EdgeInsets.only(top: 4),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: [
            _failedSendActions(context, ref, errorColor),
            if (reason.isNotEmpty) _failedSendReason(reason, errorColor),
          ],
        ),
      ),
    );
  }

  Widget _failedSendActions(BuildContext context, WidgetRef ref, Color color) {
    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        Text(
          context.S.chatSendFailed,
          style: TextStyle(fontSize: 11, color: color),
        ),
        Text(' · ', style: TextStyle(fontSize: 11, color: color)),
        TextButton(
          onPressed: () => ref.read(botChatProvider.notifier).retry(message),
          style: TextButton.styleFrom(
            padding: const EdgeInsets.symmetric(horizontal: 4),
            minimumSize: Size.zero,
            tapTargetSize: MaterialTapTargetSize.shrinkWrap,
          ),
          child: Text(context.S.chatResend, style: const TextStyle(fontSize: 11)),
        ),
        TextButton(
          key: ValueKey('copy-send-trace-${message.id}'),
          onPressed: () async {
            final copiedLabel = context.S.chatSendTraceCopied;
            final text = SendTrace.instance.text(messageId: message.id);
            final fallback = ref.read(botChatProvider).sendTrace;
            final copied = text.isNotEmpty ? text : fallback;
            if (copied.isEmpty) return;
            await Clipboard.setData(ClipboardData(text: copied));
            if (!context.mounted) return;
            ScaffoldMessenger.of(context).showSnackBar(
              SnackBar(content: Text(copiedLabel)),
            );
          },
          style: TextButton.styleFrom(
            padding: const EdgeInsets.symmetric(horizontal: 4),
            minimumSize: Size.zero,
            tapTargetSize: MaterialTapTargetSize.shrinkWrap,
          ),
          child: Text(
            context.S.chatCopySendTrace,
            style: const TextStyle(fontSize: 11),
          ),
        ),
      ],
    );
  }

  Widget _failedSendReason(String reason, Color color) {
    return Text(
      reason,
      maxLines: 1,
      overflow: TextOverflow.ellipsis,
      style: TextStyle(fontSize: 11, color: color),
    );
  }
}

/// A reply that delivered files on the computer, before this phone has their
/// bytes. The banner is a chance to retry: the file stays on the desktop and
/// is read on demand, so a failed read is not the end of it.
class _LocalFileRow extends ConsumerWidget {
  final ChatMessage message;

  const _LocalFileRow({required this.message});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
    final count = message.localFilePaths.length;
    return Padding(
      padding: const EdgeInsets.only(top: 8),
      child: ActionChip(
        key: const ValueKey('chat-local-file-row'),
        avatar: Icon(Icons.attach_file, size: 18, color: theme.colorScheme.primary),
        label: Text(
          context.S.chatFilesOnDesktop(count),
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
        ),
        onPressed: () =>
            ref.read(botChatProvider.notifier).fetchLocalFiles(message.id),
      ),
    );
  }
}

class _ReplyFileChip extends StatelessWidget {
  final BotReplyFile file;

  const _ReplyFileChip({required this.file});

  Future<void> _open(BuildContext context) async {
    if (file.data.isEmpty) return;
    try {
      final bytes = base64Decode(file.data);
      final safe = file
          .displayName(context.S)
          .replaceAll(RegExp(r'[\\/:*?"<>|]'), '_');
      final dir = await getTemporaryDirectory();
      final path = '${dir.path}${Platform.pathSeparator}$safe';
      await File(path).writeAsBytes(bytes, flush: true);
      if (!context.mounted) return;
      await SharePlus.instance.share(
        ShareParams(
          files: [
            XFile(path, mimeType: file.mime.isNotEmpty ? file.mime : null),
          ],
        ),
      );
    } on Object {
      if (context.mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(context.S.chatFileParseFailed)));
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.only(top: 8),
      child: ActionChip(
        avatar: const Icon(Icons.attach_file, size: 18),
        label: Text(
          file.displayName(context.S),
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
        ),
        onPressed: file.data.isEmpty ? null : () => _open(context),
      ),
    );
  }
}

/// The bot's question — a text field for free answers/secrets, or option
/// chips for a choice. Secrets are sent via secret-fill, not the transcript.
/// A desktop handoff ask (login wall, payment) renders as [_TakeoverCard]
/// instead: the answer happens on the computer screen, not in this chat.
class _AskCard extends ConsumerStatefulWidget {
  final ChatMessage message;

  const _AskCard({required this.message});

  @override
  ConsumerState<_AskCard> createState() => _AskCardState();
}

class _AskCardState extends ConsumerState<_AskCard> {
  final _answerCtrl = TextEditingController();

  @override
  void dispose() {
    _answerCtrl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final question = widget.message.question;
    return Container(
      margin: const EdgeInsets.only(top: 8),
      padding: const EdgeInsets.all(10),
      decoration: BoxDecoration(
        color: theme.colorScheme.surface,
        borderRadius: BorderRadius.circular(10),
        border: Border.all(color: theme.colorScheme.outlineVariant),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(
                question.isSecret ? Icons.key : Icons.help_outline,
                size: 16,
                color: theme.colorScheme.primary,
              ),
              const SizedBox(width: 6),
              Expanded(
                child: Text(
                  question.question.isNotEmpty
                      ? question.question
                      : question.isSecret
                      ? context.S.chatSecretRequired(question.secretName)
                      : context.S.chatAnswerRequired,
                  style: theme.textTheme.bodyMedium?.copyWith(
                    fontWeight: FontWeight.w600,
                  ),
                ),
              ),
            ],
          ),
          if (question.isChoice) ...[
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 6,
              children: [
                for (final option in question.options)
                  ActionChip(
                    label: Text(option),
                    onPressed: () {
                      ref
                          .read(botChatProvider.notifier)
                          .answerQuestion(widget.message, option);
                    },
                  ),
              ],
            ),
          ] else ...[
            const SizedBox(height: 8),
            Row(
              children: [
                Expanded(
                  child: TextField(
                    controller: _answerCtrl,
                    obscureText: question.isSecret,
                    decoration: InputDecoration(
                      isDense: true,
                      hintText: question.isSecret
                          ? context.S.chatSecretHint
                          : context.S.chatAnswerHint,
                    ),
                  ),
                ),
                const SizedBox(width: 8),
                FilledButton(
                  onPressed: () {
                    final value = _answerCtrl.text.trim();
                    if (value.isEmpty) return;
                    _answerCtrl.clear();
                    ref
                        .read(botChatProvider.notifier)
                        .answerQuestion(widget.message, value);
                  },
                  child: Text(context.S.chatSubmit),
                ),
              ],
            ),
          ],
        ],
      ),
    );
  }
}

/// A desktop handoff ask: the bot stopped on a login wall / payment / captcha
/// and the person's step is ON the computer, not in this chat. Shows the wall
/// itself (the screenshot the desktop attached) plus a takeover button that
/// opens the computer view and claims the keyboard; no answer field — a typed
/// reply cannot complete this step.
class _TakeoverCard extends StatelessWidget {
  final ChatMessage message;
  final Bot bot;

  const _TakeoverCard({required this.message, required this.bot});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Container(
      margin: const EdgeInsets.only(top: 8),
      padding: const EdgeInsets.all(10),
      decoration: BoxDecoration(
        color: theme.colorScheme.surface,
        borderRadius: BorderRadius.circular(10),
        border: Border.all(color: theme.colorScheme.outlineVariant),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(
                Icons.desktop_windows,
                size: 16,
                color: theme.colorScheme.primary,
              ),
              const SizedBox(width: 6),
              Expanded(
                child: Text(
                  message.attentionReason.isNotEmpty
                      ? attentionReasonLabel(message.attentionReason, context.S)
                      : context.S.chatHandoffDefault,
                  style: theme.textTheme.bodyMedium?.copyWith(
                    fontWeight: FontWeight.w600,
                  ),
                ),
              ),
            ],
          ),
          if (message.images.isNotEmpty)
            _ReplyImage(image: message.images.first),
          const SizedBox(height: 8),
          FilledButton.icon(
            onPressed: () => context.push(
              '/bot/${Uri.encodeComponent(bot.id)}/desktop?takeover=1',
            ),
            icon: const Icon(Icons.touch_app_outlined),
            label: Text(context.S.chatTakeover),
          ),
        ],
      ),
    );
  }
}

/// The bot handed its desktop to the person — jump straight to the screen.
class _HandoffBanner extends StatelessWidget {
  final ChatMessage message;
  final Bot bot;

  const _HandoffBanner({required this.message, required this.bot});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Container(
      margin: const EdgeInsets.only(top: 8),
      padding: const EdgeInsets.all(10),
      decoration: BoxDecoration(
        color: theme.colorScheme.tertiaryContainer,
        borderRadius: BorderRadius.circular(10),
      ),
      child: Row(
        children: [
          Icon(
            Icons.desktop_windows,
            size: 18,
            color: theme.colorScheme.onTertiaryContainer,
          ),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              message.attentionReason.isNotEmpty
                  ? attentionReasonLabel(message.attentionReason, context.S)
                  : context.S.chatHandoffDefault,
              style: theme.textTheme.bodySmall?.copyWith(
                color: theme.colorScheme.onTertiaryContainer,
              ),
            ),
          ),
          TextButton(
            onPressed: () =>
                context.push('/bot/${Uri.encodeComponent(bot.id)}/desktop'),
            child: Text(context.S.chatHandoffView),
          ),
        ],
      ),
    );
  }
}

String _queueTag(ChatMessage message, AppLocalizations S) {
  // held = the person still holds the desktop keyboard (user_control).
  if (message.queueHeld) return S.chatQueueHeld;
  if (message.queuePosition > 0) {
    return S.chatQueuedPosition(message.queuePosition);
  }
  return S.chatQueuedBusy;
}

/// Bot 聊天左侧的会话列表抽屉（豆包式）：6 形态 BotAvatar + 简介 + 主用标记，点开切换会话。
/// 左滑收回到会话是 Drawer 的原生手势；管理入口去 bot 列表页。
class _BotListDrawer extends ConsumerWidget {
  const _BotListDrawer({
    required this.currentBotId,
    this.currentBotRunning = false,
  });

  final String currentBotId;
  final bool currentBotRunning;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final bots = ref.watch(botsProvider).bots;
    return SafeArea(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(
              AppSpacing.lg,
              AppSpacing.lg,
              AppSpacing.md,
              AppSpacing.sm,
            ),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    context.S.botsTitle,
                    style: theme.textTheme.titleMedium?.copyWith(
                      fontWeight: FontWeight.w700,
                    ),
                  ),
                ),
                IconButton(
                  tooltip: context.S.botsTitle,
                  onPressed: () => context.go('/'),
                  icon: const Icon(Icons.settings_outlined),
                ),
              ],
            ),
          ),
          const Divider(height: 1),
          Expanded(
            child: bots.isEmpty
                ? Padding(
                    padding: const EdgeInsets.all(AppSpacing.lg),
                    child: Text(
                      context.S.botsEmptyTitle,
                      style: theme.textTheme.bodySmall?.copyWith(
                        color: scheme.onSurfaceVariant,
                      ),
                    ),
                  )
                : ListView.separated(
                    padding: const EdgeInsets.symmetric(
                      horizontal: AppSpacing.sm,
                      vertical: AppSpacing.sm,
                    ),
                    itemCount: bots.length,
                    separatorBuilder: (_, _) => const SizedBox(height: 2),
                    itemBuilder: (context, index) {
                      final bot = bots[index];
                      final selected = bot.id == currentBotId;
                      return ListTile(
                        selected: selected,
                        selectedTileColor: scheme.primaryContainer.withValues(
                          alpha: 0.45,
                        ),
                        shape: RoundedRectangleBorder(
                          borderRadius: BorderRadius.circular(12),
                        ),
                        contentPadding: const EdgeInsets.symmetric(
                          horizontal: AppSpacing.md,
                          vertical: 2,
                        ),
                        leading: BotAvatar(
                          bot: bot,
                          radius: 17,
                          running: selected && currentBotRunning,
                        ),
                        title: Text(
                          bot.title,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: theme.textTheme.titleSmall?.copyWith(
                            fontWeight: selected
                                ? FontWeight.w700
                                : FontWeight.w600,
                          ),
                        ),
                        subtitle: bot.description.isNotEmpty
                            ? Text(
                                bot.description,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: theme.textTheme.bodySmall?.copyWith(
                                  color: scheme.onSurfaceVariant,
                                ),
                              )
                            : null,
                        trailing: bot.primary
                            ? Icon(
                                Icons.push_pin_outlined,
                                size: 16,
                                color: scheme.primary,
                              )
                            : Icon(
                                Icons.chevron_right_rounded,
                                size: 18,
                                color: scheme.onSurfaceVariant,
                              ),
                        onTap: () {
                          // 先抓路由再关抽屉：pop 之后这个 element 就没用了。
                          final router = GoRouter.of(context);
                          Navigator.pop(context);
                          if (bot.id != currentBotId) {
                            router.push(
                              '/bot/${Uri.encodeComponent(bot.id)}',
                            );
                          }
                        },
                      );
                    },
                  ),
          ),
        ],
      ),
    );
  }
}
