import 'dart:async';
import 'dart:math' as math;

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'locale.dart';
import 'theme.dart';

/// Which side of the transcript a [MessageBubble] belongs to.
enum ChatRole { user, assistant }

/// Unified transcript bubble: user messages sit right-aligned on solid
/// `primary`, assistant messages sit left with an optional leading avatar on
/// `surfaceContainerHigh`. The [child] owns the content (plain text,
/// markdown, chips…); the bubble only decides geometry and default colors.
class MessageBubble extends StatelessWidget {
  final ChatRole role;
  final Widget child;
  final Widget? leading;
  final Color? color;
  final double maxWidth;
  final EdgeInsetsGeometry? padding;
  final EdgeInsetsGeometry margin;

  const MessageBubble({
    super.key,
    required this.role,
    required this.child,
    this.leading,
    this.color,
    required this.maxWidth,
    this.padding,
    this.margin = const EdgeInsets.only(bottom: AppSpacing.md),
  });

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;
    final isUser = role == ChatRole.user;
    // Muse-style message cards: soft charcoal / clean light surface cards for
    // assistant replies so prose and embedded option lists feel unified, and
    // vibrant primary rounded bubbles for user messages.
    final assistantCardBg = isDark
        ? const Color(0xFF1A1D24)
        : scheme.surfaceContainerLowest;
    final background = color ?? (isUser ? scheme.primary : assistantCardBg);
    final foreground = isUser ? scheme.onPrimary : scheme.onSurface;
    final bubble = Container(
      constraints: BoxConstraints(maxWidth: maxWidth),
      margin: margin,
      padding:
          padding ??
          (isUser
              ? const EdgeInsets.symmetric(horizontal: 16, vertical: 12)
              : const EdgeInsets.fromLTRB(16, 14, 16, 14)),
      decoration: BoxDecoration(
        color: background,
        borderRadius: BorderRadius.only(
          topLeft: const Radius.circular(20),
          topRight: const Radius.circular(20),
          bottomLeft: Radius.circular(isUser ? 20 : 18),
          bottomRight: Radius.circular(isUser ? 6 : 20),
        ),
        border: (!isUser && color == null)
            ? Border.all(
                color: scheme.outlineVariant.withValues(
                  alpha: isDark ? 0.35 : 0.7,
                ),
                width: 0.85,
              )
            : null,
      ),
      child: DefaultTextStyle.merge(
        style: TextStyle(color: foreground, height: 1.52),
        child: child,
      ),
    );
    if (isUser) {
      return Align(alignment: Alignment.centerRight, child: bubble);
    }
    return Align(
      alignment: Alignment.centerLeft,
      child: Row(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (leading != null) ...[
            leading!,
            const SizedBox(width: AppSpacing.sm),
          ],
          Flexible(child: bubble),
        ],
      ),
    );
  }
}

/// How wide one turn may be, as a fraction of the page width.
///
/// One number for every chat surface: a reply that reads as a wall of text
/// on one page and a narrow column on another is the same product wearing
/// two faces.
const double chatBubbleWidthFactor = 0.82;

/// The vertical rhythm between turns — one value for every chat surface.
const EdgeInsets chatBubbleMargin = EdgeInsets.only(bottom: AppSpacing.md);

/// What the assistant is doing right now.
///
/// The avatar carries it, so the person does not have to read a line to
/// know that the assistant listens, thinks or talks.
enum AssistantAvatarState { idle, listening, speaking, thinking }

/// The assistant's avatar.
///
/// One rounded square with four states: the microphone is open, the answer
/// is read out, a turn runs, or nothing is happening. The fill carries the
/// state as well, so it reads at a glance.
class AssistantAvatar extends StatelessWidget {
  const AssistantAvatar({super.key, required this.state});

  /// What the avatar shows.
  final AssistantAvatarState state;

  /// The side of the square.
  static const double size = 30;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final active =
        state == AssistantAvatarState.listening ||
        state == AssistantAvatarState.speaking;
    final background = active ? scheme.primary : scheme.primaryContainer;
    final foreground = active ? scheme.onPrimary : scheme.primary;
    return Container(
      key: const Key('assistant-avatar'),
      width: size,
      height: size,
      margin: const EdgeInsets.only(top: 2),
      decoration: BoxDecoration(
        color: background,
        borderRadius: BorderRadius.circular(AppRadius.sm),
      ),
      child: Center(
        child: switch (state) {
          AssistantAvatarState.listening => Icon(
            Icons.mic,
            size: size * 0.55,
            color: foreground,
          ),
          AssistantAvatarState.speaking => Icon(
            Icons.volume_up,
            size: size * 0.55,
            color: foreground,
          ),
          AssistantAvatarState.thinking => SizedBox(
            width: size * 0.5,
            height: size * 0.5,
            child: CircularProgressIndicator(
              strokeWidth: 2,
              color: foreground,
            ),
          ),
          AssistantAvatarState.idle => Icon(
            Icons.auto_awesome,
            size: size * 0.55,
            color: foreground,
          ),
        },
      ),
    );
  }
}

/// One turn of a transcript.
///
/// The geometry and the identity are decided here, not at each call site:
/// an assistant turn carries the assistant avatar, a person's turn is a
/// filled bubble with no avatar, and both are as wide as
/// [chatBubbleWidthFactor]. A surface with its own identity (a bot avatar)
/// passes [leading].
class ChatTurn extends StatelessWidget {
  const ChatTurn({
    super.key,
    required this.role,
    required this.child,
    this.state = AssistantAvatarState.idle,
    this.leading,
    this.color,
    this.margin = chatBubbleMargin,
  });

  /// Which side of the transcript this turn belongs to.
  final ChatRole role;

  /// The turn's content — the body, the thinking block, the file cards.
  final Widget child;

  /// What the assistant avatar shows. Ignored for a person's turn.
  final AssistantAvatarState state;

  /// Replaces the standard avatar. Null = [AssistantAvatar] for an
  /// assistant turn, nothing for a person's turn.
  final Widget? leading;

  /// A filled bubble instead of prose on the canvas (a failed turn).
  final Color? color;

  /// The gap to the next turn.
  final EdgeInsetsGeometry margin;

  @override
  Widget build(BuildContext context) {
    return MessageBubble(
      role: role,
      color: color,
      maxWidth: MediaQuery.of(context).size.width * chatBubbleWidthFactor,
      margin: margin,
      leading:
          leading ??
          (role == ChatRole.assistant
              ? AssistantAvatar(state: state)
              : null),
      child: child,
    );
  }
}

/// The big mic ball of a talk turn.
///
/// It floats above the composer while the person holds the mic: a raised
/// disc with the mic glyph in the middle, a waveform ring around it that
/// follows the input level, and the line that says what releasing will do.
///
/// The page puts it **above** the composer, never inside it: the composer
/// is pinned to the bottom, so the ball may take the transcript's room but
/// must never move the button the finger is holding.
class VoiceOrb extends StatelessWidget {
  const VoiceOrb({
    super.key,
    required this.level,
    required this.cancelArmed,
    this.diameter = 96,
  });

  /// Live 0..1 input level. Null means the path reports no samples (system
  /// recognition) — the waveform breathes on its own then.
  final ValueListenable<double?>? level;

  /// The finger slid up far enough: releasing drops the turn.
  final bool cancelArmed;

  /// The diameter of the ball.
  final double diameter;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final l10n = context.S;
    final fill = cancelArmed ? scheme.error : scheme.primary;
    return SizedBox(
      key: const ValueKey('voice-orb'),
      height: diameter + 34,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          SizedBox(
            width: diameter,
            height: diameter,
            child: Stack(
              alignment: Alignment.center,
              children: [
                _OrbWave(
                  diameter: diameter,
                  color: fill,
                  level: level,
                ),
                _OrbCore(diameter: diameter, color: fill),
              ],
            ),
          ),
          const SizedBox(height: AppSpacing.xs),
          // The hint is capped: a long translation must not widen the
          // ball past the page.
          ConstrainedBox(
            constraints: BoxConstraints(maxWidth: diameter * 3),
            child: Text(
              cancelArmed ? l10n.talkReleaseCancel : l10n.talkReleaseToSend,
              key: const ValueKey('voice-orb-hint'),
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              textAlign: TextAlign.center,
              style: theme.textTheme.labelSmall?.copyWith(
                color: cancelArmed ? scheme.error : scheme.onSurfaceVariant,
              ),
            ),
          ),
        ],
      ),
    );
  }
}

/// The disc in the middle of the ball.
///
/// The mic sits on a raised tile with a hairline border — the product's
/// own card grammar, not a filled button — so the waveform around it stays
/// the loudest thing on screen.
class _OrbCore extends StatelessWidget {
  const _OrbCore({required this.diameter, required this.color});

