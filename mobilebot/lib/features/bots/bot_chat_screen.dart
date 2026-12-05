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
import '../../core/chat_ui.dart' show ChatComposer, ChatRole, MessageBubble;
import '../../core/locale.dart';
import '../../l10n/gen/app_localizations.dart';
import 'package:flutter_markdown_plus/flutter_markdown_plus.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import 'bot_chat_controller.dart';
import 'bot_models.dart';
import 'bots_controller.dart';
import 'send_trace.dart';
import '../../core/theme.dart';
import '../../core/ui_kit.dart'
    show BrandMark, LinkifiedText, linkifyMarkdownUrls, openExternalUrl;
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

  /// 语音助手模式（豆包式）：开启后自动聆听→识别即发送→朗读回复→再聆听。
  FlutterTts? _tts;
  bool _voiceMode = false;
  bool _ttsBusy = false;
  bool _relistenQueued = false;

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
      draftPrefix: () => _inputCtrl.text,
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
        if (!foreground) _stopVoiceMode();
      },
    );
    // 发送键跟随输入框内容：有字就可点。
    _inputCtrl.addListener(_onInputChanged);
  }

  // 输入框重绘只为一件事：有字时发送键可点（见 build 里的 sending）。
  void _onInputChanged() {
    if (mounted) setState(() {});
  }

  @override
  void dispose() {
    _lifecycle.dispose();
    // 先作废会话再拆输入框：stop() 的迟到回调不能写已释放的 controller。
    _voice.dispose();
    _tts?.stop();
    unawaited(_engine.stopSpeaking());
    _inputCtrl.removeListener(_onInputChanged);
    _inputCtrl.dispose();
    _scrollCtrl.dispose();
    super.dispose();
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
    final S = context.S;
    return _voice.statusText(
      listenSystem: S.chatListenSystem,
      listenLocal: S.chatListenLocal,
      recognizingSystem: S.chatRecognizingSystem,
      recognizingLocal: S.chatRecognizingLocal,
    );
  }

  /// 输入框的麦克风：识别词进输入框，人来编辑和发送。
  Future<void> _toggleListening() async {
    if (_voiceMode) return;
    _voice.mode = VoiceSessionMode.dictation;
    _voice.sink = ComposerVoiceSink(controller: _inputCtrl);
    await _voice.toggle();
  }

  /// 语音助手开关。开：立即进入聆听循环；关：停 ASR+TTS，回到手动输入。
  Future<void> _toggleVoiceMode() async {
    if (_voiceMode) {
      _stopVoiceMode();
      return;
    }
    if (!supportsVoiceInput || !supportsVoiceOutput) return;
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

  /// 一轮聆听的收口：识别词非空→自动发送；空（静默/超时）→稍后重新聆听。
  void _onTalkWords(String words, {required bool previewed}) {
    if (!mounted) return;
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
    ref.read(botChatProvider.notifier).send(text);
  }

  /// 语音助手的一轮聆听：开麦 → 识别 → 自动发送 → 播报 → 再聆听。
  Future<void> _voiceListen() async {
    if (!_voiceMode || _voice.listening || _ttsBusy) return;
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
      if (text.isNotEmpty) _speak(text);
      return;
    }
  }

  /// 分段播报：Kokoro 边合成边播，第一段出声不再等整段合成完；失败落到系统 TTS。
  /// 无论哪条路径结束都走 [_onVoiceTurnDone]，恢复聆听。
  Future<void> _speak(String text) async {
    final engine = ref.read(voiceEngineProvider);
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
              border: const OutlineInputBorder(),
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
      if (position.maxScrollExtent - position.pixels > 400) return;
      _scrollCtrl.animateTo(
        position.maxScrollExtent,
        duration: const Duration(milliseconds: 200),
        curve: Curves.easeOut,
      );
    });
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
    return Scaffold(
      key: _scaffoldKey,
      endDrawer: Drawer(child: _BotListDrawer(currentBotId: widget.bot.id)),
      appBar: AppBar(
        leading: IconButton(
          tooltip: context.S.cloudSessionList,
          onPressed: () {
            ref.read(botsProvider.notifier).refresh();
            _scaffoldKey.currentState?.openEndDrawer();
          },
          icon: const Icon(Icons.segment),
        ),
        titleSpacing: 0,
        title: Row(
          children: [
            const BrandMark(size: 26, tile: true),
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
                      color: (state.sending || state.activeRunId != null)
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
          if (botHasComputer(widget.bot.desktopMode))
            IconButton(
              tooltip: context.S.botsDesktopTooltip,
              icon: const Icon(Icons.desktop_windows_outlined),
              onPressed: () => context.push(
                '/bot/${Uri.encodeComponent(widget.bot.id)}/desktop',
              ),
            ),
          if (supportsVoiceInput && supportsVoiceOutput)
            IconButton(
              tooltip: _voiceMode
                  ? context.S.chatVoiceAssistantOff
                  : context.S.chatVoiceAssistantOn,
              icon: Icon(
                _voiceMode ? Icons.headset : Icons.headset_outlined,
                color: _voiceMode
                    ? Theme.of(context).colorScheme.primary
                    : null,
              ),
              onPressed: _toggleVoiceMode,
            ),
          IconButton(
            tooltip: context.S.chatStatusTooltip,
            icon: const Icon(Icons.fact_check_outlined),
            onPressed: () => context.push(
              '/bot/${Uri.encodeComponent(widget.bot.id)}/status',
            ),
          ),
          IconButton(
            tooltip: context.S.chatSettingsTooltip,
            icon: const Icon(Icons.settings_outlined),
            onPressed: () => context.push(
              '/bot/${Uri.encodeComponent(widget.bot.id)}/settings',
            ),
          ),
        ],
      ),
      body: Column(
        children: [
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
            child: state.loadingHistory
                ? const Center(child: CircularProgressIndicator())
                : _MessageList(scrollCtrl: _scrollCtrl, bot: widget.bot),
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
                : context.S.chatComposerHint,
            sending: state.sending && _inputCtrl.text.trim().isEmpty,
            onSend: () {
              final text = _inputCtrl.text;
              if (text.trim().isEmpty) return;
              _inputCtrl.clear();
              ref.read(botChatProvider.notifier).send(text);
            },
            textInputAction: TextInputAction.newline,
            onAttach:
                botHasComputer(widget.bot.desktopMode) &&
                    _uploadProgress == null
                ? _attach
                : null,
            attachTooltip: context.S.chatAttachTooltip,
            onMic: supportsVoiceInput
                ? (_voiceMode ? _voiceMic : _toggleListening)
                : null,
            listening: _voice.listening,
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

  const _MessageList({required this.scrollCtrl, required this.bot});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final messages = ref.watch(botChatProvider).messages;
    if (messages.isEmpty) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.symmetric(
            horizontal: AppSpacing.xxl + 8,
            vertical: AppSpacing.xl,
          ),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              BotAvatar(bot: bot, radius: 28),
              const SizedBox(height: AppSpacing.lg + 2),
              Text(
                context.S.chatEmptyGreeting(bot.title),
                textAlign: TextAlign.center,
                style: Theme.of(context).textTheme.titleMedium?.copyWith(
                  fontSize: 17,
                  height: 1.45,
                  color: Theme.of(context).colorScheme.onSurface,
                ),
              ),
              if (bot.description.isNotEmpty) ...[
                const SizedBox(height: AppSpacing.sm),
                Text(
                  bot.description,
                  textAlign: TextAlign.center,
                  maxLines: 3,
                  overflow: TextOverflow.ellipsis,
                  style: Theme.of(context).textTheme.bodySmall?.copyWith(
                    color: Theme.of(context).colorScheme.onSurfaceVariant,
                  ),
                ),
              ],
            ],
          ),
        ),
      );
    }
    return ListView.builder(
      controller: scrollCtrl,
      padding: const EdgeInsets.fromLTRB(
        AppSpacing.lg,
        AppSpacing.md,
        AppSpacing.lg,
        AppSpacing.sm,
      ),
      itemCount: messages.length,
      itemBuilder: (context, index) => _MessageBubble(
        message: messages[index],
        bot: bot,
        // foldPlanConfirmation: a later confirm sentence folds the plan's
        // run-it chip — the arrangement was already approved once.
        planConfirmed: messages
            .skip(index + 1)
            .any((m) => m.isUser && m.content == botConfirmTaskText),
      ),
    );
  }
}

