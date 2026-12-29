import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart'
    show
        Clipboard,
        DeviceOrientation,
        HapticFeedback,
        SystemChrome,
        SystemUiMode;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:webview_flutter/webview_flutter.dart';
import 'package:webview_flutter_android/webview_flutter_android.dart';

import 'bot_api.dart';
import 'bot_desktop_android.dart';
import '../../core/locale.dart';
import '../../core/theme.dart';
import '../../core/ui_kit.dart' show AppLoading, BrandMark, EmptyState;
import 'bot_models.dart';
import 'bots_controller.dart';
import 'desktop_wake_text.dart';

/// 电脑画面 — the mobile counterpart of the desktop stage in the GUI's
/// DesktopBotWorkspace. The watch hold pins the bot's desktop while the page
/// is open; 唤醒 starts an idle one; 交还 hands it back to the bot.
class BotDesktopScreen extends ConsumerStatefulWidget {
  final Bot bot;

  /// 进入即申请键盘 — 聊天里的「接管」按钮带 takeover=1 跳转过来。
  final bool takeover;

  const BotDesktopScreen({super.key, required this.bot, this.takeover = false});

  @override
  ConsumerState<BotDesktopScreen> createState() => _BotDesktopScreenState();
}

class _BotDesktopScreenState extends ConsumerState<BotDesktopScreen>
    with WidgetsBindingObserver {
  static const _holdRefresh = Duration(seconds: 45);

  /// The hub's keyboard claim lapses after 20s (desktopControlTTL) — renew
  /// well inside it while the takeover switch is on.
  static const _claimRefresh = Duration(seconds: 10);

  /// One generation per open — a clock-based counter like the GUI's
  /// takeDesktopWatchEpoch: Hub compares epochs across every client of this
  /// user, so a random small int always loses to the GUI's Date.now() epochs
  /// and the watch gets silently dropped.
  static int _nextEpoch = DateTime.now().millisecondsSinceEpoch;

  final int _epoch = ++_nextEpoch;
  Timer? _holdTimer;
  Timer? _loadGuardTimer;
  Timer? _claimTimer;
  bool _claiming = false;

  BotDesktop _desktop = const BotDesktop();
  bool _waking = false;
  String _error = '';
  int _reloadTick = 0;

  /// Watch-only by default; 接管 flips to interactive when Hub allows it.
  bool _controlling = false;

  /// h264 like the desktop default; 'vnc' falls back to the noVNC page.
  String _viewer = 'h264';

  /// Floating pro console HUD visibility; collapses to a minimal corner pill.
  bool _hudVisible = true;

  /// Optional quick-key shortcut bar when actively controlling a desktop.
  bool _showShortcutBar = false;

  /// Current orientation preference (landscape default for desktop, portrait for Android phone).
  bool _landscape = true;

  final GlobalKey<_DesktopWebViewState> _webViewKey =
      GlobalKey<_DesktopWebViewState>();

  /// True until the first watch answers. Before that the "no picture" pane
  /// with its wake button is a guess — a running desktop would offer 唤醒
  /// for a moment. Show a bare spinner instead.
  bool _loadedOnce = false;

  /// One auto-claim after entering via the chat's 接管 button, attempted on
  /// the first watch that reports a controllable desktop. Cleared once the
  /// claim is attempted: a refusal (another device holds the keyboard) shows
  /// the busy snackbar once and must not retry every watch refresh.
  bool _takeoverPending = false;

  bool get _noComputer => widget.bot.desktopMode == 'none';

  /// A phone or tablet bot shows its own polled frame and injects touches
  /// over adb — no noVNC stage, no keyboard claim.
  bool _isAndroidOf(BotDesktop desktop) =>
      desktop.isAndroid || isAndroidDesktopType(widget.bot.desktopType);

  bool get _isAndroid => _isAndroidOf(_desktop);

  bool get _isHost =>
      _desktop.isHost || widget.bot.desktopType.trim().toLowerCase() == 'host';

  @override
  void initState() {
    super.initState();
    if (_noComputer) return;
    // 电脑画面横屏看 — desktop aspect ratios waste portrait; restore on exit.
    // An Android phone bot shows a portrait frame: landscape would letterbox
    // it into a sliver, so that one keeps the natural portrait. The bot list
    // carries the type; an old Hub leaves every bot on the landscape lock.
    final phoneBot = isAndroidDesktopType(widget.bot.desktopType) &&
        widget.bot.desktopType.trim() == 'android_phone';
    _landscape = !phoneBot;
    if (!phoneBot) {
      SystemChrome.setPreferredOrientations([
        DeviceOrientation.landscapeLeft,
        DeviceOrientation.landscapeRight,
      ]);
    }
    // 全屏画面：系统状态栏也收起，sticky 让首次触摸后自动恢复隐藏。
    SystemChrome.setEnabledSystemUIMode(SystemUiMode.immersiveSticky);
    _takeoverPending = widget.takeover;
    WidgetsBinding.instance.addObserver(this);
    _loadViewerPref();
    _hold(wake: false);
  }

  @override
  void dispose() {
    if (!_noComputer) {
      SystemChrome.setPreferredOrientations([DeviceOrientation.portraitUp]);
      SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge);
      WidgetsBinding.instance.removeObserver(this);
      _holdTimer?.cancel();
      _loadGuardTimer?.cancel();
      _claimTimer?.cancel();
      // Let the desktop idle-sleep once nobody is watching.
      unawaited(_release());
      if (_controlling && !_isAndroid) unawaited(_releaseControl());
    }
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (_noComputer) return;
    if (state == AppLifecycleState.resumed && mounted) {
      _hold();
      return;
    }
    // Backgrounded: stop renewing the watch hold — the server-side TTL
    // lapses on its own and the desktop can idle-sleep. A phone in a
    // pocket must not pin the screen awake (or keep streaming video).
    if (state == AppLifecycleState.paused ||
        state == AppLifecycleState.hidden ||
        state == AppLifecycleState.detached) {
      _holdTimer?.cancel();
      _claimTimer?.cancel();
      if (_controlling && !_isAndroid) {
        _pausedWithControl = true;
        // Drop the keyboard hold right away instead of letting another
        // device wait out the 20s TTL; on resume _hold() re-claims.
        unawaited(_releaseControl());
      }
    }
  }

  Future<void> _loadViewerPref() async {
    final prefs = await SharedPreferences.getInstance();
    final saved = prefs.getString('mobilebot.desktop.viewer');
    if (saved == 'vnc' && mounted) setState(() => _viewer = 'vnc');
  }

  Future<void> _saveViewerPref(String viewer) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString('mobilebot.desktop.viewer', viewer);
  }

  BotApi? get _api => ref.read(botApiProvider);

  Future<void> _hold({bool wake = false}) async {
    final api = _api;
    if (api == null || !mounted) return;
    if (wake) setState(() => _waking = true);
    _loadGuardTimer?.cancel();
    _loadGuardTimer = Timer(const Duration(seconds: 80), () {
      if (mounted && _waking) {
        setState(() {
          _waking = false;
          _error = context.S.dtWakeTimeout;
        });
      }
    });
    try {
      final desktop = await api.watchDesktop(
        widget.bot.id,
        epoch: _epoch,
        wake: wake,
      );
      if (!mounted) return;
      _loadGuardTimer?.cancel();
      setState(() {
        // Reloading the keyed WebView drops the stream and flashes black.
        // Only rebuild when the viewer URL itself changed (a new handoff
        // token or another computer), not on every 45s hold refresh.
        final urlChanged = _desktop.novncUrl != desktop.novncUrl;
        _desktop = desktop;
        _loadedOnce = true;
        _waking = false;
        _error = '';
        // An Android bot has no keyboard claim to lose: the toggle stays
        // where the person put it across the 45s hold refreshes.
        if (!_isAndroidOf(desktop) && !desktop.userControl) {
          _controlling = false;
        }
        if (urlChanged) _reloadTick++;
      });
      // No keyboard reconcile on the android lane: adb input needs no
      // grant, and the claim endpoints belong to the Linux stage.
      if (!_isAndroidOf(desktop)) _reconcileControl(desktop.inputGranted);
      if (_takeoverPending && desktop.isRunning) {
        _takeoverPending = false;
        if (_isAndroidOf(desktop)) {
          if (mounted) setState(() => _controlling = true);
        } else if (desktop.userControl) {
          unawaited(_setControlling(true));
        }
      }
      _scheduleHold();
    } on Object catch (error) {
      if (!mounted) return;
      _loadGuardTimer?.cancel();
      setState(() {
        _loadedOnce = true;
        _waking = false;
        _error = _wakeFailureText(error);
      });
      _scheduleHold();
    }
  }

  void _scheduleHold() {
    _holdTimer?.cancel();
    _holdTimer = Timer(_holdRefresh, () => _hold());
  }

  Future<void> _release() async {
    BotApi? api;
    try {
      // Called from dispose() — WidgetRef may already be torn down.
      api = _api;
    } on Object {
      return;
    }
    if (api == null) return;
    try {
      await api.watchDesktop(widget.bot.id, epoch: _epoch, release: true);
    } on Object {
      // Release is best-effort; the hold expires on its own.
    }
  }

  /// True while the takeover switch is on but we released the claim for a
  /// background pause — the next reconcile grabs it back silently instead
  /// of reporting a loss we caused ourselves.
  bool _pausedWithControl = false;

  /// Release this device's keyboard claim — best-effort like the watch
  /// release; the 20s TTL covers a dropped call.
  Future<void> _releaseControl() async {
    try {
      await _api?.setDesktopControl(widget.bot.id, hold: false);
    } on Object {
      // Best-effort — the claim lapses on its own.
    }
  }

  /// The takeover switch is a claim, not a local flag: ask the hub for the
  /// keyboard and only flip on when this device actually got it. A phone or
  /// tablet has no claim lane — adb input needs no grant, so the switch is
  /// a plain local toggle.
  Future<void> _setControlling(bool value) async {
    final api = _api;
    if (api == null || _claiming) return;
    if (_isAndroid) {
      setState(() => _controlling = value);
      return;
    }
    if (!value) {
      _claimTimer?.cancel();
      _pausedWithControl = false;
      setState(() => _controlling = false);
      unawaited(_releaseControl());
      return;
    }
    setState(() => _claiming = true);
    try {
      final granted = await api.setDesktopControl(widget.bot.id, hold: true);
      if (!mounted) return;
      if (granted) {
        setState(() => _controlling = true);
        _scheduleClaim();
      } else {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(context.S.dtBusyOther)));
      }
    } on Object catch (error) {
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(failureMessage(error))));
      }
    } finally {
      if (mounted) setState(() => _claiming = false);
    }
  }

  void _scheduleClaim() {
    _claimTimer?.cancel();
    _claimTimer = Timer(_claimRefresh, _renewClaim);
  }

  /// Re-claims inside the TTL. A refusal means another device took the
  /// keyboard since — hand the switch back to watch-only.
  Future<void> _renewClaim() async {
    if (!_controlling) return;
    final granted = await _grabControl();
    if (!mounted || granted != false) return;
    setState(() => _controlling = false);
    ScaffoldMessenger.of(
      context,
    ).showSnackBar(SnackBar(content: Text(context.S.dtHandedOver)));
  }

  /// One claim round-trip — shared by the switch, the renewal tick and the
  /// resume path. Returns null when the request itself failed (transient
  /// network): the switch then stays on and the next tick retries, since a
  /// dropped packet is not another machine taking the keyboard.
  Future<bool?> _grabControl() async {
    final api = _api;
    if (api == null) return null;
    try {
      final granted = await api.setDesktopControl(widget.bot.id, hold: true);
      if (_controlling) _scheduleClaim();
      return granted;
    } on Object {
      if (_controlling) _scheduleClaim();
      return null;
    }
  }

  /// Every watch refresh reports who holds the keyboard. A lost grant while
  /// the switch is on is either another device claiming it or our own claim
  /// lapsing (pause release, a missed renewal) — try one silent re-grab and
  /// only a real refusal hands the switch back to watch-only.
  void _reconcileControl(bool inputGranted) {
    if (!_controlling || inputGranted) {
      if (_controlling && _claimTimer == null) _scheduleClaim();
      return;
    }
    final wasPaused = _pausedWithControl;
    _pausedWithControl = false;
    unawaited(
      _grabControl().then((granted) {
        if (!mounted || granted != false) return;
        setState(() => _controlling = false);
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text(
              wasPaused ? context.S.dtBusyOther : context.S.dtHandedOver,
            ),
          ),
        );
      }),
    );
  }

  String _wakeFailureText(Object error) {
    final named = desktopWakeFailureText(error);
    if (named != error.toString()) return named;
    return failureMessage(error);
  }

  /// Mirrors `h264FrameSrc` in the desktop GUI: swap the noVNC page for the
  /// H.264 player, keeping view_only and naming the noVNC page as fallback.
  String _viewerSrc(String vncSrc) {
    if (vncSrc.isEmpty || _viewer != 'h264') return vncSrc;
    final hashAt = vncSrc.indexOf('#');
    final base = hashAt >= 0 ? vncSrc.substring(0, hashAt) : vncSrc;
    final queryAt = base.indexOf('?');
    final path = queryAt >= 0 ? base.substring(0, queryAt) : base;
    final query = queryAt >= 0 ? base.substring(queryAt + 1) : '';
    final slash = path.lastIndexOf('/');
    if (path.substring(slash + 1) != 'vnc.html') return vncSrc;
    final viewOnly =
        query
            .split('&')
            .where((part) => part.startsWith('view_only='))
            .firstOrNull ??
        'view_only=1';
    // Watch-only on a phone gets a slightly narrower stream to save mobile
    // bandwidth while keeping text sharp and motion smooth. Takeover keeps
    // the native stream for precision.
    final stream = viewOnly == 'view_only=1' ? '&w=1080&fps=15' : '';
    // Android WebView rasterizes canvas.drawImage(VideoFrame) through a
    // 16-bit ordered-dither path (halftone dots) — force the fmp4 <video>
    // pipeline instead, which composites in hardware.
    final fallback = 'vnc.html${query.isNotEmpty ? '?$query' : ''}';
    return '${path.substring(0, slash + 1)}h264.html?$viewOnly$stream&mse=1&vnc=${Uri.encodeComponent(fallback)}';
  }

  String _watchUrl() {
    final api = _api;
    if (api == null || _desktop.novncUrl.isEmpty) return '';
    var src = api.absoluteUrl(_desktop.novncUrl);
    final viewOnly = _controlling && (_isAndroid || _isHost || _desktop.userControl) ? '0' : '1';
    final separator = src.contains('?') ? '&' : '?';
    if (!src.contains('view_only=')) {
      src = '$src${separator}view_only=$viewOnly';
    } else {
      src = src.replaceAll(RegExp(r'view_only=\d'), 'view_only=$viewOnly');
    }
    return _viewerSrc(src);
  }

  /// Maintenance sheet: desktop proxy mode (user-level route) and
  /// restart/reset of the caller's pooled computer.
  Future<void> _computerSheet() async {
    final api = _api;
    if (api == null) return;
    final messenger = ScaffoldMessenger.of(context);
    DesktopComputerCaps caps;
    DesktopProxyMode proxy;
    try {
      caps = await api.desktopComputer();
      proxy = await api.desktopProxyMode();
    } on Object catch (error) {
      messenger.showSnackBar(SnackBar(content: Text(failureMessage(error))));
      return;
    }
    if (!mounted) return;
    await showModalBottomSheet<void>(
      context: context,
      showDragHandle: true,
      builder: (context) => StatefulBuilder(
        builder: (context, setSheet) {
          String proxyLabel(String mode) => switch (mode) {
            'proxy' => context.S.dtProxyAlways,
            'direct' => context.S.dtProxyDirect,
            'smart' || '' => context.S.dtProxySmart,
            _ => mode,
          };

          Future<void> pickProxy(String? mode) async {
            if (mode == null || proxy.locked) return;
            try {
              final next = await api.setDesktopProxyMode(mode);
              setSheet(() {
                proxy = next;
              });
              if (context.mounted && !next.applied) {
                messenger.showSnackBar(
                  SnackBar(
                    content: Text(
                      next.warning.isNotEmpty
                          ? next.warning
                          : context.S.dtSavedNextOpen,
                    ),
                  ),
                );
              }
            } on Object catch (error) {
              messenger.showSnackBar(
                SnackBar(content: Text(failureMessage(error))),
              );
            }
          }

          Future<void> computerAction(String action, String title) async {
            final S = context.S;
            var force = false;
            final ok = await showDialog<bool>(
              context: context,
              builder: (context) => StatefulBuilder(
                builder: (context, setDialog) => AlertDialog(
                  title: Text(title),
                  content: Column(
                    mainAxisSize: MainAxisSize.min,
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        action == 'reset'
                            ? context.S.dtResetWarning
                            : context.S.dtRestartWarning,
                      ),
                      CheckboxListTile(
                        value: force,
                        onChanged: (v) => setDialog(() => force = v ?? false),
                        title: Text(context.S.dtForceSkip),
                        controlAffinity: ListTileControlAffinity.leading,
                        contentPadding: EdgeInsets.zero,
                      ),
                    ],
                  ),
                  actions: [
                    TextButton(
                      onPressed: () => Navigator.pop(context, false),
                      child: Text(context.S.cancel),
                    ),
                    FilledButton(
                      onPressed: () => Navigator.pop(context, true),
                      child: Text(title),
                    ),
                  ],
                ),
              ),
            );
            if (ok != true || !context.mounted) return;
            try {
              final result = await api.desktopComputerAction(
                action,
                force: force,
              );
              messenger.showSnackBar(
                SnackBar(
                  content: Text(
                    result.status.isNotEmpty
                        ? '$title：${result.status}'
                        : S.dtActionDone(title),
                  ),
                ),
              );
              if (context.mounted) Navigator.pop(context);
            } on Object catch (error) {
              messenger.showSnackBar(
                SnackBar(content: Text(failureMessage(error))),
              );
            }
          }

          return SafeArea(
            child: ListView(
              shrinkWrap: true,
              padding: const EdgeInsets.fromLTRB(
                AppSpacing.xl,
                0,
                AppSpacing.xl,
                AppSpacing.xxl,
              ),
              children: [
                Text(
                  context.S.dtProxyMode,
                  style: Theme.of(context).textTheme.titleSmall,
                ),
                if (proxy.locked)
                  Padding(
                    padding: const EdgeInsets.only(
                      top: AppSpacing.xs,
                      bottom: AppSpacing.xs,
                    ),
                    child: Text(context.S.dtProxyLocked),
                  ),
                RadioGroup<String>(
                  groupValue: proxy.userMode,
                  onChanged: proxy.locked ? (_) {} : pickProxy,
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      for (final mode in const ['', 'smart', 'direct', 'proxy'])
                        RadioListTile<String>(
                          value: mode,
                          enabled: !proxy.locked,
                          title: Text(
                            mode.isEmpty
                                ? context.S.dtProxyFollowTenant(
                                    proxyLabel(
                                      proxy.tenantDefault.isEmpty
                                          ? 'smart'
                                          : proxy.tenantDefault,
                                    ),
                                  )
                                : proxyLabel(mode),
                          ),
                          dense: true,
                          contentPadding: EdgeInsets.zero,
                        ),
                    ],
                  ),
                ),
                const Divider(height: AppSpacing.xxl),
                Text(
                  context.S.dtMaintenance,
                  style: Theme.of(context).textTheme.titleSmall,
                ),
                const SizedBox(height: AppSpacing.xs),
                Wrap(
                  spacing: AppSpacing.sm,
                  runSpacing: AppSpacing.sm,
                  children: [
                    FilledButton.tonalIcon(
                      onPressed: caps.restartAllowed
                          ? () => computerAction('restart', context.S.dtRestart)
                          : null,
                      icon: const Icon(Icons.restart_alt),
                      label: Text(context.S.dtRestart),
                    ),
                    FilledButton.tonalIcon(
                      onPressed: caps.resetAllowed
                          ? () => computerAction('reset', context.S.dtReset)
                          : null,
                      icon: const Icon(Icons.restore),
                      label: Text(context.S.dtReset),
                    ),
                  ],
                ),
                if (!caps.restartAllowed && !caps.resetAllowed)
                  Padding(
                    padding: const EdgeInsets.only(top: AppSpacing.xs),
                    child: Text(
                      context.S.dtMaintenanceUnavailable,
                      style: Theme.of(context).textTheme.bodySmall,
                    ),
                  ),
              ],
            ),
          );
        },
      ),
    );
  }

  void _exitDesktop() {
    if (Navigator.of(context).canPop()) {
      Navigator.of(context).pop();
    } else {
      context.go('/bot/${Uri.encodeComponent(widget.bot.id)}');
    }
  }

  void _toggleOrientation() {
    HapticFeedback.selectionClick();
    final nextLandscape = !_landscape;
    setState(() => _landscape = nextLandscape);
    SystemChrome.setPreferredOrientations(
      nextLandscape
          ? const [
              DeviceOrientation.landscapeLeft,
              DeviceOrientation.landscapeRight,
            ]
          : const [DeviceOrientation.portraitUp],
    );
  }

  Future<void> _toggleViewer() async {
    if (_isAndroid) return;
    HapticFeedback.selectionClick();
    final next = _viewer == 'h264' ? 'vnc' : 'h264';
    setState(() {
      _viewer = next;
      _reloadTick++;
    });
    await _saveViewerPref(next);
  }

  Future<void> _handBackDesktop() async {
    final S = context.S;
    final messenger = ScaffoldMessenger.of(context);
    try {
      await _api?.handBackDesktop(widget.bot.id);
      if (mounted && _controlling && !_isAndroid) {
        unawaited(_setControlling(false));
      }
      messenger.showSnackBar(SnackBar(content: Text(S.dtHandedBack)));
    } on Object catch (error) {
      messenger.showSnackBar(SnackBar(content: Text(failureMessage(error))));
    }
  }

  Future<void> _pasteClipboardToDesktop() async {
    final data = await Clipboard.getData(Clipboard.kTextPlain);
    final text = data?.text ?? '';
    if (text.isEmpty) return;
    HapticFeedback.selectionClick();
    _webViewKey.currentState?.sendText(text);
  }

  @override
  Widget build(BuildContext context) {
    if (_noComputer) {
      return Scaffold(
        appBar: AppBar(
          title: Row(
            children: [
              const BrandMark(size: 26, tile: true),
              const SizedBox(width: AppSpacing.sm + 2),
              Flexible(
                child: Text(
                  context.S.dtTitle(widget.bot.title),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
              ),
            ],
          ),
        ),
        body: EmptyState(
          icon: Icons.desktop_access_disabled_outlined,
          title: context.S.dtNoComputer,
        ),
      );
    }
    final theme = Theme.of(context);
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final url = _watchUrl();
    final canToggleControl =
        _desktop.isRunning &&
        (_isAndroid || _desktop.userControl) &&
        !_claiming;

    return Scaffold(
      backgroundColor: const Color(0xFF080A0E),
      body: Stack(
        children: [
          Positioned.fill(child: _buildBody(url, theme, isZh)),

          // Top Pro Console HUD (collapsible to a tiny corner pill)
          SafeArea(
            child: Align(
              alignment: _hudVisible ? Alignment.topCenter : Alignment.topLeft,
              child: Padding(
                padding: const EdgeInsets.fromLTRB(10, 8, 10, 0),
                child: _hudVisible
                    ? _DesktopConsoleHud(
                        botTitle: widget.bot.title,
                        isRunning: _desktop.isRunning,
                        waking: _waking,
                        controlling: _controlling,
                        claiming: _claiming,
                        canToggleControl: canToggleControl,
                        isAndroid: _isAndroid,
                        isHost: _isHost,
                        viewer: _viewer,
                        landscape: _landscape,
                        showShortcutBar: _showShortcutBar,
                        isZh: isZh,
                        onBack: _exitDesktop,
                        onToggleControl: canToggleControl
                            ? () {
                                HapticFeedback.selectionClick();
                                _setControlling(!_controlling);
                              }
                            : null,
                        onToggleViewer: (_isAndroid || _isHost) ? null : _toggleViewer,
                        onToggleShortcuts:
                            (!_isAndroid && _controlling && _desktop.isRunning)
                            ? () {
                                HapticFeedback.selectionClick();
                                setState(
                                  () => _showShortcutBar = !_showShortcutBar,
                                );
                              }
                            : null,
                        onHandback: _handBackDesktop,
                        onToggleOrientation: _toggleOrientation,
                        onRefresh: () {
                          HapticFeedback.selectionClick();
                          _hold();
                        },
                        onMaintenance: _computerSheet,
                        onHideHud: () {
                          HapticFeedback.selectionClick();
                          setState(() => _hudVisible = false);
                        },
                      )
                    : _CollapsedHudPill(
                        controlling: _controlling,
                        isRunning: _desktop.isRunning,
                        onExpand: () {
                          HapticFeedback.selectionClick();
                          setState(() => _hudVisible = true);
                        },
                        onBack: _exitDesktop,
                      ),
              ),
            ),
          ),

          // Attention banner positioned cleanly below the HUD
          if (_desktop.attentionReason.isNotEmpty)
            Positioned(
              top: _hudVisible ? 64 : 14,
              left: 64,
              right: 64,
              child: IgnorePointer(
                child: Center(
                  child: Container(
                    padding: const EdgeInsets.symmetric(
                      horizontal: 12,
                      vertical: 6,
                    ),
                    decoration: BoxDecoration(
                      color: theme.colorScheme.tertiaryContainer.withValues(
                        alpha: 0.9,
                      ),
                      borderRadius: BorderRadius.circular(18),
                      border: Border.all(
                        color: Colors.white.withValues(alpha: 0.14),
                      ),
                    ),
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        Icon(
                          Icons.notifications_active_outlined,
                          size: 14,
                          color: theme.colorScheme.onTertiaryContainer,
                        ),
                        const SizedBox(width: 6),
                        Flexible(
                          child: Text(
                            attentionReasonLabel(
                              _desktop.attentionReason,
                              context.S,
                            ),
                            maxLines: 2,
                            overflow: TextOverflow.ellipsis,
                            style: theme.textTheme.bodySmall?.copyWith(
                              color: theme.colorScheme.onTertiaryContainer,
                              fontWeight: FontWeight.w500,
                            ),
                          ),
                        ),
                      ],
                    ),
                  ),
                ),
              ),
            ),

          // Optional bottom quick-key shortcut dock during active desktop takeover
          if (_showShortcutBar &&
              _controlling &&
              !_isAndroid &&
              _desktop.isRunning)
            SafeArea(
              child: Align(
                alignment: Alignment.bottomCenter,
                child: Padding(
                  padding: const EdgeInsets.fromLTRB(12, 0, 12, 10),
                  child: _DesktopShortcutBar(
                    isZh: isZh,
                    onSendKey: (key, {ctrl = false}) {
                      HapticFeedback.selectionClick();
                      _webViewKey.currentState?.sendKey(key, ctrl: ctrl);
                    },
                    onPaste: _pasteClipboardToDesktop,
                    onClose: () => setState(() => _showShortcutBar = false),
                  ),
                ),
              ),
            ),
        ],
      ),
    );
  }

  Widget _buildBody(String url, ThemeData theme, bool isZh) {
    final api = _api;
    if (_desktop.isRunning && url.isNotEmpty) {
      // Keyed so toggling view/control or the player reloads the page.
      // Works for Linux desktops (h264/vnc), Android redroid (h264.html),
      // and registered hardware computers (view.html WebSocket stream).
      return DesktopWebView(
        key: _webViewKey,
        url: url,
        viewer: _viewer,
        reloadNonce: '$url#$_reloadTick#$_controlling',
        onSwitchViewer: (_isAndroid || _isHost) ? null : _toggleViewer,
      );
    }
    if (_isAndroid && api != null) {
      // Fallback for older desktopd that did not publish an H.264 stream URL.
      return AndroidDesktopBody(
        key: ValueKey('android#${widget.bot.id}'),
        api: api,
        botId: widget.bot.id,
        controlling: _controlling,
      );
    }
    if (!_loadedOnce && _error.isEmpty) {
      return const AppLoading();
    }
    return Center(
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 420),
        child: Container(
          margin: const EdgeInsets.symmetric(horizontal: 24),
          padding: const EdgeInsets.all(24),
          decoration: BoxDecoration(
            color: const Color(0xFF12151C),
            borderRadius: BorderRadius.circular(20),
            border: Border.all(color: Colors.white.withValues(alpha: 0.1)),
          ),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Container(
                width: 52,
                height: 52,
                decoration: BoxDecoration(
                  color: _waking
                      ? const Color(0xFF3B82F6).withValues(alpha: 0.16)
                      : (_error.isNotEmpty
                            ? const Color(0xFFEF4444).withValues(alpha: 0.16)
                            : Colors.white.withValues(alpha: 0.08)),
                  borderRadius: BorderRadius.circular(14),
                ),
                alignment: Alignment.center,
                child: _waking
                    ? const SizedBox(
                        width: 24,
                        height: 24,
                        child: CircularProgressIndicator(strokeWidth: 2.4),
                      )
                    : Icon(
                        _error.isNotEmpty
                            ? Icons.cloud_off_rounded
                            : Icons.desktop_windows_outlined,
                        size: 26,
                        color: _error.isNotEmpty
                            ? const Color(0xFFF87171)
                            : Colors.white70,
                      ),
              ),
              const SizedBox(height: 14),
              Text(
                widget.bot.title,
                style: theme.textTheme.titleMedium?.copyWith(
                  color: Colors.white,
                  fontWeight: FontWeight.w700,
                ),
              ),
              const SizedBox(height: 6),
              Text(
                _waking
                    ? context.S.dtWaking
                    : _error.isNotEmpty
                    ? _error
                    : (_desktop.desktopState.trim() == 'occupied'
                          ? (isZh
                                ? '这台硬件电脑正在被其他任务使用，待其完成后可继续'
                                : 'This hardware computer is currently in use by another task.')
                          : context.S.dtNoPicture),
                textAlign: TextAlign.center,
                style: theme.textTheme.bodyMedium?.copyWith(
                  color: Colors.white60,
                  height: 1.45,
                ),
              ),
              const SizedBox(height: 20),
              if (!_waking)
                Wrap(
                  spacing: 10,
                  runSpacing: 8,
                  alignment: WrapAlignment.center,
                  children: [
                    FilledButton.icon(
                      onPressed: () => _hold(wake: true),
                      icon: const Icon(Icons.power_settings_new_rounded, size: 18),
                      label: Text(context.S.dtWake),
                    ),
                    OutlinedButton.icon(
                      onPressed: _computerSheet,
                      style: OutlinedButton.styleFrom(
                        foregroundColor: Colors.white70,
                        side: BorderSide(
                          color: Colors.white.withValues(alpha: 0.18),
                        ),
                      ),
                      icon: const Icon(Icons.tune_rounded, size: 18),
                      label: Text(
                        isZh ? '电脑维护' : context.S.dtComputerMaintenance,
                      ),
                    ),
                  ],
                ),
            ],
          ),
        ),
      ),
    );
  }
}

