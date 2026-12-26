import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import 'bot_models.dart';
import 'bots_controller.dart';
import '../../core/locale.dart';
import '../../core/theme.dart';
import '../../core/ui_kit.dart';
import 'widgets.dart';

/// Bot 设置 — 对应桌面 GUI 的 BotEditDialog / BotStyleDialog /
/// BotComputerSettingsDialog：改名、外观预览、电脑模式、人格与记忆、定时任务、删除。
class BotSettingsScreen extends ConsumerStatefulWidget {
  final Bot bot;

  const BotSettingsScreen({super.key, required this.bot});

  @override
  ConsumerState<BotSettingsScreen> createState() => _BotSettingsScreenState();
}

class _BotSettingsScreenState extends ConsumerState<BotSettingsScreen> {
  late final TextEditingController _nameCtrl;
  late final TextEditingController _descCtrl;
  late final String _initialMode;
  late final String _initialColor;
  late final String _initialShape;
  late String _desktopMode;
  late String _color;
  late String _shape;
  late bool _primary;
  bool _saving = false;
  bool _dirty = false;
  String _lastInitials = '';
  bool _loadingSchedules = true;
  List<BotSchedule> _schedules = const [];
  String _scheduleNote = '';

  @override
  void initState() {
    super.initState();
    _nameCtrl = TextEditingController(text: widget.bot.name);
    _descCtrl = TextEditingController(text: widget.bot.description);
    _initialMode = switch (widget.bot.desktopMode) {
      'isolated' => 'isolated',
      'none' => 'none',
      _ => 'shared',
    };
    _initialColor = botColors.contains(widget.bot.color.toLowerCase())
        ? widget.bot.color.toLowerCase()
        : botColors.first;
    _initialShape = botShapes.contains(widget.bot.shape)
        ? widget.bot.shape
        : 'blob';
    _desktopMode = _initialMode;
    _color = _initialColor;
    _shape = _initialShape;
    _primary = widget.bot.primary;
    _lastInitials = widget.bot.initials;
    _nameCtrl.addListener(_onDraftChanged);
    _descCtrl.addListener(_onDraftChanged);
    _loadSchedules();
  }

  @override
  void dispose() {
    _nameCtrl.removeListener(_onDraftChanged);
    _descCtrl.removeListener(_onDraftChanged);
    _nameCtrl.dispose();
    _descCtrl.dispose();
    super.dispose();
  }

  bool _computeDirty() {
    return _nameCtrl.text.trim() != widget.bot.name.trim() ||
        _descCtrl.text.trim() != widget.bot.description.trim() ||
        _desktopMode != _initialMode ||
        _color != _initialColor ||
        _shape != _initialShape;
  }

  void _onDraftChanged() {
    final nextDirty = _computeDirty();
    final nextInitials = _previewBot().initials;
    if (nextDirty != _dirty || nextInitials != _lastInitials) {
      setState(() {
        _dirty = nextDirty;
        _lastInitials = nextInitials;
      });
    }
  }

  void _syncDirty() {
    final nextDirty = _computeDirty();
    if (nextDirty != _dirty) {
      _dirty = nextDirty;
    }
  }

  Bot _previewBot() {
    final draftName = _nameCtrl.text.trim();
    return Bot(
      id: widget.bot.id,
      name: draftName.isEmpty ? widget.bot.name : draftName,
      description: _descCtrl.text.trim(),
      color: _color,
      shape: _shape,
      desktopMode: _desktopMode,
      primary: _primary,
    );
  }

  Future<void> _loadSchedules() async {
    final api = ref.read(botApiProvider);
    if (api == null) {
      if (mounted) setState(() => _loadingSchedules = false);
      return;
    }
    try {
      final items = await api.schedules(widget.bot.id);
      if (mounted) {
        setState(() {
          _schedules = items;
          _scheduleNote = '';
          _loadingSchedules = false;
        });
      }
    } on Object catch (error) {
      if (mounted) {
        setState(() {
          _scheduleNote = failureMessage(error);
          _loadingSchedules = false;
        });
      }
    }
  }

