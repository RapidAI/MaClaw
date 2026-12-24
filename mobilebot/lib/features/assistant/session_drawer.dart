import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../core/locale.dart';
import '../../core/theme.dart';
import '../../l10n/gen/app_localizations.dart';

/// One session in the drawer.
class SessionRow {
  const SessionRow({
    required this.id,
    required this.title,
    required this.isMain,
    required this.messageCount,
    required this.activeTasks,
    this.isCurrent = false,
    this.pinned = false,
  });

  final String id;
  final String title;

  /// The main session: it can be renamed but never deleted.
  final bool isMain;

  /// How many turns the session holds.
  final int messageCount;

  /// How many background tasks are still running in it.
  final int activeTasks;

  /// The session the page is showing right now.
  final bool isCurrent;

  /// Whether the session is pinned to the top of the list.
  ///
  /// The Hub sorts the list (pinned first, then the most recently
  /// updated), so the client only has to show the pin.
  final bool pinned;
}

/// The session drawer: the list of sessions, a search field and a new
/// session button.
///
/// The layout grammar — a header, a search field, one row per session with an
/// overflow menu — is the one a chat app uses; the look is the product's own:
/// steel-blue theme colors, hairline borders, no shadows, no emoji.
///
/// The current session is marked the way this product marks a selected item:
/// a 3px left rail in the primary color plus a low-alpha primary wash — not a
/// saturated filled pill.
class SessionDrawer extends StatelessWidget {
  const SessionDrawer({
    super.key,
    required this.sessions,
    required this.currentId,
    required this.onSelect,
    required this.onCreate,
    this.onRename,
    this.onDelete,
    this.onPin,
  });

  /// All sessions, already ordered by the caller (pinned first, then most
  /// recently updated).
  final List<SessionRow> sessions;

  /// The id of the session the page is showing.
  final String currentId;

  /// Called with the session id when a row is tapped.
  final void Function(String id) onSelect;

  /// Called when the new-session button is tapped.
  final void Function() onCreate;

  /// Called with (id, title) when a rename is confirmed. Null disables it.
  final void Function(String id, String title)? onRename;

  /// Called with the id when a delete is confirmed. Null disables it.
  final void Function(String id)? onDelete;

  /// Called with (id, pinned) when the pin is toggled. Null disables it.
  final void Function(String id, bool pinned)? onPin;

  @override
  Widget build(BuildContext context) {
    // The query needs state, so the body lives in a private StatefulWidget:
    // this wrapper stays stateless, but the search text survives a rebuild
    // of the parent.
    return _SessionDrawerBody(
      sessions: sessions,
      currentId: currentId,
      onSelect: onSelect,
      onCreate: onCreate,
      onRename: onRename,
      onDelete: onDelete,
      onPin: onPin,
    );
  }
}

/// The drawer body — it owns the search text.
class _SessionDrawerBody extends StatefulWidget {
  const _SessionDrawerBody({
    required this.sessions,
    required this.currentId,
    required this.onSelect,
    required this.onCreate,
    this.onRename,
    this.onDelete,
    this.onPin,
  });

  final List<SessionRow> sessions;
  final String currentId;
  final void Function(String id) onSelect;
  final void Function() onCreate;
  final void Function(String id, String title)? onRename;
  final void Function(String id)? onDelete;
  final void Function(String id, bool pinned)? onPin;

  @override
  State<_SessionDrawerBody> createState() => _SessionDrawerBodyState();
}

class _SessionDrawerBodyState extends State<_SessionDrawerBody> {
  final TextEditingController _searchCtrl = TextEditingController();

  @override
  void dispose() {
    _searchCtrl.dispose();
    super.dispose();
  }

  /// The sessions the query keeps. An empty query keeps them all; a
  /// non-empty one keeps the titles that contain it, case folded.
  List<SessionRow> get _visible {
    final query = _searchCtrl.text.trim().toLowerCase();
    if (query.isEmpty) return widget.sessions;
    return [
      for (final row in widget.sessions)
        if (row.title.toLowerCase().contains(query)) row,
    ];
  }

