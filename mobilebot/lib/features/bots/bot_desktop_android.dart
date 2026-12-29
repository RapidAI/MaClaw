import 'dart:async';
import 'dart:convert' show base64Decode;
import 'dart:typed_data';

import 'package:flutter/material.dart';

import '../../core/locale.dart';
import '../../core/json_safe.dart';
import '../../core/ui_kit.dart';
import 'bot_api.dart';

/// One polled adb screencap of a phone/tablet bot's redroid screen. The
/// redroid container has no browser page to stream, so the picture is a
/// frame loop from Hub's `desktop/frame` route — about one frame per tick,
/// paused while the app is backgrounded. `controlling` turns taps and drags
/// into adb input injections at device pixels.
class AndroidDesktopBody extends StatefulWidget {
  final BotApi api;
  final String botId;
  final bool controlling;

  const AndroidDesktopBody({
    super.key,
    required this.api,
    required this.botId,
    required this.controlling,
  });

  @override
  State<AndroidDesktopBody> createState() => _AndroidDesktopBodyState();
}

class _AndroidDesktopBodyState extends State<AndroidDesktopBody>
    with WidgetsBindingObserver {
  static const _activePollInterval = Duration(milliseconds: 250);
  static const _midPollInterval = Duration(milliseconds: 500);
  static const _idlePollInterval = Duration(milliseconds: 1000);

  final GlobalKey _imageKey = GlobalKey();
  Timer? _timer;
  bool _pending = false;
  bool _stale = false;
  int _unchangedStreak = 0;
  Uint8List? _frame;
  // The token of the picture in hand. It goes back with the next poll, so
  // a screen that did not change is not sent again.
  String _frameToken = '';
  int _frameWidth = 0;
  int _frameHeight = 0;
  Offset? _dragStart;
  Offset? _dragLatest;
  DateTime _dragStartedAt = DateTime.now();

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    _poll();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    // Backgrounded: stop the poll — an invisible screencap loop is pure
    // battery spend. The timer itself keeps running and skips ticks.
    if (state == AppLifecycleState.resumed && mounted) _poll();
  }

  @override
  void dispose() {
    _timer?.cancel();
    WidgetsBinding.instance.removeObserver(this);
    super.dispose();
  }

  Duration _nextInterval() {
    if (_unchangedStreak >= 6) return _idlePollInterval;
    if (_unchangedStreak >= 2) return _midPollInterval;
    return _activePollInterval;
  }

  void _scheduleNextPoll() {
    if (!mounted) return;
    _timer?.cancel();
    _timer = Timer(_nextInterval(), _poll);
  }

  Future<void> _poll() async {
    if (_pending) return;
    _pending = true;
    _timer?.cancel();
    try {
      final data = await widget.api.desktopFrame(
        widget.botId,
        frameToken: _frameToken,
      );
      if (!mounted) return;
      final state = syncText(data['desktop_state']);
      final base64 = syncText(data['image_base64']);
      if (state != 'running') {
        // asleep keeps the parent's wake pane; an empty body is an unknown
        // state, not a picture to swap in.
        _unchangedStreak = 6;
        if (mounted) setState(() => _stale = true);
        return;
      }
      // The device says the screen stopped refreshing. The picture stays
      // — it is the last thing the device showed — but it is not live.
      final frameState = syncText(data['frame_state']);
      if (base64.isEmpty) {
        // The screen did not move: the picture in hand is the current one,
        // so nothing is missing and the note goes away. Any other empty
        // answer is an unknown state — and the device's word about a
        // stopped screen still wins.
        final unchanged = data['unchanged'] == true;
        _unchangedStreak++;
        if (mounted) {
          setState(() => _stale = !(unchanged && frameState != 'stale'));
        }
        return;
      }
      final bytes = base64Decode(base64);
      if (bytes.isEmpty) {
        if (mounted) setState(() => _stale = true);
        return;
      }
      _unchangedStreak = 0;
      if (mounted) {
        setState(() {
          _stale = frameState == 'stale';
          _frame = bytes;
          _frameWidth = syncIntOr(data['width'], 0);
          _frameHeight = syncIntOr(data['height'], 0);
        });
      }
      // The token of the picture now in hand goes back with the next poll.
      final token = syncText(data['frame_token']);
      if (token.isNotEmpty) _frameToken = token;
    } on Object {
      _unchangedStreak = 6;
      if (mounted) setState(() => _stale = true);
    } finally {
      _pending = false;
      _scheduleNextPoll();
    }
  }

  Future<void> _send(Map<String, dynamic> input) async {
    try {
      await widget.api.desktopInput(widget.botId, input);
      // Wake up the polling loop immediately after user interaction.
      _unchangedStreak = 0;
      if (!_pending && mounted) {
        _timer?.cancel();
        _timer = Timer(const Duration(milliseconds: 120), _poll);
      }
    } on Object {
      // One lost touch is not a state change; the next one retries.
    }
  }

  /// Client point on the drawn image → device pixel. The frame fits its box
  /// (BoxFit.contain), so the letterbox offsets count in: a touch on the
  /// black margins sends nothing.
  Offset? _devicePoint(Offset local) {
    final box = _imageKey.currentContext?.findRenderObject() as RenderBox?;
    if (box == null || _frameWidth <= 0 || _frameHeight <= 0) return null;
    final size = box.size;
    // BoxFit.contain scales by the SMALLER ratio — the landscape-locked
    // page shows a portrait frame height-limited, so width alone would
    // overshoot the real pixels by the aspect difference.
    final scale = size.width / _frameWidth < size.height / _frameHeight
        ? size.width / _frameWidth
        : size.height / _frameHeight;
    final left = (size.width - _frameWidth * scale) / 2;
    final top = (size.height - _frameHeight * scale) / 2;
    final x = (local.dx - left) / scale;
    final y = (local.dy - top) / scale;
    if (x < 0 || y < 0 || x >= _frameWidth || y >= _frameHeight) return null;
    return Offset(x.floorToDouble(), y.floorToDouble());
  }

  void _onTapUp(TapUpDetails details) {
    if (!widget.controlling) return;
    final point = _devicePoint(details.localPosition);
    if (point == null) return;
    unawaited(
      _send({'action': 'tap', 'x': point.dx.toInt(), 'y': point.dy.toInt()}),
    );
  }

  void _onPanStart(DragStartDetails details) {
    if (!widget.controlling) return;
    _dragStartedAt = DateTime.now();
    _dragStart = _devicePoint(details.localPosition);
    _dragLatest = _dragStart;
  }

  void _onPanUpdate(DragUpdateDetails details) {
    if (!widget.controlling) return;
    // The swipe commits on pan end, which carries no position: keep the
    // latest point here instead.
    _dragLatest = _devicePoint(details.localPosition);
  }

  void _onPanEnd(DragEndDetails details) {
    if (!widget.controlling) return;
    final start = _dragStart;
    final end = _dragLatest;
    _dragStart = null;
    _dragLatest = null;
    if (start == null || end == null) return;
    if ((end.dx - start.dx).abs() < 12 && (end.dy - start.dy).abs() < 12) {
      // A stationary press-and-release is a tap on the release pixel.
      unawaited(
        _send({'action': 'tap', 'x': end.dx.toInt(), 'y': end.dy.toInt()}),
      );
      return;
    }
    // The slower the gesture, the longer the injection, so flicks stay
    // flicks.
    final duration = DateTime.now().difference(_dragStartedAt).inMilliseconds;
    final clamped = duration.clamp(120, 2000);
    unawaited(
      _send({
        'action': 'swipe',
        'x1': start.dx.toInt(),
        'y1': start.dy.toInt(),
        'x2': end.dx.toInt(),
        'y2': end.dy.toInt(),
        'duration_ms': clamped,
      }),
    );
  }

  @override
  Widget build(BuildContext context) {
    final S = context.S;
    final frame = _frame;
    if (frame == null) {
      // No frame yet — fetching. A screen that answered asleep (or a read
      // that failed) says so instead of pretending the picture is coming.
      return Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const AppLoading(centered: false),
            const SizedBox(height: 10),
            Text(
              _stale ? S.dtAndroidStale : S.dtAndroidFetching,
              key: const ValueKey('android-status'),
              style: Theme.of(context).textTheme.bodySmall,
            ),
          ],
        ),
      );
    }
    return Column(
      children: [
        Expanded(
          child: GestureDetector(
            behavior: HitTestBehavior.opaque,
            onTapUp: _onTapUp,
            onPanStart: _onPanStart,
            onPanUpdate: _onPanUpdate,
            onPanEnd: _onPanEnd,
            onPanCancel: () => _dragStart = null,
            // Expand, not Center: with loose constraints the image would
            // size to its own 1-frame pixels and every touch would land on
            // the black margins. Fitting the full box keeps the letterbox
            // math honest.
            child: SizedBox.expand(
              child: Image.memory(
                frame,
                key: _imageKey,
                fit: BoxFit.contain,
                gaplessPlayback: true,
                filterQuality: FilterQuality.low,
              ),
            ),
          ),
        ),
        if (_stale)
          Padding(
            padding: const EdgeInsets.only(top: 4),
            child: Text(
              S.dtAndroidStale,
              style: Theme.of(
                context,
              ).textTheme.bodySmall?.copyWith(color: Theme.of(context).colorScheme.error),
            ),
          ),
      ],
    );
  }
}