  Future<void> _deleteSchedule(BotSchedule item) async {
    final api = ref.read(botApiProvider);
    if (api == null) return;
    final name = item.name.isEmpty ? item.action : item.name;
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(context.S.stDeleteScheduleTitle),
        content: Text(context.S.stDeleteScheduleBody(name)),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: Text(context.S.cancel),
          ),
          FilledButton(
            style: FilledButton.styleFrom(
              backgroundColor: Theme.of(context).colorScheme.error,
              foregroundColor: Theme.of(context).colorScheme.onError,
            ),
            onPressed: () {
              HapticFeedback.mediumImpact();
              Navigator.pop(context, true);
            },
            child: Text(context.S.delete),
          ),
        ],
      ),
    );
    if (ok != true) return;
    try {
      await api.deleteSchedule(widget.bot.id, item.id);
      await _loadSchedules();
    } on Object catch (error) {
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(failureMessage(error))));
      }
    }
  }

  /// A none bot cannot take a computer once the grant is already used up,
  /// nor when the account has no assigned cloud computer (a LAN pin would
  /// only help at creation time, not for an existing node-less bot).
  bool _computerChoiceEnabled(String mode) {
    if (mode == 'none') return true;
    if (widget.bot.desktopMode == 'none') {
      final quota = ref.read(botsProvider).quota;
      if (quota.exhausted || quota.cloudMissing) return false;
    }
    return true;
  }

  Future<void> _save() async {
    final api = ref.read(botApiProvider);
    if (api == null) return;
    final name = _nameCtrl.text.trim();
    if (name.isEmpty) {
      ScaffoldMessenger.of(
        context,
      ).showSnackBar(SnackBar(content: Text(context.S.stNameEmpty)));
      return;
    }
    if (botNameTaken(
      name,
      ref.read(botsProvider).bots,
      exceptId: widget.bot.id,
    )) {
      ScaffoldMessenger.of(
        context,
      ).showSnackBar(SnackBar(content: Text(context.S.stNameTaken)));
      return;
    }
    setState(() => _saving = true);
    try {
      await api.updateBot(
        widget.bot.id,
        name: name,
        description: _descCtrl.text.trim(),
      );
      // Mode and appearance are independent endpoints — send them together.
      // The server stores "shared" as empty (omitempty), so normalize before
      // comparing or every save re-PUTs the mode for shared bots.
      final currentMode = widget.bot.desktopMode.isEmpty
          ? 'shared'
          : widget.bot.desktopMode;
      final currentColor = widget.bot.color.toLowerCase();
      await Future.wait([
        if (_desktopMode != currentMode)
          api.setDesktopMode(widget.bot.id, _desktopMode),
        if (_color != currentColor || _shape != widget.bot.shape)
          api.setAppearance(widget.bot.id, color: _color, shape: _shape),
      ]);
      await ref.read(botsProvider.notifier).refresh();
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(context.S.stSaved)));
        context.pop();
      }
    } on Object catch (error) {
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(failureMessage(error))));
        setState(() => _saving = false);
      }
    }
  }

  Future<void> _makePrimary() async {
    final api = ref.read(botApiProvider);
    if (api == null) return;
    setState(() => _saving = true);
    try {
      await api.setPrimary(widget.bot.id);
      await ref.read(botsProvider.notifier).refresh();
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(context.S.stSetPrimaryDone)));
        // widget.bot is the pre-refresh copy — track the flag locally so the
        // subtitle/check icon update without re-entering the screen.
        setState(() {
          _primary = true;
          _saving = false;
        });
      }
    } on Object catch (error) {
      if (mounted) {
        setState(() => _saving = false);
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(failureMessage(error))));
      }
    }
  }

  /// Durable preferences the bot honours across tasks. Hub stores them as
  /// memory entries (append-only, no read endpoint), so the UI offers
  /// "记录一条偏好" and "撤回全部".
  Future<void> _preferenceSheet() async {
    final api = ref.read(botApiProvider);
    if (api == null) return;
    final ctrl = TextEditingController();
    String sheetError = '';
    bool submitting = false;
    try {
      await showModalBottomSheet<void>(
        context: context,
        isScrollControlled: true,
        showDragHandle: true,
        builder: (sheetContext) => StatefulBuilder(
          builder: (sheetContext, setSheetState) => Padding(
            padding: EdgeInsets.fromLTRB(
              AppSpacing.lg,
              0,
              AppSpacing.lg,
              AppSpacing.xl + MediaQuery.viewInsetsOf(sheetContext).bottom,
            ),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  sheetContext.S.stLongTermPrefs,
                  style: Theme.of(sheetContext).textTheme.titleMedium,
                ),
                const SizedBox(height: AppSpacing.xs),
                Text(
                  sheetContext.S.stPrefsHint,
                  style: Theme.of(sheetContext).textTheme.bodySmall,
                ),
                const SizedBox(height: AppSpacing.md),
                TextField(
                  controller: ctrl,
                  minLines: 2,
                  maxLines: 4,
                  enabled: !submitting,
                  decoration: InputDecoration(
                    hintText: sheetContext.S.stPrefsFieldHint,
                    isDense: true,
                    errorText: sheetError.isEmpty ? null : sheetError,
                  ),
                ),
                const SizedBox(height: AppSpacing.md),
                Row(
                  children: [
                    TextButton.icon(
                      style: TextButton.styleFrom(
                        foregroundColor: Theme.of(sheetContext).colorScheme.error,
                        padding: const EdgeInsets.symmetric(horizontal: 10),
                        visualDensity: VisualDensity.compact,
                      ),
                      onPressed: submitting
                          ? null
                          : () async {
                              final S = sheetContext.S;
                              final navigator = Navigator.of(sheetContext);
                              // Irreversible — wipe every recorded preference.
                              final confirmed = await showDialog<bool>(
                                context: sheetContext,
                                builder: (context) => AlertDialog(
                                  title: Text(context.S.stWithdrawPrefsTitle),
                                  content: Text(context.S.stWithdrawPrefsBody),
                                  actions: [
                                    TextButton(
                                      onPressed: () =>
                                          Navigator.of(context).pop(false),
                                      child: Text(context.S.cancel),
                                    ),
                                    FilledButton(
                                      style: FilledButton.styleFrom(
                                        backgroundColor: Theme.of(
                                          context,
                                        ).colorScheme.error,
                                        foregroundColor: Theme.of(
                                          context,
                                        ).colorScheme.onError,
                                      ),
                                      onPressed: () {
                                        HapticFeedback.mediumImpact();
                                        Navigator.of(context).pop(true);
                                      },
                                      child: Text(context.S.stWithdraw),
                                    ),
                                  ],
                                ),
                              );
                              if (confirmed != true || !sheetContext.mounted) {
                                return;
                              }
                              setSheetState(() {
                                submitting = true;
                                sheetError = '';
                              });
                              try {
                                await api.withdrawPreference(widget.bot.id);
                                navigator.pop();
                                if (mounted) {
                                  ScaffoldMessenger.of(context).showSnackBar(
                                    SnackBar(content: Text(S.stWithdrawDone)),
                                  );
                                }
                              } on Object catch (error) {
                                if (sheetContext.mounted) {
                                  setSheetState(() {
                                    submitting = false;
                                    sheetError = failureMessage(error);
                                  });
                                }
                              }
                            },
                      icon: const Icon(Icons.delete_outline, size: 17),
                      label: Text(sheetContext.S.stWithdrawAll),
                    ),
                    const Spacer(),
                    ValueListenableBuilder<TextEditingValue>(
                      valueListenable: ctrl,
                      builder: (context, value, _) {
                        final canSubmit =
                            !submitting && value.text.trim().isNotEmpty;
                        return FilledButton(
                          style: FilledButton.styleFrom(
                            minimumSize: const Size(84, 40),
                            padding: const EdgeInsets.symmetric(
                              horizontal: AppSpacing.lg,
                            ),
                          ),
                          onPressed: canSubmit
                              ? () async {
                                  final text = ctrl.text.trim();
                                  final navigator = Navigator.of(sheetContext);
                                  final S = sheetContext.S;
                                  setSheetState(() {
                                    submitting = true;
                                    sheetError = '';
                                  });
                                  try {
                                    await api.savePreference(
                                      widget.bot.id,
                                      text,
                                    );
                                    navigator.pop();
                                    if (mounted) {
                                      ScaffoldMessenger.of(
                                        this.context,
                                      ).showSnackBar(
                                        SnackBar(
                                          content: Text(S.stPrefRecorded),
                                        ),
                                      );
                                    }
                                  } on Object catch (error) {
                                    if (sheetContext.mounted) {
                                      setSheetState(() {
                                        submitting = false;
                                        sheetError = failureMessage(error);
                                      });
                                    }
                                  }
                                }
                              : null,
                          child: submitting
                              ? const SizedBox(
                                  width: 16,
                                  height: 16,
                                  child: CircularProgressIndicator(
                                    strokeWidth: 2,
                                  ),
                                )
                              : Text(sheetContext.S.stRecord),
                        );
                      },
                    ),
                  ],
                ),
              ],
            ),
          ),
        ),
      );
    } finally {
      ctrl.dispose();
    }
  }

  Future<void> _delete() async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(context.S.stDeleteBotTitle),
        content: Text(context.S.stDeleteBotBody(widget.bot.title)),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(context).pop(false),
            child: Text(context.S.cancel),
          ),
          FilledButton(
            style: FilledButton.styleFrom(
              backgroundColor: Theme.of(context).colorScheme.error,
              foregroundColor: Theme.of(context).colorScheme.onError,
            ),
            onPressed: () {
              HapticFeedback.mediumImpact();
              Navigator.of(context).pop(true);
            },
            child: Text(context.S.delete),
          ),
        ],
      ),
    );
    if (confirmed != true || !mounted) return;
    try {
      await ref.read(botsProvider.notifier).remove(widget.bot);
      if (mounted) context.go('/');
    } on Object catch (error) {
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(failureMessage(error))));
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final quotaLabel = ref.watch(botsProvider).quota.label(context.S);

    return Scaffold(
      appBar: AppBar(
        title: Text(context.S.stScreenTitle),
        titleSpacing: 4,
        actions: [
          Padding(
            padding: const EdgeInsets.only(right: AppSpacing.md),
            child: _CompactSaveButton(
              saving: _saving,
              dirty: _dirty,
              onPressed: _saving
                  ? null
                  : () {
                      HapticFeedback.lightImpact();
                      _save();
                    },
            ),
          ),
        ],
      ),
      body: ListView(
        keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
        padding: const EdgeInsets.fromLTRB(
          AppSpacing.md,
          AppSpacing.sm,
          AppSpacing.md,
          AppSpacing.xxl + 16,
        ),
        children: [
          // ── Identity: live avatar preview + name + description ─────────
          _SettingsCard(
            child: Padding(
              padding: const EdgeInsets.all(AppSpacing.md),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    crossAxisAlignment: CrossAxisAlignment.center,
                    children: [
                      SizedBox(
                        width: 60,
                        height: 48,
                        child: Center(
                          child: BotAvatar(bot: _previewBot(), radius: 24),
                        ),
                      ),
                      const SizedBox(width: AppSpacing.md),
                      Expanded(
                        child: TextField(
                          controller: _nameCtrl,
                          textInputAction: TextInputAction.next,
                          style: theme.textTheme.bodyMedium?.copyWith(
                            fontWeight: FontWeight.w600,
                          ),
                          decoration: InputDecoration(
                            labelText: context.S.stNameLabel,
                            isDense: true,
                            contentPadding: const EdgeInsets.symmetric(
                              horizontal: AppSpacing.md,
                              vertical: 11,
                            ),
                          ),
                        ),
                      ),
                    ],
                  ),
                  const SizedBox(height: AppSpacing.sm + 2),
                  TextField(
                    controller: _descCtrl,
                    minLines: 2,
                    maxLines: 3,
                    style: theme.textTheme.bodyMedium,
                    decoration: InputDecoration(
                      labelText: context.S.stDescLabel,
                      alignLabelWithHint: true,
                      isDense: true,
                      contentPadding: const EdgeInsets.symmetric(
                        horizontal: AppSpacing.md,
                        vertical: 10,
                      ),
                    ),
                  ),
                ],
              ),
            ),
          ),

          // ── Appearance: compact color dots + shape chips ───────────────
          _CompactSectionLabel(title: context.S.stAppearance),
          _SettingsCard(
            child: Padding(
              padding: const EdgeInsets.fromLTRB(
                AppSpacing.md,
                AppSpacing.md,
                AppSpacing.md,
                AppSpacing.sm + 2,
              ),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  SingleChildScrollView(
                    scrollDirection: Axis.horizontal,
                    child: Row(
                      children: [
                        for (var i = 0; i < botColors.length; i++) ...[
                          if (i > 0) const SizedBox(width: AppSpacing.xs),
                          _ColorSwatchDot(
                            hex: botColors[i],
                            selected: _color == botColors[i],
                            onTap: () {
                              HapticFeedback.selectionClick();
                              setState(() {
                                _color = botColors[i];
                                _syncDirty();
                              });
                            },
                          ),
                        ],
                      ],
                    ),
                  ),
                  const SizedBox(height: AppSpacing.sm + 2),
                  Wrap(
                    spacing: AppSpacing.xs + 2,
                    runSpacing: AppSpacing.xs + 2,
                    children: [
                      for (final shape in botShapes)
                        ChoiceChip(
                          label: Text(botShapeLabel(shape, context.S)),
                          selected: _shape == shape,
                          showCheckmark: false,
                          visualDensity: const VisualDensity(
                            horizontal: -2,
                            vertical: -3,
                          ),
                          materialTapTargetSize:
                              MaterialTapTargetSize.shrinkWrap,
                          labelStyle: TextStyle(
                            fontSize: 12,
                            fontWeight: _shape == shape
                                ? FontWeight.w600
                                : FontWeight.w500,
                            color: _shape == shape
                                ? scheme.primary
                                : scheme.onSurfaceVariant,
                          ),
                          selectedColor: scheme.primary.withValues(alpha: 0.12),
                          side: BorderSide(
                            color: _shape == shape
                                ? scheme.primary.withValues(alpha: 0.45)
                                : scheme.outlineVariant.withValues(alpha: 0.6),
                          ),
                          padding: const EdgeInsets.symmetric(horizontal: 6),
                          onSelected: (_) {
                            HapticFeedback.selectionClick();
                            setState(() {
                              _shape = shape;
                              _syncDirty();
                            });
                          },
                        ),
                    ],
                  ),
                ],
              ),
            ),
          ),

          // ── Computer Mode ──────────────────────────────────────────────
          _CompactSectionLabel(
            title: context.S.stComputerSection,
            trailing: quotaLabel.isEmpty
                ? null
                : Text(
                    quotaLabel,
                    style: theme.textTheme.labelMedium?.copyWith(
                      color: scheme.onSurfaceVariant,
                    ),
                  ),
          ),
          _SettingsCard(
            child: Padding(
              padding: const EdgeInsets.all(AppSpacing.md),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  SizedBox(
                    width: double.infinity,
                    child: SegmentedButton<String>(
                      style: ButtonStyle(
                        visualDensity: const VisualDensity(
                          horizontal: -1,
                          vertical: -2,
                        ),
                        tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                        shape: WidgetStatePropertyAll(
                          RoundedRectangleBorder(
                            borderRadius: BorderRadius.circular(AppRadius.sm),
                          ),
                        ),
                        textStyle: const WidgetStatePropertyAll(
                          TextStyle(
                            fontSize: 13,
                            fontWeight: FontWeight.w600,
                            fontFamily: appFontFamily,
                          ),
                        ),
                      ),
                      segments: [
                        ButtonSegment(
                          value: 'shared',
                          label: Text(
                            context.S.stModeShared,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          icon: const Icon(Icons.computer, size: 17),
                          enabled: _computerChoiceEnabled('shared'),
                        ),
                        ButtonSegment(
                          value: 'isolated',
                          label: Text(
                            context.S.stModeIsolated,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          icon: const Icon(Icons.desktop_windows, size: 17),
                          enabled: _computerChoiceEnabled('isolated'),
                        ),
                        ButtonSegment(
                          value: 'none',
                          label: Text(
                            context.S.stModeNone,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          icon: const Icon(
                            Icons.desktop_access_disabled_outlined,
                            size: 17,
                          ),
                        ),
                      ],
                      selected: {_desktopMode},
                      onSelectionChanged: (v) {
                        final next = v.first;
                        if (!_computerChoiceEnabled(next)) return;
                        HapticFeedback.selectionClick();
                        setState(() {
                          _desktopMode = next;
                          _syncDirty();
                        });
                      },
                    ),
                  ),
                  const SizedBox(height: AppSpacing.sm),
                  Text(
                    switch (_desktopMode) {
                      'none' => context.S.stModeNoneHint,
                      'isolated' => context.S.stModeIsolatedHint,
                      _ => context.S.stModeSharedHint,
                    },
                    style: theme.textTheme.bodySmall?.copyWith(
                      color: scheme.onSurfaceVariant,
                    ),
                  ),
                ],
              ),
            ),
          ),

          // ── Capabilities & Role (unified compact action list) ──────────
          _CompactSectionLabel(
            title: Localizations.localeOf(context).languageCode.startsWith('zh')
                ? '能力与角色'
                : 'Capabilities',
          ),
          _SettingsCard(
            child: Column(
              children: [
                _CompactActionRow(
                  icon: Icons.psychology_outlined,
                  title: context.S.stPersonaMemory,
                  subtitle: context.S.stPersonaMemoryHint,
                  onTap: () => context.push(
                    '/bot/${Uri.encodeComponent(widget.bot.id)}/style',
                  ),
                ),
                const Divider(indent: 48, endIndent: 12),
                _CompactActionRow(
                  icon: Icons.tune,
                  title: context.S.stLongTermPrefs,
                  subtitle: context.S.stLongTermPrefsHint,
                  onTap: _preferenceSheet,
                ),
                if (_desktopMode != 'none') ...[
                  const Divider(indent: 48, endIndent: 12),
                  _CompactActionRow(
                    icon: Icons.smart_display_outlined,
                    title: context.S.stDemoRecord,
                    subtitle: context.S.stDemoRecordHint,
                    onTap: () => context.push(
                      '/bot/${Uri.encodeComponent(widget.bot.id)}/demo',
                    ),
                  ),
                ],
                const Divider(indent: 48, endIndent: 12),
                _CompactActionRow(
                  icon: _primary ? Icons.star : Icons.star_outline,
                  iconColor: _primary ? scheme.primary : null,
                  title: context.S.stPrimaryTitle,
                  subtitle: _primary
                      ? context.S.stIsPrimaryHint
                      : context.S.stMakePrimaryHint,
                  trailing: _primary
                      ? Icon(
                          Icons.check_circle,
                          color: scheme.primary,
                          size: 20,
                        )
                      : TextButton(
                          style: TextButton.styleFrom(
                            visualDensity: VisualDensity.compact,
                            padding: const EdgeInsets.symmetric(
                              horizontal: 10,
                              vertical: 4,
                            ),
                            minimumSize: Size.zero,
                            tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                            textStyle: const TextStyle(
                              fontSize: 12.5,
                              fontWeight: FontWeight.w600,
                              fontFamily: appFontFamily,
                            ),
                          ),
                          onPressed: _saving ? null : _makePrimary,
                          child: Text(context.S.stMakePrimary),
                        ),
                  onTap: _primary || _saving ? null : _makePrimary,
                ),
              ],
            ),
          ),

          // ── Schedules ──────────────────────────────────────────────────
          _CompactSectionLabel(
            title: context.S.stScheduleTitle,
            trailing: _schedules.isEmpty
                ? null
                : AppBadge(
                    label: '${_schedules.length}',
                    color: scheme.primary,
                  ),
          ),
          _SettingsCard(
            child: _loadingSchedules
                ? const Padding(
                    padding: EdgeInsets.all(AppSpacing.md),
                    child: SkeletonBox(height: 20),
                  )
                : _scheduleNote.isNotEmpty
                ? Padding(
                    padding: const EdgeInsets.symmetric(
                      horizontal: AppSpacing.md,
                      vertical: AppSpacing.sm + 4,
                    ),
                    child: Row(
                      children: [
                        Icon(
                          Icons.error_outline,
                          size: 16,
                          color: scheme.error,
                        ),
                        const SizedBox(width: AppSpacing.sm),
                        Expanded(
                          child: Text(
                            _scheduleNote,
                            style: theme.textTheme.bodySmall?.copyWith(
                              color: scheme.error,
                            ),
                          ),
                        ),
                        IconButton(
                          icon: const Icon(Icons.refresh_rounded, size: 18),
                          visualDensity: VisualDensity.compact,
                          padding: EdgeInsets.zero,
                          constraints: const BoxConstraints(
                            minWidth: 32,
                            minHeight: 32,
                          ),
                          onPressed: _loadSchedules,
                        ),
                      ],
                    ),
                  )
                : _schedules.isEmpty
                ? Padding(
                    padding: const EdgeInsets.symmetric(
                      horizontal: AppSpacing.md,
                      vertical: AppSpacing.md,
                    ),
                    child: Row(
                      children: [
                        Icon(
                          Icons.schedule_outlined,
                          size: 18,
                          color: scheme.onSurfaceVariant,
                        ),
                        const SizedBox(width: AppSpacing.sm + 2),
                        Expanded(
                          child: Text(
                            context.S.stNoSchedule,
                            style: theme.textTheme.bodySmall?.copyWith(
                              color: scheme.onSurfaceVariant,
                            ),
                          ),
                        ),
                      ],
                    ),
                  )
                : Column(
                    children: [
                      for (var i = 0; i < _schedules.length; i++) ...[
                        if (i > 0) const Divider(indent: 44, endIndent: 12),
                        _ScheduleRow(
                          item: _schedules[i],
                          onDelete: () => _deleteSchedule(_schedules[i]),
                        ),
                      ],
                    ],
                  ),
          ),

          // ── Danger action ──────────────────────────────────────────────
          const SizedBox(height: AppSpacing.xl),
          OutlinedButton.icon(
            style: OutlinedButton.styleFrom(
              foregroundColor: scheme.error,
              minimumSize: const Size(double.infinity, 42),
              side: BorderSide(color: scheme.error.withValues(alpha: 0.35)),
              shape: RoundedRectangleBorder(
                borderRadius: BorderRadius.circular(AppRadius.md),
              ),
              textStyle: const TextStyle(
                fontSize: 13.5,
                fontWeight: FontWeight.w600,
                fontFamily: appFontFamily,
              ),
            ),
            onPressed: _delete,
            icon: const Icon(Icons.delete_outline, size: 18),
            label: Text(context.S.stDeleteBot),
          ),
        ],
      ),
    );
  }
}