  /// A row is the current one when the caller flagged it or when its id is
  /// the one the page shows. The two agree in the app; the drawer honours
  /// either, so the screen can pass whichever it has at hand.
  bool _isCurrent(SessionRow row) =>
      row.isCurrent || row.id == widget.currentId;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final AppLocalizations l10n = context.S;
    final rows = _visible;

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(
            AppSpacing.lg,
            AppSpacing.md,
            AppSpacing.sm,
            AppSpacing.sm,
          ),
          child: Row(
            children: [
              Expanded(
                child: Text(
                  l10n.asstSessions,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.titleSmall,
                ),
              ),
              IconButton(
                key: const ValueKey('session-create'),
                icon: const Icon(Icons.add, size: 20),
                tooltip: l10n.asstSessionNew,
                onPressed: widget.onCreate,
              ),
            ],
          ),
        ),
        Padding(
          padding: const EdgeInsets.fromLTRB(
            AppSpacing.lg,
            0,
            AppSpacing.lg,
            AppSpacing.sm,
          ),
          child: TextField(
            key: const ValueKey('session-search'),
            controller: _searchCtrl,
            onChanged: (_) => setState(() {}),
            style: theme.textTheme.bodySmall,
            decoration: InputDecoration(
              hintText: l10n.asstSessionSearch,
              hintStyle: theme.textTheme.bodySmall,
              prefixIcon: const Icon(Icons.search, size: 18),
              prefixIconConstraints: const BoxConstraints(
                minWidth: AppSpacing.xxl + AppSpacing.md,
                minHeight: AppSpacing.xxl + AppSpacing.md,
              ),
              isDense: true,
              contentPadding: const EdgeInsets.symmetric(
                horizontal: AppSpacing.md,
                vertical: AppSpacing.sm,
              ),
            ),
          ),
        ),
        Expanded(
          child: ListView.separated(
            padding: const EdgeInsets.fromLTRB(
              AppSpacing.sm,
              0,
              AppSpacing.sm,
              AppSpacing.lg,
            ),
            itemCount: rows.length,
            separatorBuilder: (_, _) => const Divider(height: 1, thickness: 1),
            itemBuilder: (context, index) {
              final row = rows[index];
              return _SessionRowView(
                row: row,
                isCurrent: _isCurrent(row),
                onSelect: widget.onSelect,
                onRename: widget.onRename,
                onDelete: widget.onDelete,
                onPin: widget.onPin,
              );
            },
          ),
        ),
      ],
    );
  }
}

/// One session row: the title, a quiet meta line and the overflow menu.
class _SessionRowView extends StatelessWidget {
  const _SessionRowView({
    required this.row,
    required this.isCurrent,
    required this.onSelect,
    this.onRename,
    this.onDelete,
    this.onPin,
  });

  final SessionRow row;
  final bool isCurrent;
  final void Function(String id) onSelect;
  final void Function(String id, String title)? onRename;
  final void Function(String id)? onDelete;
  final void Function(String id, bool pinned)? onPin;

  /// The menu values.
  static const String _renameValue = 'rename';
  static const String _deleteValue = 'delete';
  static const String _pinValue = 'pin';

  /// The 3px rail that marks the current session — the width the workbench
  /// mockup uses for a selected row.
  static const double _railWidth = 3;

  /// Opens the rename prompt and reports the new name.
  Future<void> _promptRename(BuildContext context) async {
    final onRename = this.onRename;
    if (onRename == null) return;
    final title = await showDialog<String>(
      context: context,
      builder: (dialogContext) =>
          _RenameSessionDialog(initialTitle: row.title),
    );
    final trimmed = title?.trim() ?? '';
    if (trimmed.isEmpty) return;
    onRename(row.id, trimmed);
  }