class _MessageBubble extends ConsumerWidget {
  final ChatMessage message;
  final Bot bot;
  final bool planConfirmed;

  const _MessageBubble({
    required this.message,
    required this.bot,
    this.planConfirmed = false,
  });

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
    final isUser = message.isUser;
    final textColor = isUser
        ? theme.colorScheme.onPrimary
        : theme.colorScheme.onSurface;
    final bubbleWidth = MediaQuery.of(context).size.width * 0.82;
    final bubble = MessageBubble(
      role: isUser ? ChatRole.user : ChatRole.assistant,
      color: message.failed ? theme.colorScheme.errorContainer : null,
      maxWidth: bubbleWidth,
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
                ? LinkifiedText(
                    message.content,
                    style: TextStyle(color: textColor, height: 1.4),
                    linkStyle: TextStyle(
                      color: textColor,
                      height: 1.4,
                      fontWeight: FontWeight.w600,
                      decoration: TextDecoration.underline,
                      decorationColor: textColor,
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
          if (message.options.isNotEmpty && !message.optionsUsed)
            Padding(
              padding: const EdgeInsets.only(top: 8),
              child: Wrap(
                spacing: 8,
                runSpacing: 6,
                children: [
                  for (final option in message.options)
                    ActionChip(
                      label: Text(option),
                      onPressed: () => ref
                          .read(botChatProvider.notifier)
                          .pickOption(message, option),
                    ),
                ],
              ),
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
        ],
      ),
    );
    if (!message.failed) return bubble;
    return Column(
      crossAxisAlignment: isUser
          ? CrossAxisAlignment.end
          : CrossAxisAlignment.start,
      children: [
        bubble,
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
                      border: const OutlineInputBorder(),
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

/// Bot 聊天右侧的会话列表抽屉：全部 bot，色点 + 主用标记，点开切换会话。
/// 右滑收回到会话是 Drawer 的原生手势；管理入口去 bot 列表页。
class _BotListDrawer extends ConsumerWidget {
  const _BotListDrawer({required this.currentBotId});

  final String currentBotId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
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
                    style: theme.textTheme.titleSmall,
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
                        color: theme.colorScheme.onSurfaceVariant,
                      ),
                    ),
                  )
                : ListView(
                    children: [
                      for (final bot in bots)
                        ListTile(
                          selected: bot.id == currentBotId,
                          leading: Container(
                            width: 14,
                            height: 14,
                            decoration: BoxDecoration(
                              color: hexColor(bot.color),
                              shape: BoxShape.circle,
                            ),
                          ),
                          title: Text(
                            bot.title,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          trailing: bot.primary
                              ? Icon(
                                  Icons.push_pin_outlined,
                                  size: 16,
                                  color: theme.colorScheme.primary,
                                )
                              : const Icon(Icons.chevron_right),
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
                        ),
                    ],
                  ),
          ),
        ],
      ),
    );
  }
}
