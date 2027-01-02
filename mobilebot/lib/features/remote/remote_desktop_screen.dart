import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/theme.dart';
import '../bots/bots_controller.dart' show failureMessage;
import 'remote_api.dart' show RemoteMonitorInfo;
import 'remote_models.dart';
import 'remote_screen.dart' show remoteApiProvider;

enum _QualityPreset {
  smooth(1280, 78, '流畅'),
  hd(1920, 88, '高清'),
  ultra(2560, 92, '原画'),
  uhd(3840, 94, '4K');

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
  List<RemoteMonitorInfo> _monitors = const [];
  String _selectedDisplayId = '';
  Uint8List? _frameBytes;
  int _frameW = 0;
  int _frameH = 0;
  Uint8List? _roiBytes;
  Rect? _roiRect; // normalized [0..1] desktop region of _roiBytes
  Size _stageSize = Size.zero;
  double _devicePixelRatio = 2.0;
  int _roiTickCounter = 0;
  int _requestGen = 0;
  Timer? _roiDebounceTimer;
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

  static const double _roiZoomThreshold = 1.35;

  bool get _canOperate => widget.grant.canOperate;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    _transformController.addListener(_onTransformChanged);
    unawaited(SystemChrome.setEnabledSystemUIMode(SystemUiMode.immersiveSticky));
    unawaited(_pullFrame());
  }

  void _onTransformChanged() {
    final s = _transformController.value.getMaxScaleOnAxis();
    final scaleChanged = (s - _currentScale).abs() > 0.05;
    final crossedThreshold =
        (s > _roiZoomThreshold) != (_currentScale > _roiZoomThreshold);
    if ((scaleChanged || crossedThreshold) && mounted) {
      setState(() {
        _currentScale = s;
        if (s <= _roiZoomThreshold) {
          _roiBytes = null;
          _roiRect = null;
        }
      });
    }
    if (s > _roiZoomThreshold) {
      _roiDebounceTimer?.cancel();
      _roiDebounceTimer = Timer(const Duration(milliseconds: 140), () {
        if (!_disposed && _currentScale > _roiZoomThreshold) {
          _scheduleNext(Duration.zero);
        }
      });
    } else {
      _roiDebounceTimer?.cancel();
    }
  }

  void _resetZoom() {
    _requestGen += 1;
    _roiDebounceTimer?.cancel();
    _transformController.value = Matrix4.identity();
    if (mounted) {
      setState(() {
        _currentScale = 1.0;
        _roiBytes = null;
        _roiRect = null;
        _roiTickCounter = 0;
      });
    }
    _scheduleNext(Duration.zero);
  }

  /// Computes the fitted image draw rect inside [boxSize] for `BoxFit.contain`.
  Rect _imageDrawRect(Size boxSize) => computeImageDrawRect(
    boxSize,
    _frameW > 0 && _frameH > 0 ? Size(_frameW.toDouble(), _frameH.toDouble()) : boxSize,
  );

  /// Computes the normalized [0..1] desktop region currently visible when zoomed.
  Rect? _visibleNormalizedCrop() {
    if (_frameBytes == null) return null;
    return computeVisibleNormalizedCrop(
      _transformController.value,
      _stageSize,
      _frameW > 0 && _frameH > 0 ? Size(_frameW.toDouble(), _frameH.toDouble()) : _stageSize,
      zoomThreshold: _roiZoomThreshold,
    );
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    final shouldPause =
        state == AppLifecycleState.paused ||
        state == AppLifecycleState.inactive ||
        state == AppLifecycleState.detached;
    if (shouldPause == _paused) return;
    if (shouldPause) {
      _requestGen += 1;
      _pollTimer?.cancel();
      _roiDebounceTimer?.cancel();
    }
    setState(() {
      _paused = shouldPause;
      if (!shouldPause) {
        _consecutiveFailures = 0;
      }
    });
    if (!shouldPause) {
      _scheduleNext(const Duration(milliseconds: 120));
    }
  }

  @override
  void dispose() {
    _disposed = true;
    _pollTimer?.cancel();
    _roiDebounceTimer?.cancel();
    _transformController.removeListener(_onTransformChanged);
    _transformController.dispose();
    WidgetsBinding.instance.removeObserver(this);
    unawaited(SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge));
    unawaited(SystemChrome.setPreferredOrientations(const []));
    super.dispose();
  }

  bool get _isPortraitMonitor {
    if (_monitors.isNotEmpty) {
      final active = _monitors.where((m) => m.id == _selectedDisplayId);
      if (active.isNotEmpty) return active.first.isPortrait;
    }
    return _frameH > _frameW && _frameW > 0;
  }

  Future<void> _applyFullscreenOrientation() async {
    await SystemChrome.setEnabledSystemUIMode(SystemUiMode.immersiveSticky);
    if (!_fullscreen) {
      await SystemChrome.setPreferredOrientations(const []);
      return;
    }
    // Match fullscreen orientation to the active remote monitor's aspect ratio:
    // vertical monitors (height > width) stay portrait; horizontal monitors lock landscape.
    if (_isPortraitMonitor) {
      await SystemChrome.setPreferredOrientations(const [
        DeviceOrientation.portraitUp,
        DeviceOrientation.portraitDown,
      ]);
    } else {
      await SystemChrome.setPreferredOrientations(const [
        DeviceOrientation.landscapeLeft,
        DeviceOrientation.landscapeRight,
      ]);
    }
  }

  Future<void> _toggleFullscreen() async {
    final next = !_fullscreen;
    _resetZoom();
    setState(() => _fullscreen = next);
    await _applyFullscreenOrientation();
  }

  void _cycleMonitor() {
    if (_monitors.length <= 1) return;
    final curIdx = _monitors.indexWhere((m) => m.id == _selectedDisplayId);
    final nextMon = _monitors[((curIdx < 0 ? 0 : curIdx) + 1) % _monitors.length];
    _requestGen += 1;
    _roiDebounceTimer?.cancel();
    _transformController.value = Matrix4.identity();
    setState(() {
      _selectedDisplayId = nextMon.id;
      _frameW = nextMon.width;
      _frameH = nextMon.height;
      _currentScale = 1.0;
      _roiBytes = null;
      _roiRect = null;
      _roiTickCounter = 0;
    });
    if (_fullscreen) {
      unawaited(_applyFullscreenOrientation());
    }
    _scheduleNext(Duration.zero);
  }

  void _scheduleNext(Duration delay) {
    _pollTimer?.cancel();
    if (_disposed || _paused) return;
    _pollTimer = Timer(delay, () => unawaited(_pullFrame()));
  }

  void _applyMonitors(List<RemoteMonitorInfo> incoming, String reportedId) {
    if (incoming.isEmpty) return;
    // Always sort primary monitor first so Android opens on the primary screen.
    final sorted = [...incoming]..sort((a, b) {
      if (a.primary != b.primary) return a.primary ? -1 : 1;
      return a.id.compareTo(b.id);
    });
    _monitors = sorted;
    if (_selectedDisplayId.isEmpty) {
      final primary = sorted.where((m) => m.primary);
      _selectedDisplayId = primary.isNotEmpty
          ? primary.first.id
          : (reportedId.isNotEmpty ? reportedId : sorted.first.id);
    } else if (!sorted.any((m) => m.id == _selectedDisplayId)) {
      _selectedDisplayId = sorted.first.id;
    }
  }

  Future<void> _pullFrame() async {
    if (_disposed || _paused || _inFlight) return;
    final api = ref.read(remoteApiProvider);
    if (api == null) return;
    _inFlight = true;
    final reqGen = _requestGen;
    try {
      final roiCrop = _visibleNormalizedCrop();
      // When zoomed in, fetch 1:1 native-pixel ROI patches on most ticks so text
      // stays razor-sharp, while refreshing the full background frame every 6th tick.
      final wantROI = roiCrop != null && (_roiBytes == null || _roiTickCounter % 6 != 5);
      if (wantROI) {
        _roiTickCounter += 1;
        final roiMaxW =
            (_stageSize.width * _devicePixelRatio).round().clamp(1080, 2200);
        final frame = await api.desktopFrame(
          widget.grant.id,
          maxWidth: roiMaxW,
          quality: 94,
          format: 'auto_roi',
          displayId: _selectedDisplayId,
          cropX: roiCrop.left,
          cropY: roiCrop.top,
          cropW: roiCrop.width,
          cropH: roiCrop.height,
        );
        if (_disposed || reqGen != _requestGen) return;
        setState(() {
          _applyMonitors(frame.monitors, frame.displayId);
          if (frame.cropW > 0 && frame.cropH > 0) {
            if (frame.srcWidth > 0) _frameW = frame.srcWidth;
            if (frame.srcHeight > 0) _frameH = frame.srcHeight;
            // Only apply ROI overlay if user is still zoomed in when response arrives.
            if (_currentScale > _roiZoomThreshold) {
              _roiBytes = frame.bytes;
              _roiRect = Rect.fromLTWH(
                frame.cropX,
                frame.cropY,
                frame.cropW,
                frame.cropH,
              );
            }
          } else {
            // Older host that doesn't support crop_* yet: treat as full frame.
            _frameBytes = frame.bytes;
            if (frame.width > 0) _frameW = frame.width;
            if (frame.height > 0) _frameH = frame.height;
            _roiBytes = null;
            _roiRect = null;
          }
          _error = '';
          _consecutiveFailures = 0;
        });
        _scheduleNext(const Duration(milliseconds: 200));
        return;
      }

      if (roiCrop != null) {
        _roiTickCounter += 1;
      } else {
        _roiTickCounter = 0;
      }
      final frame = await api.desktopFrame(
        widget.grant.id,
        maxWidth: _quality.maxWidth,
        quality: _quality.quality,
        displayId: _selectedDisplayId,
      );
      if (_disposed || reqGen != _requestGen) return;
      final prevPortrait = _isPortraitMonitor;
      setState(() {
        _frameBytes = frame.bytes;
        _applyMonitors(frame.monitors, frame.displayId);
        if (frame.srcWidth > 0) {
          _frameW = frame.srcWidth;
        } else if (frame.width > 0) {
          _frameW = frame.width;
        }
        if (frame.srcHeight > 0) {
          _frameH = frame.srcHeight;
        } else if (frame.height > 0) {
          _frameH = frame.height;
        }
        _error = '';
        _consecutiveFailures = 0;
      });
      if (_fullscreen && _isPortraitMonitor != prevPortrait) {
        unawaited(_applyFullscreenOrientation());
      }
      _scheduleNext(const Duration(milliseconds: 180));
    } catch (err) {
      if (_disposed || reqGen != _requestGen) return;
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
    _requestGen += 1;
    setState(() {
      _quality = next;
      _roiBytes = null;
      _roiRect = null;
      _roiTickCounter = 0;
    });
    _scheduleNext(Duration.zero);
  }

  Future<void> _sendInput(Map<String, dynamic> event) async {
    if (!_canOperate) return;
    final api = ref.read(remoteApiProvider);
    if (api == null) return;
    try {
      final payload = _selectedDisplayId.isNotEmpty
          ? <String, dynamic>{...event, 'display_id': _selectedDisplayId}
          : event;
      await api.desktopInput(widget.grant.id, payload);
      // Prompt an immediate screen refresh so clicks/keystrokes feel snappy.
      _scheduleNext(const Duration(milliseconds: 50));
    } catch (_) {
      // Avoid spamming toasts during continuous touch/mouse gestures.
    }
  }

  Offset? _normalizePoint(BoxConstraints constraints, Offset localPos) {
    final draw = _imageDrawRect(Size(constraints.maxWidth, constraints.maxHeight));
    if (draw.width <= 0 || draw.height <= 0) return null;
    final nx = (localPos.dx - draw.left) / draw.width;
    final ny = (localPos.dy - draw.top) / draw.height;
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
    final topPad = MediaQuery.paddingOf(context).top;
    return Scaffold(
      backgroundColor: Colors.black,
      body: Stack(
        fit: StackFit.expand,
        children: [
          _buildStage(),
          Positioned(
            top: topPad > 0 ? topPad + 6 : 10,
            left: 10,
            child: Material(
              color: const Color(0x80141417),
              borderRadius: BorderRadius.circular(20),
              child: InkWell(
                borderRadius: BorderRadius.circular(20),
                onTap: () => Navigator.of(context).maybePop(),
                child: const Padding(
                  padding: EdgeInsets.symmetric(horizontal: 10, vertical: 6),
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Icon(Icons.arrow_back_ios_new, size: 16, color: Colors.white),
                      SizedBox(width: 4),
                      Text(
                        '返回',
                        style: TextStyle(color: Colors.white, fontSize: 13, fontWeight: FontWeight.w500),
                      ),
                    ],
                  ),
                ),
              ),
            ),
          ),
          Positioned(
            top: topPad > 0 ? topPad + 6 : 10,
            right: 10,
            child: Material(
              color: const Color(0x80141417),
              borderRadius: BorderRadius.circular(24),
              child: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  if (_monitors.length > 1)
                    TextButton(
                      onPressed: _cycleMonitor,
                      style: TextButton.styleFrom(
                        foregroundColor: Colors.white,
                        minimumSize: const Size(0, 34),
                        padding: const EdgeInsets.symmetric(horizontal: 10),
                      ),
                      child: Text(
                        () {
                          final idx = _monitors.indexWhere((m) => m.id == _selectedDisplayId);
                          final n = (idx < 0 ? 0 : idx) + 1;
                          return '屏$n/${_monitors.length}${_isPortraitMonitor ? '竖' : ''}';
                        }(),
                        style: const TextStyle(fontSize: 12),
                      ),
                    ),
                  TextButton(
                    onPressed: _cycleQuality,
                    style: TextButton.styleFrom(
                      foregroundColor: Colors.white,
                      minimumSize: const Size(0, 34),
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
                      iconSize: 19,
                      color: Colors.white,
                      visualDensity: VisualDensity.compact,
                      icon: Icon(_zoomMode ? Icons.touch_app : Icons.zoom_in),
                      onPressed: () => setState(() => _zoomMode = !_zoomMode),
                    ),
                    IconButton(
                      tooltip: '键盘输入',
                      iconSize: 19,
                      color: Colors.white,
                      visualDensity: VisualDensity.compact,
                      icon: const Icon(Icons.keyboard_outlined),
                      onPressed: _openKeyboardSheet,
                    ),
                  ],
                  IconButton(
                    tooltip: _fullscreen
                        ? '退出全屏'
                        : (_isPortraitMonitor ? '竖屏全屏' : '横屏全屏'),
                    iconSize: 19,
                    color: Colors.white,
                    visualDensity: VisualDensity.compact,
                    icon: Icon(_fullscreen ? Icons.fullscreen_exit : Icons.fullscreen),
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
        final boxSize = Size(constraints.maxWidth, constraints.maxHeight);
        _devicePixelRatio = MediaQuery.devicePixelRatioOf(context);
        if (_stageSize != Size.zero &&
            ((_stageSize.width - boxSize.width).abs() > 2 ||
                (_stageSize.height - boxSize.height).abs() > 2)) {
          // Physical orientation / viewport size changed: reset zoom post-frame
          // so stale transform matrix & ROI overlay never misalign.
          WidgetsBinding.instance.addPostFrameCallback((_) {
            if (mounted && _currentScale > 1.05) {
              _resetZoom();
            }
          });
        }
        _stageSize = boxSize;
        final draw = _imageDrawRect(boxSize);
        final baseImage = Image.memory(
          _frameBytes!,
          gaplessPlayback: true,
          fit: BoxFit.contain,
          width: constraints.maxWidth,
          height: constraints.maxHeight,
          filterQuality: FilterQuality.high,
        );

        final showROI = _roiBytes != null &&
            _roiRect != null &&
            _currentScale > _roiZoomThreshold &&
            draw.width > 0 &&
            draw.height > 0;

        // Keep SizedBox+Stack structure stable across ROI transitions so
        // baseImage's Element is never recreated (zero gaplessPlayback flash).
        final Widget stageChild = SizedBox(
          width: constraints.maxWidth,
          height: constraints.maxHeight,
          child: Stack(
            children: [
              baseImage,
              if (showROI)
                Positioned(
                  left: draw.left + _roiRect!.left * draw.width,
                  top: draw.top + _roiRect!.top * draw.height,
                  width: _roiRect!.width * draw.width,
                  height: _roiRect!.height * draw.height,
                  child: Image.memory(
                    _roiBytes!,
                    gaplessPlayback: true,
                    fit: BoxFit.fill,
                    filterQuality: FilterQuality.high,
                  ),
                ),
            ],
          ),
        );

        final interactive = InteractiveViewer(
          transformationController: _transformController,
          minScale: 1.0,
          maxScale: 8.0,
          panEnabled: !_canOperate || _zoomMode || _currentScale > 1.05,
          scaleEnabled: true,
          child: stageChild,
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

/// Computes the fitted image draw rectangle inside [boxSize] for `BoxFit.contain`.
@visibleForTesting
Rect computeImageDrawRect(Size boxSize, Size frameSize) {
  final boxW = boxSize.width;
  final boxH = boxSize.height;
  if (boxW <= 0 || boxH <= 0) return Rect.zero;
  final natW = frameSize.width > 0 ? frameSize.width : boxW;
  final natH = frameSize.height > 0 ? frameSize.height : boxH;
  final scale = (boxW / natW) < (boxH / natH) ? (boxW / natW) : (boxH / natH);
  final drawW = natW * scale;
  final drawH = natH * scale;
  return Rect.fromLTWH((boxW - drawW) / 2, (boxH - drawH) / 2, drawW, drawH);
}

/// Computes the normalized `[0..1]` desktop ROI rectangle currently visible in
/// [stageSize] under [transform], expanded by an 8% pan margin. Returns `null`
/// when not zoomed past [zoomThreshold] or when nearly the entire frame is visible.
@visibleForTesting
Rect? computeVisibleNormalizedCrop(
  Matrix4 transform,
  Size stageSize,
  Size frameSize, {
  double zoomThreshold = 1.35,
}) {
  final scale = transform.getMaxScaleOnAxis();
  if (scale <= zoomThreshold || stageSize.width <= 0 || stageSize.height <= 0) {
    return null;
  }
  final draw = computeImageDrawRect(stageSize, frameSize);
  if (draw.width <= 0 || draw.height <= 0) return null;
  final inv = Matrix4.tryInvert(transform);
  if (inv == null) return null;
  final tl = MatrixUtils.transformPoint(inv, Offset.zero);
  final br = MatrixUtils.transformPoint(
    inv,
    Offset(stageSize.width, stageSize.height),
  );
  var nx0 = ((tl.dx - draw.left) / draw.width).clamp(0.0, 1.0);
  var ny0 = ((tl.dy - draw.top) / draw.height).clamp(0.0, 1.0);
  var nx1 = ((br.dx - draw.left) / draw.width).clamp(0.0, 1.0);
  var ny1 = ((br.dy - draw.top) / draw.height).clamp(0.0, 1.0);
  final w = nx1 - nx0;
  final h = ny1 - ny0;
  if (w < 0.04 || h < 0.04 || (w >= 0.96 && h >= 0.96)) return null;
  final padX = w * 0.08;
  final padY = h * 0.08;
  nx0 = (nx0 - padX).clamp(0.0, 1.0);
  ny0 = (ny0 - padY).clamp(0.0, 1.0);
  nx1 = (nx1 + padX).clamp(0.0, 1.0);
  ny1 = (ny1 + padY).clamp(0.0, 1.0);
  return Rect.fromLTRB(nx0, ny0, nx1, ny1);
}