  /// Asks before deleting — a session can carry work, so it never goes on a
  /// single tap.
  Future<void> _promptDelete(BuildContext context) async {
    final onDelete = this.onDelete;
    if (onDelete == null) return;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (dialogContext) => const _DeleteSessionDialog(),
    );
    if (confirmed != true) return;
    onDelete(row.id);
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final AppLocalizations l10n = context.S;

    // The main session is the account's anchor: it can be renamed, never
    // deleted.
    final canRename = onRename != null;
    final canDelete = onDelete != null && !row.isMain;
    // The main session can be pinned too: the Hub allows it.
    final canPin = onPin != null;

    return Semantics(
      container: true,
      selected: isCurrent,
      child: Material(
        key: ValueKey('session-row-${row.id}'),
        // The selected row gets a low-alpha wash — never a saturated fill.
        color: isCurrent
            ? scheme.primary.withValues(alpha: 0.08)
            : Colors.transparent,
        borderRadius: BorderRadius.circular(AppRadius.sm),
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          onTap: () => onSelect(row.id),
          child: Stack(
            children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(
                  AppSpacing.md + _railWidth,
                  AppSpacing.sm,
                  AppSpacing.xs,
                  AppSpacing.sm,
                ),
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Expanded(child: _content(context)),
                    if (canRename || canDelete || canPin)
                      PopupMenuButton<String>(
                        key: ValueKey('session-menu-${row.id}'),
                        icon: const Icon(Icons.more_vert, size: 18),
                        iconSize: 18,
                        iconColor: scheme.onSurfaceVariant,
                        position: PopupMenuPosition.under,
                        shape: RoundedRectangleBorder(
                          borderRadius: BorderRadius.circular(AppRadius.md),
                          side: BorderSide(
                            color: scheme.outlineVariant.withValues(
                              alpha: 0.7,
                            ),
                          ),
                        ),
                        clipBehavior: Clip.antiAlias,
                        onSelected: (value) {
                          if (value == _renameValue) {
                            _promptRename(context);
                          } else if (value == _deleteValue) {
                            _promptDelete(context);
                          } else if (value == _pinValue) {
                            onPin?.call(row.id, !row.pinned);
                          }
                        },
                        itemBuilder: (context) => [
                          if (canRename)
                            PopupMenuItem<String>(
                              value: _renameValue,
                              child: Text(
                                l10n.asstSessionRename,
                                key: const ValueKey('session-menu-rename'),
                              ),
                            ),
                          if (canDelete)
                            PopupMenuItem<String>(
                              value: _deleteValue,
                              child: Text(
                                l10n.asstSessionDelete,
                                key: const ValueKey('session-menu-delete'),
                              ),
                            ),
                          if (canPin)
                            PopupMenuItem<String>(
                              value: _pinValue,
                              child: Text(
                                row.pinned
                                    ? l10n.asstSessionUnpin
                                    : l10n.asstSessionPin,
                                key: const ValueKey('session-menu-pin'),
                              ),
                            ),
                        ],
                      ),
                  ],
                ),
              ),
              // The left rail: how this product marks a selected item. It
              // always takes its slot, so switching sessions never shifts
              // the titles.
              Positioned(
                left: 0,
                top: 0,
                bottom: 0,
                width: _railWidth,
                child: ColoredBox(
                  key: ValueKey('session-rail-${row.id}'),
                  color: isCurrent ? scheme.primary : Colors.transparent,
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  /// The title, the main marker and the quiet meta line.
  Widget _content(BuildContext context) {
    final theme = Theme.of(context);
    final AppLocalizations l10n = context.S;

    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        Row(
          children: [
            // A pinned session says so without a badge that shouts: a small
            // mark in front of the title.
            if (row.pinned) ...[
              Icon(
                Icons.push_pin,
                key: ValueKey('session-pin-${row.id}'),
                size: 13,
                color: theme.colorScheme.onSurfaceVariant,
                semanticLabel: l10n.asstSessionPinned,
              ),
              const SizedBox(width: AppSpacing.xs),
            ],
            Expanded(
              child: Text(
                row.title,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: theme.textTheme.titleSmall,
              ),
            ),
            if (row.isMain) ...[
              const SizedBox(width: AppSpacing.sm),
              // A quiet label next to the title, not a badge that shouts.
              Text(l10n.asstSessionMain, style: theme.textTheme.labelSmall),
            ],
          ],
        ),
        const SizedBox(height: AppSpacing.xs),
        Row(
          children: [
            Flexible(
              child: Text(
                l10n.asstSessionMessages(row.messageCount),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: theme.textTheme.bodySmall,
              ),
            ),
            if (row.activeTasks > 0) ...[
              const SizedBox(width: AppSpacing.sm),
              Flexible(
                child: Text(
                  l10n.asstSessionBusy(row.activeTasks),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.bodySmall,
                ),
              ),
            ],
          ],
        ),
      ],
    );
  }
}