class _CompactSaveButton extends StatelessWidget {
  final bool saving;
  final bool dirty;
  final VoidCallback? onPressed;

  const _CompactSaveButton({
    required this.saving,
    required this.dirty,
    required this.onPressed,
  });

  @override
  Widget build(BuildContext context) {
    final child = saving
        ? const SizedBox(
            width: 15,
            height: 15,
            child: CircularProgressIndicator(strokeWidth: 2),
          )
        : Text(context.S.save);
    final style = FilledButton.styleFrom(
      minimumSize: const Size(64, 34),
      padding: const EdgeInsets.symmetric(horizontal: 14),
      textStyle: const TextStyle(
        fontSize: 13.5,
        fontWeight: FontWeight.w600,
        fontFamily: appFontFamily,
      ),
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(AppRadius.sm),
      ),
    );
    return dirty
        ? FilledButton(style: style, onPressed: onPressed, child: child)
        : FilledButton.tonal(style: style, onPressed: onPressed, child: child);
  }
}

class _SettingsCard extends StatelessWidget {
  final Widget child;

  const _SettingsCard({required this.child});

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Card(
      margin: EdgeInsets.zero,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(AppRadius.md),
        side: BorderSide(color: scheme.outlineVariant.withValues(alpha: 0.7)),
      ),
      child: child,
    );
  }
}

