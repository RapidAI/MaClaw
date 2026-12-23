import 'package:flutter/material.dart';

import '../../shared/theme.dart';
import 'bot.dart';

/// Status dot plus label for a bot's work state.
///
/// A running bot gets a spinner instead of a dot, because "still working" is
/// the one state where the difference between ten seconds and ten minutes
/// matters.
class BotStatusBadge extends StatelessWidget {
  final BotWorkState state;
  final bool compact;

  const BotStatusBadge({
    super.key,
    required this.state,
    this.compact = false,
  });

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final text = Theme.of(context).textTheme;
    final (Color color, String label) = switch (state) {
      BotWorkState.idle => (scheme.outline, BotWorkState.idle.label()),
      BotWorkState.running => (scheme.primary, BotWorkState.running.label()),
      BotWorkState.waitingForUser => (
          MaClawColors.success,
          BotWorkState.waitingForUser.label()
        ),
      BotWorkState.awaitingAnswer => (
          MaClawColors.success,
          BotWorkState.awaitingAnswer.label()
        ),
      BotWorkState.failed => (scheme.error, BotWorkState.failed.label()),
    };
    final icon = switch (state) {
      BotWorkState.running => SizedBox(
          width: 10,
          height: 10,
          child: CircularProgressIndicator(strokeWidth: 1.8, color: color),
        ),
      BotWorkState.waitingForUser =>
        Icon(Icons.pan_tool_alt_outlined, size: 11, color: color),
      BotWorkState.awaitingAnswer =>
        Icon(Icons.help_outline, size: 11, color: color),
      BotWorkState.failed => Icon(Icons.error_outline, size: 11, color: color),
      BotWorkState.idle => Icon(Icons.circle, size: 7, color: color),
    };
    if (compact) {
      return Tooltip(message: label, child: icon);
    }
    final isActive = state != BotWorkState.idle;
    final row = Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        icon,
        const SizedBox(width: MaClawColors.spaceXs),
        Text(
          label,
          style: text.labelSmall
              ?.copyWith(color: color, fontWeight: FontWeight.w600),
        ),
      ],
    );
    if (!isActive) return row;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
      decoration: BoxDecoration(
        color: color.withValues(alpha: 0.12),
        borderRadius: BorderRadius.circular(10),
      ),
      child: row,
    );
  }
}

/// Round avatar derived from the bot's name.
///
/// The server sends no avatar, so initials keep every client consistent. The
/// colour is picked from the name so the same bot keeps the same colour here and
/// in any other client that derives one the same way.
class BotAvatar extends StatelessWidget {
  final Bot bot;
  final double size;

  const BotAvatar({super.key, required this.bot, this.size = 36});

  static const _palette = [
    Color(0xFF2563EB),
    Color(0xFF0F766E),
    Color(0xFF7C3AED),
    Color(0xFFD97706),
    Color(0xFFDB2777),
    Color(0xFF0284C7),
  ];

  static Color colorForBot(String seed) {
    if (seed.isEmpty) return _palette.first;
    var hash = 0;
    for (final unit in seed.codeUnits) {
      hash = (hash * 31 + unit) & 0x7fffffff;
    }
    return _palette[hash % _palette.length];
  }

  @override
  Widget build(BuildContext context) {
    final background = colorForBot(bot.id.isEmpty ? bot.title : bot.id);
    return Container(
      width: size,
      height: size,
      alignment: Alignment.center,
      decoration: BoxDecoration(
        color: background,
        borderRadius: BorderRadius.circular(size * 0.32),
      ),
      child: Text(
        bot.initials,
        style: Theme.of(context).textTheme.labelLarge?.copyWith(
              color: Colors.white,
              fontWeight: FontWeight.w700,
              fontSize: size * 0.36,
            ),
      ),
    );
  }
}

/// One row in the bot rail.
class BotRailCard extends StatelessWidget {
  final Bot bot;
  final BotWorkState state;
  final bool selected;
  final String? preview;
  final VoidCallback? onTap;
  final VoidCallback? onLongPress;

  const BotRailCard({
    super.key,
    required this.bot,
    required this.state,
    required this.selected,
    this.preview,
    this.onTap,
    this.onLongPress,
  });

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final text = Theme.of(context).textTheme;
    final previewText = (preview ?? '').trim();
    final dark = Theme.of(context).brightness == Brightness.dark;
    return Padding(
      padding: const EdgeInsets.only(bottom: 6),
      child: Material(
        color: selected
            ? scheme.primaryContainer.withValues(alpha: dark ? 0.55 : 0.65)
            : (dark ? MaClawColors.darkCard : MaClawColors.lightCard),
        borderRadius: BorderRadius.circular(MaClawColors.radiusMd),
        child: InkWell(
          onTap: onTap,
          onLongPress: onLongPress,
          borderRadius: BorderRadius.circular(MaClawColors.radiusMd),
          child: DecoratedBox(
            decoration: BoxDecoration(
              borderRadius: BorderRadius.circular(MaClawColors.radiusMd),
              border: Border.all(
                color: selected
                    ? scheme.primary.withValues(alpha: 0.45)
                    : scheme.outlineVariant,
                width: 0.85,
              ),
            ),
            child: Padding(
              padding: const EdgeInsets.symmetric(
                horizontal: MaClawColors.spaceMd,
                vertical: MaClawColors.spaceMd,
              ),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  BotAvatar(bot: bot, size: 40),
                  const SizedBox(width: MaClawColors.spaceMd),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Row(
                          children: [
                            Expanded(
                              child: Text(
                                bot.title,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: text.titleSmall?.copyWith(
                                  fontWeight: FontWeight.w600,
                                  color: scheme.onSurface,
                                ),
                              ),
                            ),
                            const SizedBox(width: MaClawColors.spaceSm),
                            BotStatusBadge(state: state, compact: true),
                          ],
                        ),
                        if (previewText.isNotEmpty) ...[
                          const SizedBox(height: 2),
                          Text(
                            previewText,
                            maxLines: 2,
                            overflow: TextOverflow.ellipsis,
                            style: text.bodySmall?.copyWith(
                              color: scheme.onSurfaceVariant,
                              height: 1.3,
                            ),
                          ),
                        ],
                      ],
                    ),
                  ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}