/// noVNC / h264.html stage. The page itself translates touch into mouse and
/// keyboard events; the token in the URL is the credential.
class DesktopWebView extends StatefulWidget {
  final String url;
  final String viewer;
  final String reloadNonce;
  final VoidCallback? onSwitchViewer;

  const DesktopWebView({
    super.key,
    required this.url,
    this.viewer = 'h264',
    this.reloadNonce = '',
    this.onSwitchViewer,
  });

  @override
  State<DesktopWebView> createState() => _DesktopWebViewState();
}

class _DesktopWebViewState extends State<DesktopWebView> {
  late final WebViewController _controller;
  late final Widget _webView;
  double _progress = 0;
  String _loadError = '';

  @override
  void didUpdateWidget(covariant DesktopWebView oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.url != widget.url ||
        oldWidget.reloadNonce != widget.reloadNonce) {
      setState(() {
        _progress = 0;
        _loadError = '';
      });
      _controller.loadRequest(Uri.parse(widget.url));
    }
  }

  /// Dispatches a synthetic keydown/keyup event into the remote noVNC/H.264/host page.
  void sendKey(String key, {bool ctrl = false}) {
    final safeKey = jsonEncode(key);
    final code = _domKeyCode(key);
    final safeCode = jsonEncode(code);
    final js = '''
      (function() {
        var target = document.activeElement || document.querySelector('canvas') || document.body;
        if (!target) return;
        var init = { key: $safeKey, code: $safeCode, ctrlKey: ${ctrl ? 'true' : 'false'}, bubbles: true, cancelable: true };
        target.dispatchEvent(new KeyboardEvent('keydown', init));
        target.dispatchEvent(new KeyboardEvent('keyup', init));
      })();
    ''';
    unawaited(_controller.runJavaScript(js));
  }

  static String _domKeyCode(String key) {
    if (key.length == 1) {
      final upper = key.toUpperCase();
      final cu = upper.codeUnitAt(0);
      if (cu >= 65 && cu <= 90) return 'Key$upper';
      if (cu >= 48 && cu <= 57) return 'Digit$upper';
      if (key == ' ') return 'Space';
    }
    return key;
  }

  /// Sends clipboard text into the remote desktop page (noVNC RFB clipboard or
  /// active input / synthetic key dispatch).
  void sendText(String text) {
    final encoded = jsonEncode(text);
    final js = '''
      (function() {
        var text = $encoded;
        if (typeof window.__maclawTypeText === 'function') {
          window.__maclawTypeText(text);
          return;
        }
        if (window.UI && window.UI.rfb && typeof window.UI.rfb.clipboardPasteFrom === 'function') {
          window.UI.rfb.clipboardPasteFrom(text);
          return;
        }
        var target = document.activeElement || document.querySelector('canvas') || document.body;
        if (!target) return;
        for (var i = 0; i < text.length; i++) {
          var ch = text[i];
          target.dispatchEvent(new KeyboardEvent('keydown', { key: ch, bubbles: true, cancelable: true }));
          target.dispatchEvent(new KeyboardEvent('keyup', { key: ch, bubbles: true, cancelable: true }));
        }
      })();
    ''';
    unawaited(_controller.runJavaScript(js));
  }

  // ── Pinch zoom ──────────────────────────────────────────────────────────
  // Raw Listener, NOT InteractiveViewer: the viewer's scale recognizer wins
  // the gesture arena on one-finger drags too (it returns early for disabled
  // pan, but the platform view still gets a cancel) — that would kill the
  // single-finger remote mouse. A Listener never claims the arena, so
  // one-finger events reach the page untouched while two fingers drive the
  // transform below.
  final _zoom = TransformationController();
  final _pointers = <int, Offset>{};
  bool _pinching = false;
  Offset _pinchFocalStart = Offset.zero;
  double _pinchDistanceStart = 1;
  Matrix4 _pinchMatrixStart = Matrix4.identity();
  Size _viewportSize = Size.zero;

  static const _minScale = 1.0;
  static const _maxScale = 4.0;

  @override
  void initState() {
    super.initState();
    _controller = WebViewController()
      ..setJavaScriptMode(JavaScriptMode.unrestricted)
      ..setBackgroundColor(const Color(0xFF000000))
      ..setNavigationDelegate(
        NavigationDelegate(
          onProgress: (progress) {
            if (mounted) setState(() => _progress = progress / 100);
          },
          onWebResourceError: (error) {
            if (mounted && error.isForMainFrame == true) {
              setState(
                () => _loadError = context.S.dtLoadFailed(error.errorCode),
              );
            }
          },
        ),
      )
      ..loadRequest(Uri.parse(widget.url));
    _webView = _buildWebView();
  }

  @override
  void dispose() {
    _zoom.dispose();
    super.dispose();
  }

  /// The default SurfaceTexture platform-view path re-rasterizes WebView
  /// content through a GL texture — on some devices that samples at reduced
  /// depth and shows up as a halftone dot grid over the whole picture.
  /// Hybrid composition embeds the real Android WebView so it composites
  /// straight to the screen in hardware.
  Widget _buildWebView() {
    PlatformWebViewWidgetCreationParams params =
        PlatformWebViewWidgetCreationParams(
          controller: _controller.platform,
          layoutDirection: TextDirection.ltr,
          gestureRecognizers: const <Factory<OneSequenceGestureRecognizer>>{},
        );
    if (WebViewPlatform.instance is AndroidWebViewPlatform) {
      params =
          AndroidWebViewWidgetCreationParams.fromPlatformWebViewWidgetCreationParams(
            params,
            displayWithHybridComposition: true,
          );
    }
    return WebViewWidget.fromPlatformCreationParams(params: params);
  }

  void _onPointerDown(PointerDownEvent event) {
    _pointers[event.pointer] = event.localPosition;
    if (_pointers.length == 2) _beginPinch();
  }

  void _onPointerMove(PointerMoveEvent event) {
    if (!_pointers.containsKey(event.pointer)) return;
    _pointers[event.pointer] = event.localPosition;
    if (_pointers.length >= 2) {
      if (!_pinching) _beginPinch();
      _updatePinch();
    }
  }

  void _onPointerEnd(PointerEvent event) {
    _pointers.remove(event.pointer);
    if (_pointers.length < 2) _pinching = false;
  }

  void _beginPinch() {
    final pts = _pointers.values.toList();
    if (pts.length < 2) return;
    _pinching = true;
    _pinchFocalStart = (pts[0] + pts[1]) / 2;
    _pinchDistanceStart = (pts[0] - pts[1]).distance;
    _pinchMatrixStart = _zoom.value.clone();
  }

  /// M' = T(focal_now) · S(s) · T(−focal_start) · M_start — the fingers'
  /// midpoint stays glued to the same scene point while scale follows the
  /// finger distance; translation is clamped so the scaled picture keeps
  /// covering the viewport.
  void _updatePinch() {
    if (!_pinching || _pointers.length < 2) return;
    final pts = _pointers.values.toList();
    final dist = (pts[0] - pts[1]).distance;
    if (dist == 0 || _viewportSize == Size.zero) return;
    final scaleStart = _pinchMatrixStart.getMaxScaleOnAxis();
    final scale = (scaleStart * dist / _pinchDistanceStart).clamp(
      _minScale,
      _maxScale,
    );
    final focal = (pts[0] + pts[1]) / 2;
    final matrix = Matrix4.identity()
      ..translateByDouble(focal.dx, focal.dy, 0, 1)
      ..scaleByDouble(scale / scaleStart, scale / scaleStart, 1, 1)
      ..translateByDouble(-_pinchFocalStart.dx, -_pinchFocalStart.dy, 0, 1)
      ..multiply(_pinchMatrixStart);
    var translation = matrix.getTranslation();
    final maxX = 0.0;
    final minX = _viewportSize.width * (1 - scale);
    final maxY = 0.0;
    final minY = _viewportSize.height * (1 - scale);
    translation.x = translation.x.clamp(minX, maxX);
    translation.y = translation.y.clamp(minY, maxY);
    matrix.setTranslationRaw(translation.x, translation.y, 0);
    _zoom.value = matrix;
  }

  void _resetZoom() {
    _zoom.value = Matrix4.identity();
  }

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Stack(
      fit: StackFit.expand,
      children: [
        Listener(
          onPointerDown: _onPointerDown,
          onPointerMove: _onPointerMove,
          onPointerUp: _onPointerEnd,
          onPointerCancel: _onPointerEnd,
          child: ClipRect(
            child: LayoutBuilder(
              builder: (context, constraints) {
                _viewportSize = constraints.biggest;
                return AnimatedBuilder(
                  animation: _zoom,
                  builder: (context, child) =>
                      Transform(transform: _zoom.value, child: child),
                  child: SizedBox.expand(child: _webView),
                );
              },
            ),
          ),
        ),
        if (_progress < 1 && _loadError.isEmpty)
          LinearProgressIndicator(value: _progress > 0 ? _progress : null),
        AnimatedBuilder(
          animation: _zoom,
          builder: (context, _) {
            final scale = _zoom.value.getMaxScaleOnAxis();
            return scale > _minScale + 0.05
                ? Align(
                    alignment: Alignment.topRight,
                    child: Padding(
                      padding: const EdgeInsets.all(10),
                      child: Material(
                        color: scheme.inverseSurface.withValues(alpha: 0.85),
                        borderRadius: BorderRadius.circular(20),
                        child: InkWell(
                          borderRadius: BorderRadius.circular(20),
                          onTap: _resetZoom,
                          child: Padding(
                            padding: const EdgeInsets.symmetric(
                              horizontal: 10,
                              vertical: 6,
                            ),
                            child: Row(
                              mainAxisSize: MainAxisSize.min,
                              children: [
                                Icon(
                                  Icons.close_fullscreen,
                                  size: 14,
                                  color: scheme.onInverseSurface,
                                ),
                                const SizedBox(width: 4),
                                Text(
                                  '${scale.toStringAsFixed(1)}×',
                                  style: TextStyle(
                                    fontSize: 12,
                                    fontWeight: FontWeight.w600,
                                    color: scheme.onInverseSurface,
                                  ),
                                ),
                              ],
                            ),
                          ),
                        ),
                      ),
                    ),
                  )
                : const SizedBox.shrink();
          },
        ),
        if (_loadError.isNotEmpty)
          Center(
            child: Container(
              margin: const EdgeInsets.symmetric(horizontal: 24),
              padding: const EdgeInsets.all(20),
              decoration: BoxDecoration(
                color: const Color(0xFF14171F),
                borderRadius: BorderRadius.circular(18),
                border: Border.all(color: Colors.white.withValues(alpha: 0.12)),
              ),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  const Icon(
                    Icons.wifi_off_rounded,
                    size: 28,
                    color: Color(0xFFF87171),
                  ),
                  const SizedBox(height: 10),
                  Text(
                    _loadError,
                    textAlign: TextAlign.center,
                    style: const TextStyle(color: Colors.white70, fontSize: 13),
                  ),
                  const SizedBox(height: 14),
                  Wrap(
                    spacing: 10,
                    runSpacing: 8,
                    alignment: WrapAlignment.center,
                    children: [
                      FilledButton.tonal(
                        onPressed: () {
                          setState(() => _loadError = '');
                          _controller.loadRequest(Uri.parse(widget.url));
                        },
                        child: Text(context.S.dtReload),
                      ),
                      if (widget.onSwitchViewer != null)
                        OutlinedButton(
                          onPressed: widget.onSwitchViewer,
                          style: OutlinedButton.styleFrom(
                            foregroundColor: Colors.white70,
                            side: BorderSide(
                              color: Colors.white.withValues(alpha: 0.2),
                            ),
                          ),
                          child: Text(
                            widget.viewer == 'h264'
                                ? context.S.dtSwitchToVnc
                                : context.S.dtSwitchToH264,
                          ),
                        ),
                    ],
                  ),
                ],
              ),
            ),
          ),
      ],
    );
  }
}