class _CompactSectionLabel extends StatelessWidget {
  final String title;
  final Widget? trailing;

  const _CompactSectionLabel({required this.title, this.trailing});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Padding(
      padding: const EdgeInsets.fromLTRB(
        AppSpacing.xs,
        AppSpacing.md + 2,
        AppSpacing.xs,
        AppSpacing.xs + 2,
      ),
      child: Row(
        children: [
          Text(
            title,
            style: theme.textTheme.labelLarge?.copyWith(
              fontSize: 12.5,
              fontWeight: FontWeight.w600,
              color: theme.colorScheme.onSurfaceVariant,
            ),
          ),
          const Spacer(),
          ?trailing,
        ],
      ),
    );
  }
}

class _ColorSwatchDot extends StatelessWidget {
  final String hex;
  final bool selected;
  final VoidCallback onTap;

  const _ColorSwatchDot({
    required this.hex,
    required this.selected,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final color = hexColor(hex);
    final ringColor = Theme.of(context).colorScheme.onSurface;
    return Semantics(
      button: true,
      selected: selected,
      label: hex,
      child: InkWell(
        onTap: onTap,
        borderRadius: AppRadius.pill,
        child: SizedBox(
          width: 34,
          height: 34,
          child: Center(
            child: Container(
              width: 26,
              height: 26,
              padding: selected ? const EdgeInsets.all(2) : EdgeInsets.zero,
              decoration: BoxDecoration(
                shape: BoxShape.circle,
                border: selected
                    ? Border.all(color: ringColor, width: 1.8)
                    : null,
              ),
              child: DecoratedBox(
                decoration: BoxDecoration(color: color, shape: BoxShape.circle),
                child: selected
                    ? const Icon(Icons.check, color: Colors.white, size: 13)
                    : null,
              ),
            ),
          ),
        ),
      ),
    );
  }
}

class _CompactActionRow extends StatelessWidget {
  final IconData icon;
  final Color? iconColor;
  final String title;
  final String subtitle;
  final Widget? trailing;
  final VoidCallback? onTap;