  final double diameter;
  final Color color;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final size = diameter * 0.62;
    return Container(
      key: const ValueKey('voice-orb-core'),
      width: size,
      height: size,
      decoration: BoxDecoration(
        shape: BoxShape.circle,
        color: scheme.surfaceContainerHighest,
        border: Border.all(color: scheme.outlineVariant),
      ),
      child: Icon(Icons.mic, size: diameter * 0.26, color: color),
    );
  }
}

/// The waveform around the ball.
///
/// The bars are the voice: their length follows the input level, so the
/// person can see that the microphone hears them. A path that reports no
/// samples (system recognition) has no level to follow, so the ring keeps
/// a slow breath of its own instead of standing still.
class _OrbWave extends StatefulWidget {
  const _OrbWave({
    required this.diameter,
    required this.color,
    required this.level,
  });

  final double diameter;
  final Color color;
  final ValueListenable<double?>? level;

  @override
  State<_OrbWave> createState() => _OrbWaveState();
}

class _OrbWaveState extends State<_OrbWave>
    with SingleTickerProviderStateMixin {
  late final AnimationController _ctrl;

  /// Whether the ring is breathing on its own.
  bool _breathing = false;

  @override
  void initState() {
    super.initState();
    _ctrl = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 1100),
    );
  }

  @override
  void dispose() {
    _ctrl.dispose();
    super.dispose();
  }

  /// Starts or stops the breath.
  ///
  /// A path with a real level drives the ring by itself, so the breath
  /// is only for the paths that report no samples. The switch waits for
  /// the end of the frame: starting the controller inside a build would
  /// notify its listeners while the tree is still being built.
  void _setBreathing(bool on) {
    if (on == _breathing) return;
    _breathing = on;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      if (on) {
        _ctrl.repeat(reverse: true);
      } else {
        _ctrl.stop();
      }
    });
  }

  @override
  Widget build(BuildContext context) {
    final source = widget.level;
    if (source == null) {
      _setBreathing(true);
      return _breathingRing();
    }
    return ValueListenableBuilder<double?>(
      valueListenable: source,
      builder: (context, value, _) {
        _setBreathing(value == null);
        return value == null ? _breathingRing() : _ring(value);
      },
    );
  }

  /// The ring, painted at a fixed [level].
  Widget _ring(double level) {
    return CustomPaint(
      key: const ValueKey('voice-orb-ring'),
      size: Size.square(widget.diameter),
      painter: _WaveformPainter(color: widget.color, level: level),
    );
  }

  /// The ring, breathing on its own: this path reports no samples.
  Widget _breathingRing() {
    return AnimatedBuilder(
      animation: _ctrl,
      builder: (context, _) {
        final breath = Curves.easeInOut.transform(_ctrl.value);
        return _ring(0.12 + 0.18 * breath);
      },
    );
  }
}

/// The length of one bar of the waveform ring.
///
/// A pure function, so the shape can be checked without a device: the bar
/// grows from the rim of the core disc outwards, [level] is the input
/// level (0..1) and [theta] the angle of the bar around the ring.
///
/// A quiet voice is a thin ring; a loud one is a flower. Three soft lobes
/// keep the shape from looking like a gauge.
double waveformBarLength({
  required double diameter,
  required double level,
  required double theta,
}) {
  final radius = diameter / 2;
  // The bars start just under the rim of the core disc: the disc is drawn
  // on top of them, so the ring reads as coming from behind it.
  final inner = radius * 0.52;
  final span = radius - inner;
  final v = level.clamp(0.0, 1.0);
  final shape = 0.35 + 0.65 * (0.5 + 0.5 * math.sin(3 * theta));
  return span * (0.16 + 0.84 * v) * shape;
}

/// The bars of the waveform ring.
class _WaveformPainter extends CustomPainter {
  const _WaveformPainter({required this.color, required this.level});

  final Color color;

  /// The input level, 0..1.
  final double level;

  /// How many bars the ring has.
  static const int bars = 48;

  @override
  void paint(Canvas canvas, Size size) {
    final center = size.center(Offset.zero);
    final radius = size.shortestSide / 2;
    // The bars grow from under the core disc outwards.
    final inner = radius * 0.52;
    final v = level.clamp(0.0, 1.0);
    final paint = Paint()
      ..color = color.withValues(alpha: 0.45 + 0.45 * v)
      ..strokeWidth = 2.4
      ..strokeCap = StrokeCap.round;
    for (var i = 0; i < bars; i++) {
      final theta = (i / bars) * 2 * math.pi;
      final len = waveformBarLength(
        diameter: size.shortestSide,
        level: v,
        theta: theta,
      );
      final dir = Offset(math.cos(theta), math.sin(theta));
      canvas.drawLine(center + dir * inner, center + dir * (inner + len), paint);
    }
  }

  @override
  bool shouldRepaint(_WaveformPainter old) =>
      old.level != level || old.color != color;
}
/// One web source shown under an assistant answer.
class SourceRow {
  const SourceRow({
    required this.title,
    required this.url,
    required this.snippet,
  });

  final String title;
  final String url;
  final String snippet;
}

/// The source block of an assistant reply — 「已联网检索 · N 个来源」.
///
/// The layout grammar (a compact disclosure under the answer, source rows
/// with title / domain / snippet) is the one a chat app uses, but the look
/// is the product's own: steel-blue theme colors, hairline borders, no
/// shadows, no emoji.
class CitationBlock extends StatelessWidget {
  const CitationBlock({
    super.key,
    required this.rows,
    this.onOpen,
  });

  /// Sources to list. An empty list renders nothing at all (SizedBox.shrink).
  final List<SourceRow> rows;

  /// Called with the source URL when a row is tapped. Null means the row
  /// is not tappable.
  final void Function(String url)? onOpen;

  @override
  Widget build(BuildContext context) {
    if (rows.isEmpty) return const SizedBox.shrink();
    // The disclosure state lives in a private StatefulWidget: this wrapper
    // stays stateless, but the expansion survives a rebuild of the parent.
    return _SourcesBlock(rows: rows, onOpen: onOpen);
  }
}

/// The block itself — collapsed by default, one row per source.
class _SourcesBlock extends StatefulWidget {
  const _SourcesBlock({required this.rows, this.onOpen});

  final List<SourceRow> rows;
  final void Function(String url)? onOpen;

  @override
  State<_SourcesBlock> createState() => _SourcesBlockState();
}

class _SourcesBlockState extends State<_SourcesBlock> {
  /// 收起为默认：答案先读完，想看证据再展开。
  bool _expanded = false;

  void _toggle() => setState(() => _expanded = !_expanded);

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final l10n = context.S;

    return Material(
      // A faint wash on the canvas plus one hairline — no shadow, so the
      // block never floats above the answer like a consumer-app card.
      color: scheme.surfaceContainerHighest.withValues(alpha: 0.3),
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(AppRadius.sm),
        side: BorderSide(color: scheme.outlineVariant.withValues(alpha: 0.7)),
      ),
      clipBehavior: Clip.antiAlias,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          InkWell(
            onTap: _toggle,
            child: Padding(
              padding: const EdgeInsets.symmetric(
                horizontal: AppSpacing.md,
                vertical: AppSpacing.sm,
              ),
              child: Row(
                children: [
                  Icon(Icons.public, size: 14, color: scheme.primary),
                  const SizedBox(width: AppSpacing.sm),
                  Expanded(
                    child: Text(
                      l10n.asstSourcesTitle(widget.rows.length),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: theme.textTheme.labelSmall?.copyWith(
                        color: scheme.onSurfaceVariant,
                        fontWeight: FontWeight.w600,
                      ),
                    ),
                  ),
                  // Chevron points right while collapsed, down when open.
                  AnimatedRotation(
                    turns: _expanded ? 0 : 0.25,
                    duration: const Duration(milliseconds: 150),
                    child: Icon(
                      Icons.expand_more,
                      size: 16,
                      color: scheme.onSurfaceVariant,
                    ),
                  ),
                ],
              ),
            ),
          ),
          if (_expanded) ...[
            Container(
              height: 1,
              color: scheme.outlineVariant.withValues(alpha: 0.6),
            ),
            for (final row in widget.rows)
              _SourceRowView(row: row, onOpen: widget.onOpen),
          ],
        ],
      ),
    );
  }
}

/// One source: title (falls back to the url), domain, snippet.
class _SourceRowView extends StatelessWidget {
  const _SourceRowView({required this.row, this.onOpen});

  final SourceRow row;
  final void Function(String url)? onOpen;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;

    final title = row.title.trim().isEmpty ? row.url.trim() : row.title.trim();
    final domain = _citationDomainOf(row.url);
    final snippet = row.snippet.trim();

