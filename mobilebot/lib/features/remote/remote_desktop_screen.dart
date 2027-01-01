import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/theme.dart';
import '../bots/bots_controller.dart' show failureMessage;
import 'remote_models.dart';
import 'remote_screen.dart' show remoteApiProvider;

enum _QualityPreset {
  smooth(960, 62, '流畅'),
  hd(1280, 76, '高清'),
  ultra(1920, 86, '原画');

  const _QualityPreset(this.maxWidth, this.quality, this.label);
  final int maxWidth;
  final int quality;
  final String label;
}

/// Full-screen mobile remote desktop viewer & controller backed by
/// `/api/remote-control/grants/{id}/op` (`desktop_frame` / `desktop_input`).
class RemoteDesktopScreen extends ConsumerStatefulWidget {
  const RemoteDesktopScreen({super.key, required this.grant});

  final RcGrant grant;

  @override
  ConsumerState<RemoteDesktopScreen> createState() =>
      _RemoteDesktopScreenState();
}

class _RemoteDesktopScreenState extends ConsumerState<RemoteDesktopScreen>
    with WidgetsBindingObserver {
  _QualityPreset _quality = _QualityPreset.hd;
  Uint8List? _frameBytes;
  int _frameW = 0;
  int _frameH = 0;
  String _error = '';
  bool _paused = false;
  bool _zoomMode = false;
  bool _fullscreen = false;
  bool _disposed = false;
  int _consecutiveFailures = 0;
  Timer? _pollTimer;
  bool _inFlight = false;
  final _transformController = TransformationController();
  final Set<int> _activePointers = <int>{};
  double _currentScale = 1.0;

  bool get _canOperate => widget.grant.canOperate;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    _transformController.addListener(_onTransformChanged);
    unawaited(_pullFrame());
  }

  void _onTransformChanged() {
    final s = _transformController.value.getMaxScaleOnAxis();
    if ((s - _currentScale).abs() > 0.05 && mounted) {
      setState(() => _currentScale = s);
    }
  }

  void _resetZoom() {
    _transformController.value = Matrix4.identity();
    if (mounted) setState(() => _currentScale = 1.0);
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    final shouldPause =
        state == AppLifecycleState.paused ||
        state == AppLifecycleState.inactive ||
        state == AppLifecycleState.detached;
    if (shouldPause == _paused) return;
    setState(() => _paused = shouldPause);
    if (!shouldPause && _consecutiveFailures < 3) {
      _scheduleNext(const Duration(milliseconds: 120));
    }
  }

  @override
  void dispose() {
    _disposed = true;
    _pollTimer?.cancel();
    _transformController.removeListener(_onTransformChanged);
    _transformController.dispose();
    WidgetsBinding.instance.removeObserver(this);
    unawaited(SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge));
    unawaited(SystemChrome.setPreferredOrientations(const []));
    super.dispose();
  }

  Future<void> _toggleFullscreen() async {
    final next = !_fullscreen;
    setState(() => _fullscreen = next);
    if (next) {
      await SystemChrome.setEnabledSystemUIMode(SystemUiMode.immersiveSticky);
      await SystemChrome.setPreferredOrientations(const [
        DeviceOrientation.landscapeLeft,
        DeviceOrientation.landscapeRight,
      ]);
    } else {
      await SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge);
      await SystemChrome.setPreferredOrientations(const []);
    }
  }

  void _scheduleNext(Duration delay) {
    _pollTimer?.cancel();
    if (_disposed || _paused) return;
    _pollTimer = Timer(delay, () => unawaited(_pullFrame()));
  }

  Future<void> _pullFrame() async {
    if (_disposed || _paused || _inFlight) return;
    final api = ref.read(remoteApiProvider);
    if (api == null) return;
    _inFlight = true;
    try {
      final frame = await api.desktopFrame(
        widget.grant.id,
        maxWidth: _quality.maxWidth,
        quality: _quality.quality,
      );
      if (_disposed) return;
      setState(() {
        _frameBytes = frame.bytes;
        if (frame.width > 0) _frameW = frame.width;
        if (frame.height > 0) _frameH = frame.height;
        _error = '';
        _consecutiveFailures = 0;
      });
      _scheduleNext(const Duration(milliseconds: 180));
    } catch (err) {
      if (_disposed) return;
      _consecutiveFailures += 1;
      setState(() {
        _error = failureMessage(err);
      });
      if (_consecutiveFailures < 3) {
        _scheduleNext(const Duration(milliseconds: 1200));
      }
    } finally {
      _inFlight = false;
    }
  }

  void _retry() {
    setState(() {
      _error = '';
      _consecutiveFailures = 0;
    });
    _scheduleNext(Duration.zero);
  }

  void _cycleQuality() {
    const values = _QualityPreset.values;
    final next = values[(_quality.index + 1) % values.length];
    setState(() => _quality = next);
    _scheduleNext(Duration.zero);
  }

  Future<void> _sendInput(Map<String, dynamic> event) async {
    if (!_canOperate) return;
    final api = ref.read(remoteApiProvider);
    if (api == null) return;
    try {
      await api.desktopInput(widget.grant.id, event);
    } catch (_) {
      // Avoid spamming toasts during continuous touch/mouse gestures.
    }
  }

  Offset? _normalizePoint(BoxConstraints constraints, Offset localPos) {
    final boxW = constraints.maxWidth;
    final boxH = constraints.maxHeight;
    if (boxW <= 0 || boxH <= 0) return null;
    final natW = _frameW > 0 ? _frameW.toDouble() : boxW;
    final natH = _frameH > 0 ? _frameH.toDouble() : boxH;
    final scale = (boxW / natW) < (boxH / natH) ? (boxW / natW) : (boxH / natH);
    final drawW = natW * scale;
    final drawH = natH * scale;
    final offsetX = (boxW - drawW) / 2;
    final offsetY = (boxH - drawH) / 2;
    final nx = (localPos.dx - offsetX) / drawW;
    final ny = (localPos.dy - offsetY) / drawH;
    if (nx < 0 || nx > 1 || ny < 0 || ny > 1) return null;
    return Offset(nx, ny);
  }

  Future<void> _openKeyboardSheet() async {
    if (!_canOperate) return;
    final ctrl = TextEditingController();
    var ctrlHeld = false;
    var shiftHeld = false;
    var altHeld = false;

    void sendWithMods(String code, String key) {
      if (ctrlHeld) {
        unawaited(_sendInput({'kind': 'keydown', 'code': 'ControlLeft', 'key': 'Control'}));
      }
      if (shiftHeld) {
        unawaited(_sendInput({'kind': 'keydown', 'code': 'ShiftLeft', 'key': 'Shift'}));
      }
      if (altHeld) {
        unawaited(_sendInput({'kind': 'keydown', 'code': 'AltLeft', 'key': 'Alt'}));
      }
      unawaited(_sendInput({'kind': 'keydown', 'code': code, 'key': key}));
      unawaited(_sendInput({'kind': 'keyup', 'code': code, 'key': key}));
      if (altHeld) {
        unawaited(_sendInput({'kind': 'keyup', 'code': 'AltLeft', 'key': 'Alt'}));
      }
      if (shiftHeld) {
        unawaited(_sendInput({'kind': 'keyup', 'code': 'ShiftLeft', 'key': 'Shift'}));
      }
      if (ctrlHeld) {
        unawaited(_sendInput({'kind': 'keyup', 'code': 'ControlLeft', 'key': 'Control'}));
      }
    }

    await showModalBottomSheet<void>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (ctx) => StatefulBuilder(
        builder: (ctx, setSheetState) => Padding(
          padding: EdgeInsets.fromLTRB(
            AppSpacing.lg,
            AppSpacing.sm,
            AppSpacing.lg,
            MediaQuery.of(ctx).viewInsets.bottom + AppSpacing.lg,
          ),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Expanded(
                    child: TextField(
                      controller: ctrl,
                      autofocus: true,
                      decoration: const InputDecoration(
                        hintText: '输入要发送到远端的文字',
                        border: OutlineInputBorder(),
                        isDense: true,
                      ),
                      onSubmitted: (text) {
                        if (text.isNotEmpty) {
                          unawaited(_sendInput({'kind': 'text', 'text': text}));
                          ctrl.clear();
                        }
                        sendWithMods('Enter', 'Enter');
                      },
                    ),
                  ),
                  const SizedBox(width: AppSpacing.sm),
                  FilledButton(
                    onPressed: () {
                      final text = ctrl.text;
                      if (text.isNotEmpty) {
                        unawaited(_sendInput({'kind': 'text', 'text': text}));
                        ctrl.clear();
                      }
                    },
                    child: const Text('发送'),
                  ),
                ],
              ),
              const SizedBox(height: AppSpacing.sm),
              Wrap(
                spacing: AppSpacing.xs,
                runSpacing: AppSpacing.xs,
                children: [
                  FilterChip(
                    label: const Text('Ctrl'),
                    selected: ctrlHeld,
                    onSelected: (v) => setSheetState(() => ctrlHeld = v),
                  ),
                  FilterChip(
                    label: const Text('Shift'),
                    selected: shiftHeld,
                    onSelected: (v) => setSheetState(() => shiftHeld = v),
                  ),
                  FilterChip(
                    label: const Text('Alt'),
                    selected: altHeld,
                    onSelected: (v) => setSheetState(() => altHeld = v),
                  ),
                  ActionChip(
                    label: const Text('Win'),
                    onPressed: () => sendWithMods('MetaLeft', 'Meta'),
                  ),
                ],
              ),
              const SizedBox(height: AppSpacing.xs),
              Wrap(
                spacing: AppSpacing.xs,
                runSpacing: AppSpacing.xs,
                children: [
                  for (final item in const [
                    ('Enter', 'Enter'),
                    ('退格', 'Backspace'),
                    ('Delete', 'Delete'),
                    ('Tab', 'Tab'),
                    ('Esc', 'Escape'),
                    ('←', 'ArrowLeft'),
                    ('↑', 'ArrowUp'),
                    ('↓', 'ArrowDown'),
                    ('→', 'ArrowRight'),
                    ('Home', 'Home'),
                    ('End', 'End'),
                    ('PgUp', 'PageUp'),
                    ('PgDn', 'PageDown'),
                  ])
                    ActionChip(
                      label: Text(item.$1),
                      onPressed: () => sendWithMods(item.$2, item.$2),
                    ),
                  for (final combo in const [
                    ('Ctrl+A', 'KeyA', 'a'),
                    ('Ctrl+C', 'KeyC', 'c'),
                    ('Ctrl+V', 'KeyV', 'v'),
                    ('Ctrl+Z', 'KeyZ', 'z'),
                  ])
                    ActionChip(
                      label: Text(combo.$1),
                      onPressed: () {
                        unawaited(_sendInput({'kind': 'keydown', 'code': 'ControlLeft', 'key': 'Control'}));
                        unawaited(_sendInput({'kind': 'keydown', 'code': combo.$2, 'key': combo.$3}));
                        unawaited(_sendInput({'kind': 'keyup', 'code': combo.$2, 'key': combo.$3}));
                        unawaited(_sendInput({'kind': 'keyup', 'code': 'ControlLeft', 'key': 'Control'}));
                      },
                    ),
                ],
              ),
            ],
          ),
        ),
      ),
    );
    ctrl.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final peer = widget.grant.title;
    final modeLabel = _canOperate ? '全功能控制' : '仅查看';
    return Scaffold(
      backgroundColor: Colors.black,
      appBar: _fullscreen
          ? null
          : AppBar(
              backgroundColor: const Color(0xFF141417),
              foregroundColor: Colors.white,
              titleSpacing: 0,
              title: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    peer,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(
                      fontSize: 15,
                      fontWeight: FontWeight.w600,
                    ),
                  ),
                  Text(
                    modeLabel,
                    style: TextStyle(
                      fontSize: 11,
                      color: _canOperate
                          ? const Color(0xFF4ADE80)
                          : Colors.white70,
                    ),
                  ),
                ],
              ),
              actions: [
                TextButton(
                  onPressed: _cycleQuality,
                  style: TextButton.styleFrom(
                    foregroundColor: Colors.white,
                    minimumSize: const Size(0, 36),
                    padding: const EdgeInsets.symmetric(horizontal: 8),
                  ),
                  child: Text(
                    _quality.label,
                    style: const TextStyle(fontSize: 13),
                  ),
                ),
                if (_canOperate) ...[
                  IconButton(
                    tooltip: _zoomMode ? '切换为触控鼠标' : '切换为缩放平移',
                    icon: Icon(_zoomMode ? Icons.touch_app : Icons.zoom_in),
                    onPressed: () => setState(() => _zoomMode = !_zoomMode),
                  ),
                  IconButton(
                    tooltip: '键盘输入',
                    icon: const Icon(Icons.keyboard_outlined),
                    onPressed: _openKeyboardSheet,
                  ),
                ],
                IconButton(
                  tooltip: '全屏横屏控制',
                  icon: const Icon(Icons.fullscreen),
                  onPressed: () => unawaited(_toggleFullscreen()),
                ),
              ],
            ),
      body: Stack(
        children: [
          SafeArea(
            top: !_fullscreen,
            bottom: !_fullscreen,
            left: !_fullscreen,
            right: !_fullscreen,
            child: _buildStage(),
          ),
          if (_fullscreen)
            Positioned(
              top: 10,
              right: 12,
              child: Material(
                color: const Color(0xB3141417),
                borderRadius: BorderRadius.circular(24),
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    TextButton(
                      onPressed: _cycleQuality,
                      style: TextButton.styleFrom(
                        foregroundColor: Colors.white,
                        minimumSize: const Size(0, 36),
                        padding: const EdgeInsets.symmetric(horizontal: 10),
                      ),
                      child: Text(
                        _quality.label,
                        style: const TextStyle(fontSize: 12),
                      ),
                    ),
                    if (_canOperate) ...[
                      IconButton(
                        tooltip: _zoomMode ? '切换为触控鼠标' : '切换为缩放平移',
                        iconSize: 20,
                        color: Colors.white,
                        icon: Icon(_zoomMode ? Icons.touch_app : Icons.zoom_in),
                        onPressed: () => setState(() => _zoomMode = !_zoomMode),
                      ),
                      IconButton(
                        tooltip: '键盘输入',
                        iconSize: 20,
                        color: Colors.white,
                        icon: const Icon(Icons.keyboard_outlined),
                        onPressed: _openKeyboardSheet,
                      ),
                    ],
                    IconButton(
                      tooltip: '退出全屏',
                      iconSize: 20,
                      color: Colors.white,
                      icon: const Icon(Icons.fullscreen_exit),
                      onPressed: () => unawaited(_toggleFullscreen()),
                    ),
                  ],
                ),
              ),
            ),
        ],
      ),
    );
  }

  Widget _buildStage() {
    if (_frameBytes == null && _error.isNotEmpty) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(AppSpacing.xl),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              const Icon(Icons.desktop_access_disabled, color: Colors.white54, size: 40),
              const SizedBox(height: AppSpacing.md),
              const Text(
                '无法获取远程桌面画面',
                style: TextStyle(color: Colors.white, fontSize: 16, fontWeight: FontWeight.w600),
              ),
              const SizedBox(height: AppSpacing.xs),
              Text(
                _error,
                textAlign: TextAlign.center,
                style: const TextStyle(color: Colors.white70, fontSize: 13),
              ),
              const SizedBox(height: AppSpacing.lg),
              FilledButton.icon(
                onPressed: _retry,
                icon: const Icon(Icons.refresh, size: 18),
                label: const Text('重试'),
              ),
            ],
          ),
        ),
      );
    }

    if (_frameBytes == null) {
      return const Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            CircularProgressIndicator(color: Colors.white70),
            SizedBox(height: AppSpacing.md),
            Text('正在连接远程桌面…', style: TextStyle(color: Colors.white70)),
          ],
        ),
      );
    }

    return LayoutBuilder(
      builder: (context, constraints) {
        final image = Image.memory(
          _frameBytes!,
          gaplessPlayback: true,
          fit: BoxFit.contain,
          width: constraints.maxWidth,
          height: constraints.maxHeight,
          filterQuality: FilterQuality.medium,
        );

        final interactive = InteractiveViewer(
          transformationController: _transformController,
          minScale: 1.0,
          maxScale: 5.0,
          panEnabled: !_canOperate || _zoomMode || _currentScale > 1.05,
          scaleEnabled: true,
          child: image,
        );

        final withPointerTrack = Listener(
          behavior: HitTestBehavior.translucent,
          onPointerDown: (e) => _activePointers.add(e.pointer),
          onPointerUp: (e) => _activePointers.remove(e.pointer),
          onPointerCancel: (e) => _activePointers.remove(e.pointer),
          child: interactive,
        );

        if (!_canOperate || _zoomMode) {
          return Stack(
            children: [
              Center(child: withPointerTrack),
              if (_currentScale > 1.05)
                Positioned(
                  bottom: 16,
                  right: 16,
                  child: ActionChip(
                    backgroundColor: const Color(0xCC141417),
                    labelStyle: const TextStyle(color: Colors.white, fontSize: 12),
                    avatar: const Icon(Icons.fit_screen, color: Colors.white, size: 16),
                    label: Text('${_currentScale.toStringAsFixed(1)}× 还原'),
                    onPressed: _resetZoom,
                  ),
                ),
            ],
          );
        }

        return Stack(
          children: [
            GestureDetector(
              behavior: HitTestBehavior.opaque,
              onTapUp: (details) {
                if (_activePointers.length >= 2) return;
                final scenePos = _transformController.toScene(details.localPosition);
                final pt = _normalizePoint(constraints, scenePos);
                if (pt != null) {
                  unawaited(_sendInput({'kind': 'click', 'x': pt.dx, 'y': pt.dy, 'button': 'left'}));
                }
              },
              onLongPressStart: (details) {
                if (_activePointers.length >= 2) return;
                final scenePos = _transformController.toScene(details.localPosition);
                final pt = _normalizePoint(constraints, scenePos);
                if (pt != null) {
                  unawaited(_sendInput({'kind': 'click', 'x': pt.dx, 'y': pt.dy, 'button': 'right'}));
                }
              },
              child: Center(child: withPointerTrack),
            ),
            if (_currentScale > 1.05)
              Positioned(
                bottom: 16,
                right: 16,
                child: ActionChip(
                  backgroundColor: const Color(0xCC141417),
                  labelStyle: const TextStyle(color: Colors.white, fontSize: 12),
                  avatar: const Icon(Icons.fit_screen, color: Colors.white, size: 16),
                  label: Text('${_currentScale.toStringAsFixed(1)}× 还原'),
                  onPressed: _resetZoom,
                ),
              ),
          ],
        );
      },
    );
  }
}