/// Pro floating console HUD for the remote desktop stage.
class _DesktopConsoleHud extends StatelessWidget {
  final String botTitle;
  final bool isRunning;
  final bool waking;
  final bool controlling;
  final bool claiming;
  final bool canToggleControl;
  final bool isAndroid;
  final bool isHost;
  final String viewer;
  final bool landscape;
  final bool showShortcutBar;
  final bool isZh;
  final VoidCallback onBack;
  final VoidCallback? onToggleControl;
  final VoidCallback? onToggleViewer;
  final VoidCallback? onToggleShortcuts;
  final VoidCallback onHandback;
  final VoidCallback onToggleOrientation;
  final VoidCallback onRefresh;
  final VoidCallback onMaintenance;
  final VoidCallback onHideHud;

  const _DesktopConsoleHud({
    required this.botTitle,
    required this.isRunning,
    required this.waking,
    required this.controlling,
    required this.claiming,
    required this.canToggleControl,
    required this.isAndroid,
    this.isHost = false,
    required this.viewer,
    required this.landscape,
    required this.showShortcutBar,
    required this.isZh,
    required this.onBack,
    required this.onToggleControl,
    required this.onToggleViewer,
    required this.onToggleShortcuts,
    required this.onHandback,
    required this.onToggleOrientation,
    required this.onRefresh,
    required this.onMaintenance,
    required this.onHideHud,
  });