    final content = Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Icon(Icons.link, size: 14, color: scheme.onSurfaceVariant),
        const SizedBox(width: AppSpacing.sm),
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                title,
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: theme.textTheme.titleSmall?.copyWith(
                  color: scheme.primary,
                  fontWeight: FontWeight.w600,
                ),
              ),
              if (domain.isNotEmpty)
                Text(
                  domain,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.labelSmall?.copyWith(
                    color: scheme.onSurfaceVariant,
                  ),
                ),
              if (snippet.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.only(top: AppSpacing.xs),
                  child: Text(
                    snippet,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: theme.textTheme.bodySmall?.copyWith(
                      color: scheme.onSurfaceVariant,
                      height: 1.35,
                    ),
                  ),
                ),
            ],
          ),
        ),
      ],
    );

    final padded = Padding(
      padding: const EdgeInsets.symmetric(
        horizontal: AppSpacing.md,
        vertical: AppSpacing.sm,
      ),
      child: content,
    );

    // Without a callback the row is inert — no ripple, no hover, no cursor.
    if (onOpen == null) return padded;
    return InkWell(
      onTap: () => onOpen!(row.url),
      child: padded,
    );
  }
}

/// Host of [url]; the raw url when it carries no host (or no scheme).
String _citationDomainOf(String url) {
  final trimmed = url.trim();
  if (trimmed.isEmpty) return '';
  final host = Uri.tryParse(trimmed)?.host ?? '';
  return host.isEmpty ? trimmed : host;
}

/// Unified chat composer: Doubao-inspired floating rounded capsule with
/// optional top mode bar, one-tap keyboard/hold-to-talk bar switch,
/// attach/mic inside, and supplement/stop around the filled send button.
class ChatComposer extends StatefulWidget {
  final TextEditingController controller;
  final String hint;
  final bool sending;

  /// Whether a question sent while a turn runs joins the background
  /// instead of waiting for it.
  ///
  /// The send button stays usable: the running turn is not the only thing
  /// the person can ask for.
  final bool queueWhileSending;

  final VoidCallback onSend;
  final ValueChanged<String>? onSubmitted;
  final TextInputAction textInputAction;
  final VoidCallback? onAttach;
  final String? attachTooltip;
  final VoidCallback? onMic;

  /// Press-and-hold talk on the mic button.
  ///
  /// When [onTalkStart] is set the mic becomes a hold-to-talk button and
  /// the plain tap button ([onMic]) is not rendered. Null keeps the old
  /// tap behaviour.
  final VoidCallback? onTalkStart;

  /// The finger moved while it was down. [upward] is how far it
  /// travelled upwards from the press origin, in logical pixels (0 when
  /// it moved down or sideways).
  final void Function(double upward)? onTalkMove;

  /// The finger went up.
  final VoidCallback? onTalkEnd;

  /// The pointer was cancelled — the gesture was taken over by
  /// something else. The turn must be dropped.
  final VoidCallback? onTalkCancel;

  /// The cancel is armed: the button shows the cancel affordance
  /// instead of the plain mic.
  final bool talkCancelArmed;

  /// True while a finger is actively holding the talk button or voice bar.
  ///
  /// Keeps [_TalkMicButton] mounted so its raw [Listener] is not destroyed
  /// mid-press when [listening] transitions to true.
  final bool talkActive;

  final bool listening;

  /// True while captured audio is being transcribed (e.g. local SenseVoice
  /// inference or model loading) after the mic has closed.
  final bool recognizing;

  /// 输入栏上方的常驻聆听行。空则不占位。回退时由调用方换成
  /// 实际引擎文案，并保留原因。
  final String? listenStatus;

  /// Optional 0..1 PCM level. Null while [listening] means the path has no
  /// samples (system recognition) — pulse only, do not invent a meter.
  /// Widget tests inject this; production passes the capture notifier.
  final ValueListenable<double?>? level;

  final VoidCallback? onSupplement;
  final VoidCallback? onStop;

  /// Attachments staged or staged-in-progress for the next message. Rendered
  /// as a chip row above the input so the person sees what will be sent.
  final List<Widget> attachments;

  /// Optional compact toolbar above the input capsule (for example, Plan Mode
  /// toggle or quick shortcuts).
  final Widget? topSlot;

  /// When true and [onTalkStart] is provided, shows a Doubao-style toggle
  /// button to switch between keyboard typing and a full-width hold-to-talk
  /// capsule.
  final bool enableVoiceBarToggle;

  /// Blocks attach and mic while an upload is running: one queue at a time,
  /// and a half-sent file must not be quoted in a message yet.
  final bool busy;

  const ChatComposer({
    super.key,
    required this.controller,
    required this.hint,
    required this.sending,
    this.queueWhileSending = false,
    required this.onSend,
    this.onSubmitted,
    this.textInputAction = TextInputAction.send,
    this.onAttach,
    this.attachTooltip,
    this.onMic,
    this.onTalkStart,
    this.onTalkMove,
    this.onTalkEnd,
    this.onTalkCancel,
    this.talkCancelArmed = false,
    this.talkActive = false,
    this.listening = false,
    this.recognizing = false,
    this.listenStatus,
    this.level,
    this.onSupplement,
    this.onStop,
    this.attachments = const [],
    this.topSlot,
    this.enableVoiceBarToggle = false,
    this.busy = false,
  });

  @override
  State<ChatComposer> createState() => _ChatComposerState();
}

class _ChatComposerState extends State<ChatComposer> {
  bool _voiceBarMode = false;
  Timer? _voiceTimer;
  int _voiceSeconds = 0;

  @override
  void initState() {
    super.initState();
    if (widget.listening) _startVoiceTimer();
  }