  const _CompactActionRow({
    required this.icon,
    this.iconColor,
    required this.title,
    required this.subtitle,
    this.trailing,
    this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    return InkWell(
      onTap: onTap,
      child: Padding(
        padding: const EdgeInsets.symmetric(
          horizontal: AppSpacing.md,
          vertical: 10,
        ),
        child: Row(
          children: [
            Icon(
              icon,
              size: 20,
              color: iconColor ?? scheme.onSurfaceVariant,
            ),
            const SizedBox(width: AppSpacing.md),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                mainAxisSize: MainAxisSize.min,
                children: [
                  Text(
                    title,
                    style: theme.textTheme.bodyMedium?.copyWith(
                      fontWeight: FontWeight.w500,
                    ),
                  ),
                  const SizedBox(height: 1),
                  Text(
                    subtitle,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: theme.textTheme.bodySmall?.copyWith(
                      fontSize: 12,
                      color: scheme.onSurfaceVariant,
                    ),
                  ),
                ],
              ),
            ),
            const SizedBox(width: AppSpacing.sm),
            trailing ??
                Icon(
                  Icons.chevron_right,
                  size: 18,
                  color: scheme.onSurfaceVariant,
                ),
          ],
        ),
      ),
    );
  }
}

class _ScheduleRow extends StatelessWidget {
  final BotSchedule item;
  final VoidCallback onDelete;

