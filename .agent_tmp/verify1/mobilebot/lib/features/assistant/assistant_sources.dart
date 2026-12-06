import 'package:flutter/material.dart';

import '../../core/locale.dart';
import '../../core/theme.dart';
import '../../l10n/gen/app_localizations.dart';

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
class AssistantSources extends StatelessWidget {
  const AssistantSources({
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
    final AppLocalizations l10n = context.S;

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
    final domain = _domainOf(row.url);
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
String _domainOf(String url) {
  final trimmed = url.trim();
  if (trimmed.isEmpty) return '';
  final host = Uri.tryParse(trimmed)?.host ?? '';
  return host.isEmpty ? trimmed : host;
}