  @override
  void didUpdateWidget(covariant ChatComposer oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.onTalkStart == null && _voiceBarMode) {
      _voiceBarMode = false;
    }
    if (widget.listening && !oldWidget.listening) {
      _startVoiceTimer();
    } else if (!widget.listening && oldWidget.listening) {
      _stopVoiceTimer();
    }
  }

  @override
  void dispose() {
    _voiceTimer?.cancel();
    super.dispose();
  }

  void _startVoiceTimer() {
    _voiceTimer?.cancel();
    _voiceSeconds = 0;
    _voiceTimer = Timer.periodic(const Duration(seconds: 1), (_) {
      if (!mounted) return;
      setState(() => _voiceSeconds++);
    });
  }

  void _stopVoiceTimer() {
    _voiceTimer?.cancel();
    _voiceTimer = null;
    _voiceSeconds = 0;
  }

  String _formatVoiceDuration(int totalSeconds) {
    final m = totalSeconds ~/ 60;
    final s = (totalSeconds % 60).toString().padLeft(2, '0');
    return '$m:$s';
  }

  void _toggleVoiceBar() {
    HapticFeedback.selectionClick();
    if (!_voiceBarMode) {
      FocusScope.of(context).unfocus();
    }
    setState(() => _voiceBarMode = !_voiceBarMode);
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final canVoiceBar =
        widget.enableVoiceBarToggle && widget.onTalkStart != null;
    final showVoiceBar = canVoiceBar && _voiceBarMode;
    // Muse inline voice recording strip activates during tap-to-dictate or
    // hands-free listening — never while a finger is actively holding
    // `_TalkMicButton` (unmounting the button mid-press would drop its Listener).
    final showMuseVoiceStrip =
        widget.listening && !showVoiceBar && !widget.talkActive;
    final pillBg = showVoiceBar && widget.listening
        ? (widget.talkCancelArmed
            ? scheme.errorContainer.withValues(alpha: 0.72)
            : scheme.primaryContainer.withValues(alpha: 0.78))
        : (isDark ? const Color(0xFF1A1D24) : scheme.surfaceContainerLowest);

    return SafeArea(
      top: false,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(12, 6, 12, 10),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (widget.topSlot != null)
              Padding(
                padding: const EdgeInsets.only(bottom: 6),
                child: widget.topSlot!,
              ),
            if (widget.listenStatus != null && widget.listenStatus!.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(left: 16, right: 8, bottom: 4),
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    if (widget.recognizing) ...[
                      SizedBox(
                        key: const ValueKey('listen-status-spinner'),
                        width: 12,
                        height: 12,
                        child: CircularProgressIndicator(
                          strokeWidth: 1.8,
                          color: scheme.primary,
                        ),
                      ),
                      const SizedBox(width: 6),
                    ],
                    Flexible(
                      child: Text(
                        widget.listenStatus!,
                        key: const ValueKey('listen-status'),
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                        style: theme.textTheme.bodySmall?.copyWith(
                          color: scheme.primary,
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            if (widget.attachments.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(left: 4, right: 4, bottom: 6),
                child: Wrap(
                  key: const ValueKey('composer-attachments'),
                  spacing: 6,
                  runSpacing: 4,
                  children: widget.attachments,
                ),
              ),
            // Muse unified full-pill composer: houses +, input/voice strip,
            // mic/stop, and vibrant blue circular send button in one capsule.
            AnimatedContainer(
              duration: const Duration(milliseconds: 160),
              decoration: BoxDecoration(
                color: pillBg,
                borderRadius: BorderRadius.circular(28),
                border: Border.all(
                  color: (widget.listening && widget.talkCancelArmed)
                      ? scheme.error.withValues(alpha: 0.65)
                      : scheme.outlineVariant.withValues(
                          alpha: isDark ? 0.35 : 0.75,
                        ),
                  width: 0.9,
                ),
                boxShadow: isDark
                    ? null
                    : [
                        BoxShadow(
                          color: scheme.shadow.withValues(alpha: 0.05),
                          blurRadius: 12,
                          offset: const Offset(0, 3),
                        ),
                      ],
              ),
              child: Padding(
                padding: const EdgeInsets.fromLTRB(6, 4, 6, 4),
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    if (showMuseVoiceStrip &&
                        (widget.controller.text.isNotEmpty ||
                            (widget.listenStatus != null &&
                                widget.listenStatus!.isNotEmpty)))
                      Padding(
                        padding: const EdgeInsets.fromLTRB(12, 4, 12, 0),
                        child: TextField(
                          controller: widget.controller,
                          minLines: 1,
                          maxLines: 3,
                          textInputAction: widget.textInputAction,
                          onSubmitted: widget.onSubmitted,
                          style: theme.textTheme.bodyMedium,
                          decoration: InputDecoration(
                            hintText: widget.hint,
                            filled: false,
                            isDense: true,
                            border: InputBorder.none,
                            enabledBorder: InputBorder.none,
                            contentPadding: const EdgeInsets.symmetric(
                              vertical: 4,
                            ),
                          ),
                        ),
                      ),
                    if (showMuseVoiceStrip)
                      Row(
                        key: const ValueKey('composer-muse-voice-strip'),
                        children: [
                          IconButton(
                            key: const ValueKey('composer-voice-discard'),
                            onPressed: widget.busy
                                ? null
                                : () {
                                    HapticFeedback.lightImpact();
                                    if (widget.talkActive &&
                                        widget.onTalkCancel != null) {
                                      widget.onTalkCancel!();
                                    } else if (widget.onMic != null) {
                                      widget.controller.clear();
                                      widget.onMic!();
                                    } else if (widget.onTalkCancel != null) {
                                      widget.onTalkCancel!();
                                    }
                                  },
                            visualDensity: VisualDensity.compact,
                            icon: Icon(
                              Icons.delete_outline_rounded,
                              size: 22,
                              color: isDark
                                  ? Colors.white.withValues(alpha: 0.88)
                                  : scheme.onSurface,
                            ),
                            tooltip: isZh ? '丢弃语音' : 'Discard voice',
                          ),
                          const SizedBox(width: 2),
                          if (canVoiceBar)
                            IconButton(
                              key: const ValueKey('composer-voice-mode-toggle'),
                              onPressed: null,
                              visualDensity: VisualDensity.compact,
                              padding: EdgeInsets.zero,
                              constraints: const BoxConstraints.tightFor(
                                width: 28,
                                height: 28,
                              ),
                              icon: Icon(
                                Icons.graphic_eq_rounded,
                                size: 16,
                                color: scheme.onSurfaceVariant
                                    .withValues(alpha: 0.45),
                              ),
                            ),
                          Text(
                            _formatVoiceDuration(_voiceSeconds),
                            key: const ValueKey('composer-voice-timer'),
                            style: theme.textTheme.bodyMedium?.copyWith(
                              color: scheme.onSurfaceVariant,
                              fontFeatures: const [
                                FontFeature.tabularFigures(),
                              ],
                            ),
                          ),
                          const SizedBox(width: 6),
                          // Keeps existing mic-level / pulse test indicators
                          // integrated cleanly beside the waveform.
                          _MicLevelIcon(
                            listening: widget.listening,
                            level: widget.level,
                            color: scheme.primary,
                          ),
                          const SizedBox(width: 6),
                          Expanded(
                            child: _MuseVoiceWaveform(
                              level: widget.level,
                              color: isDark ? Colors.white : scheme.primary,
                            ),
                          ),
                          const SizedBox(width: 8),
                          // Circular dark stop button (Muse style)
                          Material(
                            color: isDark
                                ? const Color(0xFF2B2F3A)
                                : scheme.surfaceContainerHighest,
                            shape: const CircleBorder(),
                            child: InkWell(
                              key: const ValueKey('composer-voice-stop'),
                              customBorder: const CircleBorder(),
                              onPressed: widget.busy
                                  ? null
                                  : () {
                                      HapticFeedback.lightImpact();
                                      if (widget.talkActive &&
                                          widget.onTalkEnd != null) {
                                        widget.onTalkEnd!();
                                      } else if (widget.onMic != null) {
                                        widget.onMic!();
                                      } else if (widget.onTalkEnd != null) {
                                        widget.onTalkEnd!();
                                      }
                                    },
                              child: Tooltip(
                                message: context.S.composerMicStop,
                                child: SizedBox(
                                  width: 36,
                                  height: 36,
                                  child: Icon(
                                    Icons.stop_rounded,
                                    size: 18,
                                    color: isDark
                                        ? Colors.white
                                        : scheme.onSurface,
                                  ),
                                ),
                              ),
                            ),
                          ),
                          const SizedBox(width: 6),
                          // Vibrant blue circular send button (Muse style)
                          _MusePrimaryCircleButton(
                            onPressed:
                                widget.sending && !widget.queueWhileSending
                                    ? null
                                    : () {
                                        if (widget.talkActive &&
                                            widget.onTalkEnd != null) {
                                          widget.onTalkEnd!();
                                          return;
                                        }
                                        widget.onMic?.call();
                                        if (widget.controller.text
                                            .trim()
                                            .isNotEmpty) {
                                          widget.onSend();
                                        }
                                      },
                            tooltip: context.S.composerSend,
                            icon: Icons.arrow_upward_rounded,
                            loading:
                                widget.sending && !widget.queueWhileSending,
                          ),
                        ],
                      )
                    else
                      Row(
                        crossAxisAlignment: CrossAxisAlignment.end,
                        children: [
                          if (widget.onAttach != null && !showVoiceBar)
                            IconButton(
                              onPressed: widget.busy ? null : widget.onAttach,
                              visualDensity: VisualDensity.compact,
                              icon: const Icon(Icons.add_rounded, size: 24),
                              tooltip: widget.attachTooltip ??
                                  context.S.composerAttach,
                            ),
                          if (canVoiceBar)
                            IconButton(
                              key: const ValueKey('composer-voice-mode-toggle'),
                              onPressed: (widget.busy || widget.listening)
                                  ? null
                                  : _toggleVoiceBar,
                              visualDensity: VisualDensity.compact,
                              icon: Icon(
                                showVoiceBar
                                    ? Icons.keyboard_alt_outlined
                                    : Icons.graphic_eq_rounded,
                                size: 20,
                                color: showVoiceBar
                                    ? scheme.primary
                                    : scheme.onSurfaceVariant,
                              ),
                              tooltip: showVoiceBar
                                  ? (isZh ? '切回键盘输入' : 'Switch to keyboard')
                                  : (isZh ? '按住说话模式' : 'Hold-to-talk bar'),
                            ),
                          if (showVoiceBar)
                            Expanded(
                              child: _HoldToTalkBar(
                                listening: widget.listening,
                                cancelArmed: widget.talkCancelArmed,
                                enabled: !widget.busy,
                                onStart: widget.onTalkStart!,
                                onMove: widget.onTalkMove,
                                onEnd: widget.onTalkEnd,
                                onCancel: widget.onTalkCancel,
                              ),
                            )
                          else ...[
                            Expanded(
                              child: TextField(
                                controller: widget.controller,
                                minLines: 1,
                                maxLines: 5,
                                textInputAction: widget.textInputAction,
                                onSubmitted: widget.onSubmitted,
                                decoration: InputDecoration(
                                  hintText: widget.hint,
                                  filled: false,
                                  border: InputBorder.none,
                                  enabledBorder: InputBorder.none,
                                  contentPadding: EdgeInsets.fromLTRB(
                                    (widget.onAttach == null && !canVoiceBar)
                                        ? 14
                                        : 4,
                                    11,
                                    4,
                                    11,
                                  ),
                                ),
                              ),
                            ),
                            if (widget.onSupplement != null)
                              IconButton(
                                onPressed: widget.onSupplement,
                                visualDensity: VisualDensity.compact,
                                icon: const Icon(Icons.playlist_add, size: 20),
                                tooltip: context.S.composerSupplement,
                              ),
                            if (widget.onTalkStart != null)
                              _TalkMicButton(
                                listening: widget.listening,
                                level: widget.level,
                                cancelArmed: widget.talkCancelArmed,
                                enabled: !widget.busy,
                                onStart: widget.onTalkStart!,
                                onMove: widget.onTalkMove,
                                onEnd: widget.onTalkEnd,
                                onCancel: widget.onTalkCancel,
                              )
                            else if (widget.onMic != null)
                              IconButton(
                                onPressed: widget.busy ? null : widget.onMic,
                                visualDensity: VisualDensity.compact,
                                icon: _MicLevelIcon(
                                  listening: widget.listening,
                                  level: widget.level,
                                  color: scheme.onSurfaceVariant,
                                ),
                                tooltip: context.S.composerMicStart,
                              ),
                          ],
                          const SizedBox(width: 4),
                          if (widget.onStop != null)
                            Padding(
                              padding: const EdgeInsets.only(bottom: 2),
                              child: _MusePrimaryCircleButton(
                                onPressed: widget.onStop,
                                tooltip: context.S.composerStop,
                                icon: Icons.stop_rounded,
                              ),
                            )
                          else if (!showVoiceBar)
                            Padding(
                              padding: const EdgeInsets.only(bottom: 2),
                              child: _MusePrimaryCircleButton(
                                onPressed:
                                    widget.sending && !widget.queueWhileSending
                                        ? null
                                        : widget.onSend,
                                tooltip: context.S.composerSend,
                                icon: Icons.arrow_upward_rounded,
                                loading:
                                    widget.sending && !widget.queueWhileSending,
                              ),
                            )
                          else if (widget.onAttach != null)
                            IconButton.tonal(
                              onPressed: widget.busy ? null : widget.onAttach,
                              icon: const Icon(Icons.add_rounded),
                              tooltip: widget.attachTooltip ??
                                  context.S.composerAttach,
                            ),
                        ],
                      ),
                  ],
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// Muse-style circular vibrant primary action button (send arrow or stop square).
class _MusePrimaryCircleButton extends StatelessWidget {
  const _MusePrimaryCircleButton({
    required this.onPressed,
    required this.tooltip,
    required this.icon,
    this.loading = false,
  });

  final VoidCallback? onPressed;
  final String tooltip;
  final IconData icon;
  final bool loading;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final enabled = onPressed != null;
    return Tooltip(
      message: tooltip,
      child: Material(
        color: enabled
            ? scheme.primary
            : scheme.surfaceContainerHighest.withValues(alpha: 0.7),
        shape: const CircleBorder(),
        child: InkWell(
          customBorder: const CircleBorder(),
          onTap: onPressed,
          child: SizedBox(
            width: 38,
            height: 38,
            child: Center(
              child: loading
                  ? SizedBox(
                      width: 17,
                      height: 17,
                      child: CircularProgressIndicator(
                        strokeWidth: 2,
                        color: scheme.onPrimary,
                      ),
                    )
                  : Icon(
                      icon,
                      size: 20,
                      color:
                          enabled ? scheme.onPrimary : scheme.onSurfaceVariant,
                    ),
            ),
          ),
        ),
      ),
    );
  }
}

/// Muse-style horizontal dotted-pill waveform visualizer driven by live audio
/// [level] (or a subtle ambient ripple when the platform provides no samples).
class _MuseVoiceWaveform extends StatefulWidget {
  const _MuseVoiceWaveform({
    required this.level,
    required this.color,
  });

  final ValueListenable<double?>? level;
  final Color color;

  @override
  State<_MuseVoiceWaveform> createState() => _MuseVoiceWaveformState();
}

class _MuseVoiceWaveformState extends State<_MuseVoiceWaveform>
    with SingleTickerProviderStateMixin {
  late final AnimationController _controller;

  @override
  void initState() {
    super.initState();
    _controller = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 1100),
    )..repeat();
  }

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      height: 26,
      child: AnimatedBuilder(
        animation: widget.level == null
            ? _controller
            : Listenable.merge([_controller, widget.level!]),
        builder: (context, _) {
          final rawLevel = widget.level?.value;
          return CustomPaint(
            painter: _MuseWaveformPainter(
              phase: _controller.value * 2 * math.pi,
              level: rawLevel,
              color: widget.color,
            ),
          );
        },
      ),
    );
  }
}

class _MuseWaveformPainter extends CustomPainter {
  const _MuseWaveformPainter({
    required this.phase,
    required this.level,
    required this.color,
  });

  final double phase;
  final double? level;
  final Color color;

  @override
  void paint(Canvas canvas, Size size) {
    const barWidth = 2.4;
    const gap = 3.6;
    const step = barWidth + gap;
    final count = (size.width / step).floor().clamp(8, 36);
    final totalWidth = count * step - gap;
    final startX = (size.width - totalWidth) / 2;
    final centerY = size.height / 2;
    final amplitude = level == null ? 0.45 : level!.clamp(0.12, 1.0);

    final paint = Paint()
      ..color = color.withValues(alpha: 0.9)
      ..strokeCap = StrokeCap.round
      ..style = PaintingStyle.fill;

    for (var i = 0; i < count; i++) {
      final norm = i / math.max(1, count - 1);
      // Center-weighted envelope with two traveling harmonic peaks like Muse.
      final envelope = math.sin(norm * math.pi);
      final wave = (math.sin(phase + i * 0.65).abs() * 0.65 +
          math.cos(phase * 1.4 - i * 0.35).abs() * 0.35);
      final isPeak = wave > 0.72 && envelope > 0.35;
      final barHeight = isPeak
          ? (3.0 + (size.height - 6.0) * amplitude * wave * envelope)
              .clamp(3.0, size.height - 2.0)
          : 2.6;
      final x = startX + i * step;
      final rect = RRect.fromRectAndRadius(
        Rect.fromCenter(
          center: Offset(x + barWidth / 2, centerY),
          width: barWidth,
          height: barHeight,
        ),
        const Radius.circular(barWidth / 2),
      );
      canvas.drawRRect(rect, paint);
    }
  }

  @override
  bool shouldRepaint(covariant _MuseWaveformPainter oldDelegate) =>
      oldDelegate.phase != phase ||
      oldDelegate.level != level ||
      oldDelegate.color != color;
}


/// The hold-to-talk mic.
///
/// A [Listener], not a [GestureDetector]: a tap recogniser and a vertical
/// drag recogniser in the same [GestureDetector] compete, and the drag
/// would cancel the tap. Raw pointer events give the coordinates with no
/// competition, and the press starts the microphone the instant the
/// finger lands — a long-press timeout would make the button feel dead.
///
/// The button underneath keeps the plain mic's look and shows its own
/// ripple; the press itself is read from the pointer events above.
class _TalkMicButton extends StatefulWidget {
  const _TalkMicButton({
    required this.listening,
    required this.level,
    required this.cancelArmed,
    required this.enabled,
    required this.onStart,
    required this.onMove,
    required this.onEnd,
    required this.onCancel,
  });

  final bool listening;
  final ValueListenable<double?>? level;
  final bool cancelArmed;
  final bool enabled;
  final VoidCallback onStart;
  final void Function(double upward)? onMove;
  final VoidCallback? onEnd;
  final VoidCallback? onCancel;

  @override
  State<_TalkMicButton> createState() => _TalkMicButtonState();
}

class _TalkMicButtonState extends State<_TalkMicButton> {
  /// Where the finger went down. The upward distance is measured from
  /// here, not from the last move: a finger that drifts down half way
  /// has not un-armed the cancel.
  double _originY = 0;

  /// The pointer that owns the press.
  ///
  /// Only one finger may hold the button: a second one landing on it must
  /// not restart the turn (the ball would blink out and come back).
  int? _pointer;

  @override
  void didUpdateWidget(covariant _TalkMicButton oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.cancelArmed != oldWidget.cancelArmed && widget.listening) {
      HapticFeedback.selectionClick();
    }
  }

  @override
  void dispose() {
    if (_pointer != null) {
      _pointer = null;
      final cancel = widget.onCancel;
      if (cancel != null) {
        WidgetsBinding.instance.addPostFrameCallback((_) => cancel());
      }
    }
    super.dispose();
  }

  void _onDown(PointerDownEvent event) {
    if (!widget.enabled) return;
    if (_pointer != null) return;
    _pointer = event.pointer;
    _originY = event.position.dy;
    HapticFeedback.mediumImpact();
    widget.onStart();
  }

  void _onMove(PointerMoveEvent event) {
    if (!widget.enabled) return;
    if (_pointer != event.pointer) return;
    final upward = _originY - event.position.dy;
    widget.onMove?.call(upward > 0 ? upward : 0);
  }

  void _onUp(PointerUpEvent event) {
    if (_pointer != event.pointer) return;
    _pointer = null;
    HapticFeedback.lightImpact();
    // The button may have been disabled while the finger was down (an
    // upload is running, say). The press belongs to this button, so the
    // release has to end the talk: swallowing it would leave the page
    // talking for good.
    widget.onEnd?.call();
  }

  void _onCancel(PointerCancelEvent event) {
    if (_pointer != event.pointer) return;
    _pointer = null;
    widget.onCancel?.call();
  }

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final color = widget.cancelArmed || widget.listening
        ? scheme.error
        : scheme.onSurfaceVariant;
    return Listener(
      onPointerDown: _onDown,
      onPointerMove: _onMove,
      onPointerUp: _onUp,
      onPointerCancel: _onCancel,
      child: IconButton(
        // The button does nothing on a tap: the press is read from the
        // pointer events above. It stays tappable so the ripple shows
        // under the finger.
        onPressed: widget.enabled ? () {} : null,
        visualDensity: VisualDensity.compact,
        icon: widget.cancelArmed
            ? Icon(Icons.close, size: 20, color: color)
            : _MicLevelIcon(
                listening: widget.listening,
                level: widget.level,
                color: color,
              ),
        tooltip: widget.cancelArmed
            ? context.S.talkReleaseCancel
            : context.S.talkHoldToSpeak,
      ),
    );
  }
}