  const _ScheduleRow({required this.item, required this.onDelete});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    return Padding(
      padding: const EdgeInsets.fromLTRB(
        AppSpacing.md,
        8,
        AppSpacing.xs,
        8,
      ),
      child: Row(
        children: [
          Icon(
            Icons.schedule_outlined,
            size: 18,
            color: scheme.onSurfaceVariant,
          ),
          const SizedBox(width: AppSpacing.sm + 2),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: [
                Text(
                  item.name.isEmpty ? item.action : item.name,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.bodyMedium?.copyWith(
                    fontWeight: FontWeight.w500,
                  ),
                ),
                Text(
                  item.when(context.S),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.bodySmall?.copyWith(
                    fontSize: 12,
                    color: scheme.onSurfaceVariant,
                  ),
                ),
              ],
            ),
          ),
          IconButton(
            tooltip: context.S.delete,
            icon: Icon(
              Icons.delete_outline,
              size: 18,
              color: scheme.onSurfaceVariant,
            ),
            visualDensity: VisualDensity.compact,
            padding: EdgeInsets.zero,
            constraints: const BoxConstraints(minWidth: 34, minHeight: 34),
            onPressed: onDelete,
          ),
        ],
      ),
    );
  }
}

/// 人格与记忆 — `GET/PUT /api/v1/bots/{id}/style` 的 soul / memory 覆写。
class BotStyleScreen extends ConsumerStatefulWidget {
  final Bot bot;