  @override
  Widget build(BuildContext context) {
    final statusColor = waking || claiming
        ? const Color(0xFFF59E0B)
        : (controlling
              ? const Color(0xFF22C55E)
              : (isRunning ? const Color(0xFF38BDF8) : Colors.white38));

    return Material(
      color: const Color(0xD811141B),
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(24),
        side: BorderSide(color: Colors.white.withValues(alpha: 0.12)),
      ),
      child: SingleChildScrollView(
        scrollDirection: Axis.horizontal,
        padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 4),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            _HudIconBtn(
              icon: Icons.arrow_back_rounded,
              tooltip: context.S.dtBack,
              onPressed: onBack,
            ),
            const SizedBox(width: 2),
            Container(
              width: 8,
              height: 8,
              decoration: BoxDecoration(
                shape: BoxShape.circle,
                color: statusColor,
              ),
            ),
            const SizedBox(width: 7),
            ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 110),
              child: Text(
                botTitle,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(
                  color: Colors.white,
                  fontSize: 13,
                  fontWeight: FontWeight.w600,
                ),
              ),
            ),
            const SizedBox(width: 8),
            _HudPillBtn(
              active: controlling,
              busy: claiming,
              icon: controlling
                  ? Icons.touch_app_rounded
                  : Icons.visibility_outlined,
              label: controlling
                  ? (isZh ? '接管中' : 'Control')
                  : (isZh ? '仅观看' : 'Watch'),
              onTap: canToggleControl ? onToggleControl : null,
            ),
            const SizedBox(width: 6),
            _HudPillBtn(
              active: false,
              label: isAndroid
                  ? 'Android'
                  : (isHost
                        ? (isZh ? '硬件电脑' : 'Host')
                        : (viewer == 'h264' ? 'H.264' : 'VNC')),
              onTap: onToggleViewer,
            ),
            const SizedBox(width: 4),
            if (onToggleShortcuts != null)
              _HudIconBtn(
                icon: Icons.keyboard_outlined,
                tooltip: isZh ? '快捷键栏' : 'Shortcuts',
                active: showShortcutBar,
                onPressed: onToggleShortcuts,
              ),
            _HudIconBtn(
              icon: Icons.smart_toy_outlined,
              tooltip: context.S.dtHandback,
              onPressed: onHandback,
            ),
            _HudIconBtn(
              icon: landscape
                  ? Icons.stay_current_portrait_rounded
                  : Icons.stay_current_landscape_rounded,
              tooltip: isZh ? '切换横竖屏' : 'Rotate',
              onPressed: onToggleOrientation,
            ),
            _HudIconBtn(
              icon: Icons.refresh_rounded,
              tooltip: context.S.refresh,
              onPressed: onRefresh,
            ),
            _HudIconBtn(
              icon: Icons.tune_rounded,
              tooltip: context.S.dtComputerMaintenance,
              onPressed: onMaintenance,
            ),
            _HudIconBtn(
              icon: Icons.visibility_off_outlined,
              tooltip: isZh ? '隐藏控制栏' : 'Hide HUD',
              onPressed: onHideHud,
            ),
          ],
        ),
      ),
    );
  }
}