/// Mic glyph that follows an injected level, or pulses when listening
/// without PCM. [level] is nullable so widget tests never open a mic.
class _MicLevelIcon extends StatelessWidget {
  final bool listening;
  final ValueListenable<double?>? level;
  final Color color;

  const _MicLevelIcon({
    required this.listening,
    required this.level,
    required this.color,
  });

  @override
  Widget build(BuildContext context) {
    final icon = Icon(
      listening ? Icons.mic : Icons.mic_none,
      color: color,
    );
    if (!listening) return icon;
    final source = level;
    if (source == null) return _ListenPulse(color: color, child: icon);
    return ValueListenableBuilder<double?>(
      valueListenable: source,
      builder: (context, value, _) {
        if (value == null) return _ListenPulse(color: color, child: icon);
        return _LevelMic(level: value, color: color, child: icon);
      },
    );
  }
}

class _ListenPulse extends StatefulWidget {
  final Color color;
  final Widget child;

  const _ListenPulse({required this.color, required this.child});

  @override
  State<_ListenPulse> createState() => _ListenPulseState();
}

class _ListenPulseState extends State<_ListenPulse>
    with SingleTickerProviderStateMixin {
  late final AnimationController _ctrl;

  @override
  void initState() {
    super.initState();
    _ctrl = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 900),
    )..repeat(reverse: true);
  }

  @override
  void dispose() {
    _ctrl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return AnimatedBuilder(
      animation: _ctrl,
      builder: (context, child) {
        final t = Curves.easeInOut.transform(_ctrl.value);
        return SizedBox(
          key: const ValueKey('listen-pulse'),
          width: 28,
          height: 28,
          child: Stack(
            alignment: Alignment.center,
            children: [
              Container(
                width: 16 + 10 * t,
                height: 16 + 10 * t,
                decoration: BoxDecoration(
                  shape: BoxShape.circle,
                  color: widget.color.withValues(alpha: 0.18 + 0.22 * (1 - t)),
                ),
              ),
              child!,
            ],
          ),
        );
      },
      child: widget.child,
    );
  }
}