  const BotStyleScreen({super.key, required this.bot});

  @override
  ConsumerState<BotStyleScreen> createState() => _BotStyleScreenState();
}

class _BotStyleScreenState extends ConsumerState<BotStyleScreen> {
  final _soulCtrl = TextEditingController();
  final _memoryCtrl = TextEditingController();
  String _initialSoul = '';
  String _initialMemory = '';
  bool _loading = true;
  bool _enabled = true;
  bool _saving = false;
  bool _dirty = false;
  String _error = '';
  List<Map<String, dynamic>> _history = const [];

  @override
  void initState() {
    super.initState();
    _soulCtrl.addListener(_onDraftChanged);
    _memoryCtrl.addListener(_onDraftChanged);
    _load();
  }

  @override
  void dispose() {
    _soulCtrl.removeListener(_onDraftChanged);
    _memoryCtrl.removeListener(_onDraftChanged);
    _soulCtrl.dispose();
    _memoryCtrl.dispose();
    super.dispose();
  }

  void _onDraftChanged() {
    final nextDirty =
        _soulCtrl.text != _initialSoul || _memoryCtrl.text != _initialMemory;
    if (nextDirty != _dirty) {
      setState(() => _dirty = nextDirty);
    }
  }

  Future<void> _load() async {
    final api = ref.read(botApiProvider);
    if (api == null) {
      // No session — stop the spinner instead of hanging forever.
      setState(() => _loading = false);
      return;
    }
    try {
      final view = await api.getStyle(widget.bot.id);
      if (!mounted) return;
      final current = view['current'] is Map
          ? Map<String, dynamic>.from(view['current'] as Map)
          : const <String, dynamic>{};
      setState(() {
        _enabled = view['enabled'] != false;
        _error = '';
        _initialSoul = (current['soul'] ?? '').toString();
        _initialMemory = (current['memory'] ?? '').toString();
        _soulCtrl.text = _initialSoul;
        _memoryCtrl.text = _initialMemory;
        _dirty = false;
        _history = [
          for (final item in syncList(view['history']))
            if (item is Map) Map<String, dynamic>.from(item),
        ];
        _loading = false;
      });
    } on Object catch (error) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = failureMessage(error);
      });
    }
  }

  Future<void> _save() async {
    final api = ref.read(botApiProvider);
    if (api == null) return;
    setState(() {
      _saving = true;
      _error = '';
    });
    try {
      await api.setStyle(
        widget.bot.id,
        soul: _soulCtrl.text,
        memory: _memoryCtrl.text,
      );
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(context.S.stSaved)));
        context.pop();
      }
    } on Object catch (error) {
      if (mounted) {
        setState(() {
          _saving = false;
          _error = failureMessage(error);
        });
      }
    }
  }

  Future<void> _rollback(int version) async {
    final api = ref.read(botApiProvider);
    if (api == null) return;
    setState(() {
      _saving = true;
      _error = '';
    });
    try {
      await api.rollbackStyle(widget.bot.id, version);
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(context.S.stRolledBack(version.toString()))),
      );
      await _load();
      if (mounted) setState(() => _saving = false);
    } on Object catch (error) {
      if (mounted) {
        setState(() {
          _saving = false;
          _error = failureMessage(error);
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    return Scaffold(
      appBar: AppBar(
        title: Text(context.S.stPersonaMemory),
        titleSpacing: 4,
        actions: [
          Padding(
            padding: const EdgeInsets.only(right: AppSpacing.md),
            child: _CompactSaveButton(
              saving: _saving,
              dirty: _dirty,
              onPressed: _saving || _loading || !_enabled ? null : _save,
            ),
          ),
        ],
      ),
      body: _loading
          ? const AppLoading()
          : !_enabled
          ? EmptyState(
              icon: Icons.psychology_outlined,
              title: context.S.stPersonaDisabled,
            )
          : ListView(
              keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
              padding: const EdgeInsets.fromLTRB(
                AppSpacing.md,
                AppSpacing.sm,
                AppSpacing.md,
                AppSpacing.xxl,
              ),
              children: [
                if (_error.isNotEmpty)
                  Container(
                    margin: const EdgeInsets.only(bottom: AppSpacing.md),
                    padding: const EdgeInsets.symmetric(
                      horizontal: AppSpacing.md,
                      vertical: 10,
                    ),
                    decoration: BoxDecoration(
                      color: scheme.errorContainer.withValues(alpha: 0.45),
                      borderRadius: BorderRadius.circular(AppRadius.md),
                      border: Border.all(
                        color: scheme.error.withValues(alpha: 0.35),
                      ),
                    ),
                    child: Row(
                      children: [
                        Icon(
                          Icons.error_outline,
                          size: 17,
                          color: scheme.error,
                        ),
                        const SizedBox(width: AppSpacing.sm),
                        Expanded(
                          child: Text(
                            _error,
                            style: theme.textTheme.bodySmall?.copyWith(
                              color: scheme.error,
                            ),
                          ),
                        ),
                      ],
                    ),
                  ),
                _SettingsCard(
                  child: Padding(
                    padding: const EdgeInsets.all(AppSpacing.md),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        TextField(
                          controller: _soulCtrl,
                          minLines: 4,
                          maxLines: 8,
                          style: theme.textTheme.bodyMedium,
                          decoration: InputDecoration(
                            labelText: context.S.stPersonaLabel,
                            hintText: context.S.stPersonaFieldHint,
                            alignLabelWithHint: true,
                            isDense: true,
                          ),
                        ),
                        const SizedBox(height: AppSpacing.md),
                        TextField(
                          controller: _memoryCtrl,
                          minLines: 4,
                          maxLines: 8,
                          style: theme.textTheme.bodyMedium,
                          decoration: InputDecoration(
                            labelText: context.S.stMemoryLabel,
                            hintText: context.S.stMemoryFieldHint,
                            alignLabelWithHint: true,
                            isDense: true,
                          ),
                        ),
                      ],
                    ),
                  ),
                ),
                if (_history.isNotEmpty) ...[
                  _CompactSectionLabel(
                    title: context.S.stHistoryTitle,
                    trailing: AppBadge(
                      label: '${_history.length}',
                      color: scheme.primary,
                    ),
                  ),
                  _SettingsCard(
                    child: Column(
                      children: [
                        for (var i = _history.length - 1; i >= 0; i--) ...[
                          if (i < _history.length - 1)
                            const Divider(indent: 44, endIndent: 12),
                          Builder(
                            builder: (context) {
                              final item = _history[i];
                              final rawDate = DateTime.tryParse(
                                (item['updated_at'] ?? '').toString(),
                              );
                              final dateStr = rawDate == null
                                  ? ''
                                  : rawDate
                                        .toLocal()
                                        .toString()
                                        .substring(0, 16);
                              return Padding(
                                padding: const EdgeInsets.fromLTRB(
                                  AppSpacing.md,
                                  8,
                                  AppSpacing.xs,
                                  8,
                                ),
                                child: Row(
                                  children: [
                                    Icon(
                                      Icons.history,
                                      size: 18,
                                      color: scheme.onSurfaceVariant,
                                    ),
                                    const SizedBox(width: AppSpacing.sm + 2),
                                    Expanded(
                                      child: Column(
                                        crossAxisAlignment:
                                            CrossAxisAlignment.start,
                                        mainAxisSize: MainAxisSize.min,
                                        children: [
                                          Text(
                                            context.S.stVersion(
                                              item['version'],
                                            ),
                                            style: theme.textTheme.bodyMedium
                                                ?.copyWith(
                                                  fontWeight: FontWeight.w500,
                                                ),
                                          ),
                                          if (dateStr.isNotEmpty)
                                            Text(
                                              dateStr,
                                              style: theme.textTheme.bodySmall
                                                  ?.copyWith(
                                                    fontSize: 12,
                                                    color:
                                                        scheme.onSurfaceVariant,
                                                  ),
                                            ),
                                        ],
                                      ),
                                    ),
                                    TextButton(
                                      style: TextButton.styleFrom(
                                        visualDensity: VisualDensity.compact,
                                        padding: const EdgeInsets.symmetric(
                                          horizontal: 10,
                                        ),
                                        minimumSize: Size.zero,
                                        tapTargetSize:
                                            MaterialTapTargetSize.shrinkWrap,
                                        textStyle: const TextStyle(
                                          fontSize: 12.5,
                                          fontWeight: FontWeight.w600,
                                          fontFamily: appFontFamily,
                                        ),
                                      ),
                                      onPressed: _saving
                                          ? null
                                          : () => _rollback(
                                              syncInt(item['version']),
                                            ),
                                      child: Text(context.S.stRollback),
                                    ),
                                  ],
                                ),
                              );
                            },
                          ),
                        ],
                      ],
                    ),
                  ),
                ],
              ],
            ),
    );
  }
}