class _CollapsedHudPill extends StatelessWidget {
  final bool controlling;
  final bool isRunning;
  final VoidCallback onExpand;
  final VoidCallback onBack;

  const _CollapsedHudPill({
    required this.controlling,
    required this.isRunning,
    required this.onExpand,
    required this.onBack,
  });

  @override
  Widget build(BuildContext context) {
    final dotColor = controlling
        ? const Color(0xFF22C55E)
        : (isRunning ? const Color(0xFF38BDF8) : Colors.white38);
    return Material(
      color: const Color(0xB811141B),
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(20),
        side: BorderSide(color: Colors.white.withValues(alpha: 0.14)),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          _HudIconBtn(
            icon: Icons.arrow_back_rounded,
            tooltip: context.S.dtBack,
            onPressed: onBack,
          ),
          InkWell(
            onTap: onExpand,
            borderRadius: BorderRadius.circular(18),
            child: Padding(
              padding: const EdgeInsets.fromLTRB(4, 8, 10, 8),
              child: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Container(
                    width: 7,
                    height: 7,
                    decoration: BoxDecoration(
                      shape: BoxShape.circle,
                      color: dotColor,
                    ),
                  ),
                  const SizedBox(width: 6),
                  const Icon(
                    Icons.tune_rounded,
                    size: 16,
                    color: Colors.white70,
                  ),
                ],
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _HudPillBtn extends StatelessWidget {
  final bool active;
  final bool busy;
  final IconData? icon;
  final String label;
  final VoidCallback? onTap;

  const _HudPillBtn({
    required this.active,
    this.busy = false,
    this.icon,
    required this.label,
    this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final bg = active
        ? const Color(0xFF22C55E).withValues(alpha: 0.22)
        : Colors.white.withValues(alpha: 0.08);
    final fg = active
        ? const Color(0xFF4ADE80)
        : (onTap != null ? Colors.white : Colors.white38);
    return InkWell(
      onTap: onTap,
      borderRadius: BorderRadius.circular(14),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
        decoration: BoxDecoration(
          color: bg,
          borderRadius: BorderRadius.circular(14),
          border: Border.all(
            color: active
                ? const Color(0xFF22C55E).withValues(alpha: 0.5)
                : Colors.white.withValues(alpha: 0.1),
          ),
        ),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            if (busy)
              const SizedBox(
                width: 12,
                height: 12,
                child: CircularProgressIndicator(
                  strokeWidth: 1.6,
                  color: Colors.white,
                ),
              )
            else if (icon != null)
              Icon(icon, size: 14, color: fg),
            if (busy || icon != null) const SizedBox(width: 4),
            Text(
              label,
              style: TextStyle(
                color: fg,
                fontSize: 12,
                fontWeight: FontWeight.w600,
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _HudIconBtn extends StatelessWidget {
  final IconData icon;
  final String tooltip;
  final VoidCallback? onPressed;
  final bool active;

  const _HudIconBtn({
    required this.icon,
    required this.tooltip,
    required this.onPressed,
    this.active = false,
  });

  @override
  Widget build(BuildContext context) {
    return IconButton(
      onPressed: onPressed,
      tooltip: tooltip,
      visualDensity: VisualDensity.compact,
      constraints: const BoxConstraints(minWidth: 34, minHeight: 34),
      padding: EdgeInsets.zero,
      icon: Icon(
        icon,
        size: 18,
        color: active ? const Color(0xFF38BDF8) : Colors.white70,
      ),
    );
  }
}

/// Floating bottom shortcut dock for sending common desktop keys & clipboard
/// text when actively controlling a remote computer.
class _DesktopShortcutBar extends StatelessWidget {
  final bool isZh;
  final void Function(String key, {bool ctrl}) onSendKey;
  final VoidCallback onPaste;
  final VoidCallback onClose;

  const _DesktopShortcutBar({
    required this.isZh,
    required this.onSendKey,
    required this.onPaste,
    required this.onClose,
  });

  @override
  Widget build(BuildContext context) {
    Widget keyChip(String label, VoidCallback onTap) => Padding(
      padding: const EdgeInsets.only(right: 6),
      child: InkWell(
        onTap: onTap,
        borderRadius: BorderRadius.circular(10),
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
          decoration: BoxDecoration(
            color: Colors.white.withValues(alpha: 0.09),
            borderRadius: BorderRadius.circular(10),
            border: Border.all(color: Colors.white.withValues(alpha: 0.1)),
          ),
          child: Text(
            label,
            style: const TextStyle(
              color: Colors.white,
              fontSize: 12,
              fontWeight: FontWeight.w500,
            ),
          ),
        ),
      ),
    );

    return Material(
      color: const Color(0xDF11141B),
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(18),
        side: BorderSide(color: Colors.white.withValues(alpha: 0.12)),
      ),
      child: SingleChildScrollView(
        scrollDirection: Axis.horizontal,
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            keyChip('Esc', () => onSendKey('Escape')),
            keyChip('Tab', () => onSendKey('Tab')),
            keyChip('Ctrl+C', () => onSendKey('c', ctrl: true)),
            keyChip('Ctrl+V', () => onSendKey('v', ctrl: true)),
            keyChip('Ctrl+Z', () => onSendKey('z', ctrl: true)),
            keyChip(isZh ? '粘贴剪贴板' : 'Paste', onPaste),
            keyChip('←', () => onSendKey('ArrowLeft')),
            keyChip('↑', () => onSendKey('ArrowUp')),
            keyChip('↓', () => onSendKey('ArrowDown')),
            keyChip('→', () => onSendKey('ArrowRight')),
            keyChip('Enter', () => onSendKey('Enter')),
            IconButton(
              onPressed: onClose,
              visualDensity: VisualDensity.compact,
              constraints: const BoxConstraints(minWidth: 30, minHeight: 30),
              padding: EdgeInsets.zero,
              icon: const Icon(
                Icons.close_rounded,
                size: 16,
                color: Colors.white54,
              ),
            ),
          ],
        ),
      ),
    );
  }
}