class _LevelMic extends StatelessWidget {
  final double level;
  final Color color;
  final Widget child;

  const _LevelMic({
    required this.level,
    required this.color,
    required this.child,
  });

  @override
  Widget build(BuildContext context) {
    final clamped = level.clamp(0.0, 1.0);
    return SizedBox(
      key: const ValueKey('listen-level'),
      width: 36,
      height: 28,
      child: Row(
        mainAxisAlignment: MainAxisAlignment.center,
        crossAxisAlignment: CrossAxisAlignment.end,
        children: [
          child,
          const SizedBox(width: 2),
          Container(
            key: const ValueKey('listen-level-bar'),
            width: 4,
            height: 6 + 16 * clamped,
            margin: const EdgeInsets.only(bottom: 4),
            decoration: BoxDecoration(
              color: color.withValues(alpha: 0.7),
              borderRadius: BorderRadius.circular(2),
            ),
          ),
        ],
      ),
    );
  }
}

/// Doubao-style full-width hold-to-talk bar inside [ChatComposer].
class _HoldToTalkBar extends StatefulWidget {
  const _HoldToTalkBar({
    required this.listening,
    required this.cancelArmed,
    required this.enabled,
    required this.onStart,
    required this.onMove,
    required this.onEnd,
    required this.onCancel,
  });

  final bool listening;
  final bool cancelArmed;
  final bool enabled;
  final VoidCallback onStart;
  final void Function(double upward)? onMove;
  final VoidCallback? onEnd;
  final VoidCallback? onCancel;

  @override
  State<_HoldToTalkBar> createState() => _HoldToTalkBarState();
}

class _HoldToTalkBarState extends State<_HoldToTalkBar> {
  double _originY = 0;
  int? _pointer;

  bool get _pressed => _pointer != null;