/// The rename prompt — a small dialog with the current name prefilled.
class _RenameSessionDialog extends StatefulWidget {
  const _RenameSessionDialog({required this.initialTitle});

  final String initialTitle;

  @override
  State<_RenameSessionDialog> createState() => _RenameSessionDialogState();
}

class _RenameSessionDialogState extends State<_RenameSessionDialog> {
  late final TextEditingController _controller =
      TextEditingController(text: widget.initialTitle);

  /// The confirm button stays disabled while the name is empty.
  bool _canConfirm = false;

  @override
  void initState() {
    super.initState();
    _canConfirm = widget.initialTitle.trim().isNotEmpty;
    _controller.addListener(_onChanged);
  }

  void _onChanged() {
    final can = _controller.text.trim().isNotEmpty;
    if (can == _canConfirm) return;
    setState(() => _canConfirm = can);
  }

  @override
  void dispose() {
    _controller.removeListener(_onChanged);
    _controller.dispose();
    super.dispose();
  }

  void _confirm() {
    final title = _controller.text.trim();
    if (title.isEmpty) return;
    Navigator.of(context).pop(title);
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final AppLocalizations l10n = context.S;

    return AlertDialog(
      title: Text(l10n.asstSessionRename),
      content: TextField(
        key: const ValueKey('session-rename-field'),
        controller: _controller,
        autofocus: true,
        style: theme.textTheme.bodyMedium,
        decoration: InputDecoration(hintText: l10n.asstSessionNameHint),
        onSubmitted: (_) => _confirm(),
      ),
      actions: [
        TextButton(
          key: const ValueKey('session-rename-cancel'),
          onPressed: () => Navigator.of(context).pop(),
          child: Text(l10n.cancel),
        ),
        FilledButton(
          key: const ValueKey('session-rename-confirm'),
          onPressed: _canConfirm ? _confirm : null,
          child: Text(l10n.save),
        ),
      ],
    );
  }
}

/// The delete confirmation — nothing is removed on a single tap.
class _DeleteSessionDialog extends StatelessWidget {
  const _DeleteSessionDialog();

  @override
  Widget build(BuildContext context) {
    final AppLocalizations l10n = context.S;

    return AlertDialog(
      title: Text(l10n.asstSessionDelete),
      content: Text(l10n.asstSessionDeleteConfirm),
      actions: [
        TextButton(
          key: const ValueKey('session-delete-cancel'),
          onPressed: () => Navigator.of(context).pop(false),
          child: Text(l10n.cancel),
        ),
        FilledButton(
          key: const ValueKey('session-delete-confirm'),
          style: FilledButton.styleFrom(
            backgroundColor: Theme.of(context).colorScheme.error,
            foregroundColor: Theme.of(context).colorScheme.onError,
          ),
          onPressed: () {
            HapticFeedback.mediumImpact();
            Navigator.of(context).pop(true);
          },
          child: Text(l10n.asstSessionDelete),
        ),
      ],
    );
  }
}
