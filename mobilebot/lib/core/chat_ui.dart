import 'dart:math' as math;

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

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
    final scheme = Theme.of(context).colorScheme;
    final isUser = role == ChatRole.user;
    final background =
        color ?? (isUser ? scheme.primary : scheme.surfaceContainerHigh);
    final foreground = isUser ? scheme.onPrimary : scheme.onSurface;
    // Assistant replies read as prose on the canvas (no card, no bubble), the
    // way a mobile AI app presents an answer; only the person's own turn gets
    // a filled bubble. A failed user bubble keeps its own tint and geometry.
    final flat = !isUser && color == null;
    final bubble = Container(
      constraints: BoxConstraints(maxWidth: maxWidth),
      margin: margin,
      padding: flat
          ? const EdgeInsets.fromLTRB(
              2,
              2,
              2,
              AppSpacing.md - 2,
            )
          : (padding ??
                const EdgeInsets.symmetric(horizontal: 14, vertical: 10)),
      decoration: BoxDecoration(
        color: flat ? null : background,
        borderRadius: BorderRadius.only(
          topLeft: Radius.circular(isUser ? 20 : 8),
          topRight: const Radius.circular(20),
          bottomLeft: Radius.circular(isUser ? 20 : 8),
          bottomRight: Radius.circular(isUser ? 6 : 8),
        ),
      ),
      child: DefaultTextStyle.merge(
        style: TextStyle(color: foreground, height: 1.45),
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

/// Unified chat composer: rounded input field with attach/mic inside and
/// supplement/stop around the filled send button. Every chat surface
/// (bot chat, assistant, remote task, room chat) renders this so the typing
/// experience is identical app-wide.
class ChatComposer extends StatelessWidget {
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

  final bool listening;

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
    this.listening = false,
    this.listenStatus,
    this.level,
    this.onSupplement,
    this.onStop,
    this.attachments = const [],
    this.busy = false,
  });

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return SafeArea(
      top: false,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(12, 6, 12, 10),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (listenStatus != null && listenStatus!.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(left: 16, right: 8, bottom: 4),
                child: Text(
                  listenStatus!,
                  key: const ValueKey('listen-status'),
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: Theme.of(context).textTheme.bodySmall?.copyWith(
                    color: scheme.primary,
                  ),
                ),
              ),
            if (attachments.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(left: 4, right: 4, bottom: 4),
                child: Wrap(
                  key: const ValueKey('composer-attachments'),
                  spacing: 6,
                  runSpacing: 4,
                  children: attachments,
                ),
              ),
            Row(
              crossAxisAlignment: CrossAxisAlignment.end,
              children: [
            Expanded(
              child: Container(
                decoration: BoxDecoration(
                  color: scheme.surfaceContainerHigh,
                  borderRadius: BorderRadius.circular(AppRadius.md + 6),
                  border: Border.all(
                    color: scheme.outlineVariant.withValues(alpha: 0.7),
                  ),
                ),
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.end,
                  children: [
                    if (onAttach != null)
                      IconButton(
                        onPressed: busy ? null : onAttach,
                        visualDensity: VisualDensity.compact,
                        icon: const Icon(Icons.attach_file),
                        tooltip: attachTooltip ?? context.S.composerAttach,
                      ),
                    Expanded(
                      child: TextField(
                        controller: controller,
                        minLines: 1,
                        maxLines: 5,
                        textInputAction: textInputAction,
                        onSubmitted: onSubmitted,
                        decoration: InputDecoration(
                          hintText: hint,
                          filled: false,
                          border: InputBorder.none,
                          enabledBorder: InputBorder.none,
                          contentPadding: const EdgeInsets.symmetric(
                            horizontal: 2,
                            vertical: 12,
                          ),
                        ),
                      ),
                    ),
                    if (onTalkStart != null)
                      _TalkMicButton(
                        listening: listening,
                        level: level,
                        cancelArmed: talkCancelArmed,
                        enabled: !busy,
                        onStart: onTalkStart!,
                        onMove: onTalkMove,
                        onEnd: onTalkEnd,
                        onCancel: onTalkCancel,
                      )
                    else if (onMic != null)
                      IconButton(
                        onPressed: busy ? null : onMic,
                        visualDensity: VisualDensity.compact,
                        icon: _MicLevelIcon(
                          listening: listening,
                          level: level,
                          color: listening
                              ? scheme.error
                              : scheme.onSurfaceVariant,
                        ),
                        tooltip: listening
                            ? context.S.composerMicStop
                            : context.S.composerMicStart,
                      ),
                  ],
                ),
              ),
            ),
            const SizedBox(width: 6),
            Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                if (onSupplement != null)
                  IconButton(
                    onPressed: onSupplement,
                    icon: const Icon(Icons.playlist_add),
                    tooltip: context.S.composerSupplement,
                  ),
                // The send button stays usable while a run executes — the
                // Hub queues the message (`queued` reply) behind the turn.
                IconButton.filled(
                  onPressed: sending && !queueWhileSending ? null : onSend,
                  icon: sending && !queueWhileSending
                      ? SizedBox(
                          width: 18,
                          height: 18,
                          child: CircularProgressIndicator(
                            strokeWidth: 2,
                            color: scheme.onPrimary,
                          ),
                        )
                      : const Icon(Icons.arrow_upward_rounded),
                  tooltip: context.S.composerSend,
                ),
                if (onStop != null)
                  IconButton(
                    onPressed: onStop,
                    icon: const Icon(Icons.stop),
                    tooltip: context.S.composerStop,
                  ),
              ],
            ),
          ],
            ),
          ],
        ),
      ),
    );
  }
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

  void _onDown(PointerDownEvent event) {
    if (!widget.enabled) return;
    if (_pointer != null) return;
    _pointer = event.pointer;
    _originY = event.position.dy;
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