  @override
  void didUpdateWidget(covariant _HoldToTalkBar oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.cancelArmed != oldWidget.cancelArmed &&
        (widget.listening || _pressed)) {
      HapticFeedback.selectionClick();
    }
  }

  @override
  void dispose() {
    if (_pointer != null) {
      _pointer = null;
      final cancel = widget.onCancel;
      if (cancel != null) {
        WidgetsBinding.instance.addPostFrameCallback((_) => cancel());
      }
    }
    super.dispose();
  }

  void _onDown(PointerDownEvent event) {
    if (!widget.enabled || _pointer != null) return;
    setState(() {
      _pointer = event.pointer;
      _originY = event.position.dy;
    });
    HapticFeedback.mediumImpact();
    widget.onStart();
  }

  void _onMove(PointerMoveEvent event) {
    if (!widget.enabled || _pointer != event.pointer) return;
    final upward = _originY - event.position.dy;
    widget.onMove?.call(upward > 0 ? upward : 0);
  }

  void _onUp(PointerUpEvent event) {
    if (_pointer != event.pointer) return;
    setState(() => _pointer = null);
    HapticFeedback.lightImpact();
    widget.onEnd?.call();
  }

  void _onCancel(PointerCancelEvent event) {
    if (_pointer != event.pointer) return;
    setState(() => _pointer = null);
    widget.onCancel?.call();
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final active = widget.listening || _pressed;
    final label = !active
        ? (isZh ? '按住 说话' : 'Hold to talk')
        : widget.cancelArmed
            ? context.S.talkReleaseCancel
            : context.S.talkReleaseToSend;
    final fg = widget.cancelArmed
        ? scheme.error
        : active
            ? scheme.primary
            : scheme.onSurface;
    return Listener(
      key: const ValueKey('composer-hold-to-talk-bar'),
      behavior: HitTestBehavior.opaque,
      onPointerDown: _onDown,
      onPointerMove: _onMove,
      onPointerUp: _onUp,
      onPointerCancel: _onCancel,
      child: SizedBox(
        height: 46,
        child: Row(
          mainAxisAlignment: MainAxisAlignment.center,
          children: [
            Icon(
              widget.cancelArmed
                  ? Icons.close_rounded
                  : active
                      ? Icons.graphic_eq_rounded
                      : Icons.mic_none_rounded,
              size: 18,
              color: fg,
            ),
            const SizedBox(width: 6),
            Text(
              label,
              style: theme.textTheme.labelLarge?.copyWith(
                color: fg,
                fontWeight: FontWeight.w600,
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// Doubao-style floating voice capture panel shown while holding to talk
/// and while local/system transcription is finalizing after release.
///
/// Wraps [VoiceOrb] with a live recording timer badge, engine indicator, and a
/// live streaming transcript preview card so the person can verify recognition
/// before lifting their finger and see clear progress while transcribing.
class DoubaoVoicePanel extends StatelessWidget {
  const DoubaoVoicePanel({
    super.key,
    required this.level,
    required this.cancelArmed,
    this.transcript = '',
    this.elapsed = Duration.zero,
    this.recognizing = false,
    this.preparing = false,
    this.engineLabel = '',
  });

  final ValueListenable<double?>? level;
  final bool cancelArmed;
  final String transcript;
  final Duration elapsed;
  final bool recognizing;
  final bool preparing;
  final String engineLabel;

  String _formatElapsed(Duration d) {
    final mins = d.inMinutes.remainder(60).toString().padLeft(2, '0');
    final secs = d.inSeconds.remainder(60).toString().padLeft(2, '0');
    return '$mins:$secs';
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final busy = recognizing || preparing;
    final accent = (!busy && cancelArmed) ? scheme.error : scheme.primary;
    final preview = transcript.trim();

    final statusLabel = preparing
        ? (isZh ? '正在准备语音模型…' : 'Preparing voice model…')
        : recognizing
            ? (isZh ? '正在识别语音…' : 'Transcribing…')
            : cancelArmed
                ? (isZh ? '准备取消' : 'Cancel armed')
                : '${isZh ? '聆听中' : 'Listening'} · ${_formatElapsed(elapsed)}';

    final previewText = preview.isNotEmpty
        ? preview
        : preparing
            ? (isZh ? '首次加载本地模型中，请稍候…' : 'Loading local model for first use…')
            : recognizing
                ? (isZh ? '正在将语音转为文字…' : 'Converting speech to text…')
                : cancelArmed
                    ? (isZh ? '松开手指即可取消本次语音' : 'Release to discard')
                    : (isZh
                        ? '请直接说，松开自动发送…'
                        : 'Speak naturally, release to send…');

    return Container(
      key: const ValueKey('doubao-voice-panel'),
      constraints: const BoxConstraints(maxWidth: 320),
      padding: const EdgeInsets.fromLTRB(20, 16, 20, 18),
      decoration: BoxDecoration(
        color: (isDark ? scheme.surfaceContainerHigh : scheme.surface)
            .withValues(alpha: 0.96),
        borderRadius: BorderRadius.circular(28),
        border: Border.all(
          color: accent.withValues(alpha: (!busy && cancelArmed) ? 0.5 : 0.25),
          width: 1.2,
        ),
        boxShadow: [
          BoxShadow(
            color: scheme.shadow.withValues(alpha: 0.14),
            blurRadius: 28,
            offset: const Offset(0, 10),
          ),
        ],
      ),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Wrap(
            alignment: WrapAlignment.center,
            crossAxisAlignment: WrapCrossAlignment.center,
            spacing: 6,
            runSpacing: 4,
            children: [
              Container(
                padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
                decoration: BoxDecoration(
                  color: accent.withValues(alpha: 0.12),
                  borderRadius: BorderRadius.circular(AppRadius.pill),
                ),
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    if (busy)
                      SizedBox(
                        width: 11,
                        height: 11,
                        child: CircularProgressIndicator(
                          strokeWidth: 1.8,
                          color: accent,
                        ),
                      )
                    else
                      Container(
                        width: 7,
                        height: 7,
                        decoration: BoxDecoration(
                          color: accent,
                          shape: BoxShape.circle,
                        ),
                      ),
                    const SizedBox(width: 6),
                    Text(
                      statusLabel,
                      style: theme.textTheme.labelSmall?.copyWith(
                        color: accent,
                        fontWeight: FontWeight.w600,
                        fontFeatures: const [FontFeature.tabularFigures()],
                      ),
                    ),
                  ],
                ),
              ),
              if (engineLabel.isNotEmpty)
                Container(
                  key: const ValueKey('doubao-voice-engine'),
                  padding: const EdgeInsets.symmetric(
                    horizontal: 8,
                    vertical: 4,
                  ),
                  decoration: BoxDecoration(
                    color: scheme.surfaceContainerHighest.withValues(alpha: 0.7),
                    borderRadius: BorderRadius.circular(AppRadius.pill),
                  ),
                  child: Text(
                    engineLabel,
                    style: theme.textTheme.labelSmall?.copyWith(
                      color: scheme.onSurfaceVariant,
                      fontSize: 10.5,
                    ),
                  ),
                ),
            ],
          ),
          const SizedBox(height: 12),
          Container(
            width: double.infinity,
            constraints: const BoxConstraints(minHeight: 48, maxHeight: 112),
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
            decoration: BoxDecoration(
              color: scheme.surfaceContainerLow,
              borderRadius: BorderRadius.circular(16),
            ),
            child: SingleChildScrollView(
              reverse: true,
              child: Text(
                previewText,
                textAlign: TextAlign.center,
                style: theme.textTheme.bodyMedium?.copyWith(
                  color: preview.isNotEmpty
                      ? scheme.onSurface
                      : scheme.onSurfaceVariant,
                  height: 1.45,
                ),
              ),
            ),
          ),
          const SizedBox(height: 14),
          if (busy)
            SizedBox(
              key: const ValueKey('doubao-voice-recognizing'),
              height: 44,
              child: Center(
                child: SizedBox(
                  width: 24,
                  height: 24,
                  child: CircularProgressIndicator(
                    strokeWidth: 2.4,
                    color: accent,
                  ),
                ),
              ),
            )
          else ...[
            VoiceOrb(level: level, cancelArmed: cancelArmed),
            const SizedBox(height: 6),
            Text(
              cancelArmed
                  ? (isZh ? '松开手指取消发送' : 'Release to cancel')
                  : (isZh ? '上滑取消发送' : 'Slide up to cancel'),
              style: theme.textTheme.labelSmall?.copyWith(
                color: scheme.onSurfaceVariant,
              ),
            ),
          ],
        ],
      ),
    );
  }
}

/// Doubao-style active voice conversation banner pinned below the AppBar.
class VoiceCallOverlayBar extends StatelessWidget {
  const VoiceCallOverlayBar({
    super.key,
    required this.statusText,
    required this.speaking,
    required this.listening,
    this.level,
    this.onInterrupt,
    required this.onExit,
  });

  final String statusText;
  final bool speaking;
  final bool listening;
  final ValueListenable<double?>? level;
  final VoidCallback? onInterrupt;
  final VoidCallback onExit;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final accent = speaking ? scheme.tertiary : scheme.primary;

    return Container(
      key: const ValueKey('voice-call-overlay-bar'),
      margin: const EdgeInsets.fromLTRB(12, 6, 12, 4),
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
      decoration: BoxDecoration(
        color: accent.withValues(alpha: 0.10),
        borderRadius: BorderRadius.circular(18),
        border: Border.all(color: accent.withValues(alpha: 0.28)),
      ),
      child: Row(
        children: [
          _MiniVoiceBars(
            active: listening || speaking,
            level: level,
            color: accent,
          ),
          const SizedBox(width: 10),
          Expanded(
            child: Text(
              statusText,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: theme.textTheme.labelMedium?.copyWith(
                color: accent,
                fontWeight: FontWeight.w600,
              ),
            ),
          ),
          if (speaking && onInterrupt != null) ...[
            const SizedBox(width: 6),
            TextButton.icon(
              onPressed: onInterrupt,
              style: TextButton.styleFrom(
                visualDensity: VisualDensity.compact,
                padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
                minimumSize: Size.zero,
                tapTargetSize: MaterialTapTargetSize.shrinkWrap,
              ),
              icon: const Icon(Icons.pan_tool_alt_outlined, size: 14),
              label: Text(isZh ? '打断' : 'Interrupt'),
            ),
          ],
          const SizedBox(width: 4),
          TextButton(
            onPressed: onExit,
            style: TextButton.styleFrom(
              foregroundColor: scheme.error,
              visualDensity: VisualDensity.compact,
              padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
              minimumSize: Size.zero,
              tapTargetSize: MaterialTapTargetSize.shrinkWrap,
            ),
            child: Text(isZh ? '退出' : 'End'),
          ),
        ],
      ),
    );
  }
}

class _MiniVoiceBars extends StatelessWidget {
  const _MiniVoiceBars({
    required this.active,
    required this.level,
    required this.color,
  });

  final bool active;
  final ValueListenable<double?>? level;
  final Color color;

  Widget _bars(double v) {
    final clamped = active ? v.clamp(0.15, 1.0) : 0.15;
    final heights = [0.55, 1.0, 0.72, 0.9];
    return SizedBox(
      height: 18,
      child: Row(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.center,
        children: [
          for (final h in heights)
            AnimatedContainer(
              duration: const Duration(milliseconds: 90),
              width: 3,
              height: 4 + 13 * clamped * h,
              margin: const EdgeInsets.symmetric(horizontal: 1.2),
              decoration: BoxDecoration(
                color: color,
                borderRadius: BorderRadius.circular(2),
              ),
            ),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final source = level;
    if (source == null) return _bars(active ? 0.55 : 0.15);
    return ValueListenableBuilder<double?>(
      valueListenable: source,
      builder: (context, value, _) => _bars(value ?? (active ? 0.5 : 0.15)),
    );
  }
}

/// Subtle Doubao-style quick action bar under a completed assistant reply.
class ChatMessageActions extends StatefulWidget {
  const ChatMessageActions({
    super.key,
    required this.copyText,
    this.speaking = false,
    this.onToggleSpeak,
    this.extraActions = const [],
  });

  final String copyText;
  final bool speaking;
  final VoidCallback? onToggleSpeak;
  final List<Widget> extraActions;

  @override
  State<ChatMessageActions> createState() => _ChatMessageActionsState();
}

class _ChatMessageActionsState extends State<ChatMessageActions> {
  bool _copied = false;
  Timer? _resetTimer;

  @override
  void dispose() {
    _resetTimer?.cancel();
    super.dispose();
  }

  Future<void> _copy() async {
    final text = widget.copyText.trim();
    if (text.isEmpty) return;
    await Clipboard.setData(ClipboardData(text: text));
    HapticFeedback.lightImpact();
    if (!mounted) return;
    setState(() => _copied = true);
    _resetTimer?.cancel();
    _resetTimer = Timer(const Duration(seconds: 2), () {
      if (mounted) setState(() => _copied = false);
    });
  }

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final hasCopy = widget.copyText.trim().isNotEmpty;
    if (!hasCopy &&
        widget.onToggleSpeak == null &&
        widget.extraActions.isEmpty) {
      return const SizedBox.shrink();
    }
    return Padding(
      padding: const EdgeInsets.only(top: 6),
      child: Wrap(
        spacing: 2,
        runSpacing: 4,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: [
          if (hasCopy)
            _MsgActionChip(
              icon: _copied ? Icons.check_rounded : Icons.content_copy_rounded,
              label: _copied
                  ? (isZh ? '已复制' : 'Copied')
                  : (isZh ? '复制' : 'Copy'),
              color: _copied ? scheme.primary : scheme.onSurfaceVariant,
              onTap: _copy,
            ),
          if (widget.onToggleSpeak != null)
            _MsgActionChip(
              icon: widget.speaking
                  ? Icons.stop_circle_outlined
                  : Icons.volume_up_outlined,
              label: widget.speaking
                  ? (isZh ? '停止朗读' : 'Stop')
                  : (isZh ? '朗读' : 'Speak'),
              color: widget.speaking ? scheme.primary : scheme.onSurfaceVariant,
              onTap: widget.onToggleSpeak!,
            ),
          ...widget.extraActions,
        ],
      ),
    );
  }
}

class _MsgActionChip extends StatelessWidget {
  const _MsgActionChip({
    required this.icon,
    required this.label,
    required this.color,
    required this.onTap,
  });

  final IconData icon;
  final String label;
  final Color color;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return InkWell(
      onTap: onTap,
      borderRadius: BorderRadius.circular(10),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 3),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(icon, size: 14, color: color),
            const SizedBox(width: 4),
            Text(
              label,
              style: theme.textTheme.labelSmall?.copyWith(color: color),
            ),
          ],
        ),
      ),
    );
  }
}

/// Floating circular button that jumps a scrolled-up chat back to the bottom
/// (Muse-style vibrant primary circle with crisp down arrow).
class ScrollToBottomButton extends StatelessWidget {
  const ScrollToBottomButton({super.key, required this.onTap});

  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    return Material(
      color: scheme.primary,
      elevation: 4,
      shadowColor: scheme.primary.withValues(alpha: 0.35),
      shape: const CircleBorder(),
      child: InkWell(
        customBorder: const CircleBorder(),
        onTap: onTap,
        child: Tooltip(
          message: isZh ? '回到底部' : 'Scroll to bottom',
          child: Padding(
            padding: const EdgeInsets.all(9),
            child: Icon(
              Icons.arrow_downward_rounded,
              size: 20,
              color: scheme.onPrimary,
            ),
          ),
        ),
      ),
    );
  }
}

/// Muse-style stacked choice list inside an assistant reply bubble.
///
/// - Before selection (`!used`): full-width interactive cards with subtle
///   solid border and trailing outline radio indicator.
/// - After selection (`used`): stays visible in transcript; the chosen option
///   shows a crisp solid high-contrast border + filled circular checkmark, and
///   unchosen siblings render with a muted dashed border and dimmed text.
class MuseOptionList extends StatelessWidget {
  const MuseOptionList({
    super.key,
    required this.options,
    required this.used,
    required this.selectedOption,
    required this.onSelect,
  });

  final List<String> options;
  final bool used;
  final String selectedOption;
  final ValueChanged<String> onSelect;

  @override
  Widget build(BuildContext context) {
    if (options.isEmpty) return const SizedBox.shrink();
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;
    final normalizedSelected = selectedOption.trim();

    return Padding(
      padding: const EdgeInsets.only(top: 14),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          for (var i = 0; i < options.length; i++) ...[
            if (i > 0) const SizedBox(height: 10),
            _MuseOptionCard(
              option: options[i],
              used: used,
              selected:
                  used &&
                  normalizedSelected.isNotEmpty &&
                  options[i].trim() == normalizedSelected,
              isDark: isDark,
              scheme: scheme,
              onTap: used ? null : () => onSelect(options[i]),
            ),
          ],
        ],
      ),
    );
  }
}

class _MuseOptionCard extends StatelessWidget {
  const _MuseOptionCard({
    required this.option,
    required this.used,
    required this.selected,
    required this.isDark,
    required this.scheme,
    this.onTap,
  });

  final String option;
  final bool used;
  final bool selected;
  final bool isDark;
  final ColorScheme scheme;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final textTheme = Theme.of(context).textTheme;
    const radius = 14.0;

    // Archived / unchosen option after a selection has been made: dashed border.
    if (used && !selected) {
      return CustomPaint(
        painter: _DashedRRectPainter(
          color: scheme.outlineVariant.withValues(alpha: isDark ? 0.48 : 0.8),
          radius: radius,
          strokeWidth: 1.0,
          dashWidth: 5,
          dashSpace: 4,
        ),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 13),
          child: Text(
            option,
            style: textTheme.bodyMedium?.copyWith(
              color: scheme.onSurfaceVariant.withValues(
                alpha: isDark ? 0.55 : 0.6,
              ),
              fontSize: 14.5,
              height: 1.48,
            ),
          ),
        ),
      );
    }

    // Selected option (solid bright border + filled checkmark) or active option.
    final activeBorderColor = selected
        ? (isDark ? Colors.white : scheme.primary)
        : scheme.outlineVariant.withValues(alpha: isDark ? 0.65 : 0.9);
    final activeBorderWidth = selected ? 1.6 : 1.0;
    final fillColor = selected
        ? (isDark
            ? Colors.white.withValues(alpha: 0.05)
            : scheme.primary.withValues(alpha: 0.06))
        : (isDark
            ? Colors.white.withValues(alpha: 0.03)
            : scheme.surfaceContainerLow);
    final textColor = selected
        ? (isDark ? Colors.white : scheme.onSurface)
        : scheme.onSurface;
    final checkColor = isDark ? Colors.white : scheme.primary;

    return Material(
      color: fillColor,
      borderRadius: BorderRadius.circular(radius),
      child: InkWell(
        onTap: onTap,
        borderRadius: BorderRadius.circular(radius),
        child: DecoratedBox(
          decoration: BoxDecoration(
            borderRadius: BorderRadius.circular(radius),
            border: Border.all(
              color: activeBorderColor,
              width: activeBorderWidth,
            ),
          ),
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 13),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.center,
              children: [
                Expanded(
                  child: Text(
                    option,
                    style: textTheme.bodyMedium?.copyWith(
                      color: textColor,
                      fontSize: 14.5,
                      fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
                      height: 1.48,
                    ),
                  ),
                ),
                const SizedBox(width: 12),
                if (selected)
                  Icon(
                    Icons.check_circle_rounded,
                    size: 22,
                    color: checkColor,
                  )
                else
                  Icon(
                    Icons.radio_button_unchecked_rounded,
                    size: 20,
                    color: scheme.onSurfaceVariant.withValues(alpha: 0.55),
                  ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _DashedRRectPainter extends CustomPainter {
  const _DashedRRectPainter({
    required this.color,
    required this.radius,
    required this.strokeWidth,
    required this.dashWidth,
    required this.dashSpace,
  });

  final Color color;
  final double radius;
  final double strokeWidth;
  final double dashWidth;
  final double dashSpace;

  @override
  void paint(Canvas canvas, Size size) {
    final paint = Paint()
      ..color = color
      ..strokeWidth = strokeWidth
      ..style = PaintingStyle.stroke;
    final rrect = RRect.fromRectAndRadius(
      Rect.fromLTWH(
        strokeWidth / 2,
        strokeWidth / 2,
        size.width - strokeWidth,
        size.height - strokeWidth,
      ),
      Radius.circular(radius),
    );
    final path = Path()..addRRect(rrect);
    for (final metric in path.computeMetrics()) {
      var distance = 0.0;
      while (distance < metric.length) {
        final next = (distance + dashWidth).clamp(0.0, metric.length);
        canvas.drawPath(metric.extractPath(distance, next), paint);
        distance += dashWidth + dashSpace;
      }
    }
  }

  @override
  bool shouldRepaint(covariant _DashedRRectPainter oldDelegate) =>
      oldDelegate.color != color ||
      oldDelegate.radius != radius ||
      oldDelegate.strokeWidth != strokeWidth ||
      oldDelegate.dashWidth != dashWidth ||
      oldDelegate.dashSpace != dashSpace;
}
