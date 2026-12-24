import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_animate/flutter_animate.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import 'bot_models.dart';
import 'bot_api.dart';
import 'bots_controller.dart';
import '../../core/locale.dart';
import '../../core/theme.dart';
import '../../core/ui_kit.dart';
import 'widgets.dart';

/// Bot 列表页 — 对应桌面 GUI 的 bot 侧栏。
/// 豆包式清爽空气感工作台：轻量欢迎头 + 实时运行态指示 + 快捷搜索 + 清晰卡片。
class BotsScreen extends ConsumerStatefulWidget {
  const BotsScreen({super.key});

  @override
  ConsumerState<BotsScreen> createState() => _BotsScreenState();
}

class _BotsScreenState extends ConsumerState<BotsScreen> {
  final _searchCtrl = TextEditingController();
  String _query = '';

  @override
  void dispose() {
    _searchCtrl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(botsProvider);
    return Scaffold(
      appBar: AppBar(
        title: Row(
          children: [
            const BrandMark(size: 26, tile: true),
            const SizedBox(width: AppSpacing.sm + 2),
            Text(context.S.tabBots),
          ],
        ),
        actions: [
          IconButton(
            tooltip: context.S.tabAssistant,
            icon: const Icon(Icons.auto_awesome_outlined),
            onPressed: () => context.push('/assistant'),
          ),
          IconButton(
            tooltip: context.S.stBotRooms,
            icon: const Icon(Icons.groups_outlined),
            onPressed: () => context.push('/rooms'),
          ),
          IconButton(
            tooltip: context.S.botsRetry,
            icon: const Icon(Icons.refresh_rounded),
            onPressed: () => ref.read(botsProvider.notifier).refresh(),
          ),
          const SizedBox(width: AppSpacing.xs),
        ],
      ),
      floatingActionButton: FloatingActionButton.extended(
        onPressed: () => _showCreateSheet(context),
        icon: const Icon(Icons.add_rounded),
        label: Text(context.S.botsCreate),
      ),
      body: RefreshIndicator(
        onRefresh: () => ref.read(botsProvider.notifier).refresh(),
        child: _buildBody(context, state),
      ),
    );
  }

  Widget _buildBody(BuildContext context, BotsState state) {
    if (state.loading && state.bots.isEmpty) {
      return const SkeletonList(itemCount: 5);
    }
    if (!state.access.enabled) {
      return ListView(
        children: [
          const SizedBox(height: 120),
          EmptyState(
            icon: Icons.block,
            title: state.access.message.isNotEmpty
                ? state.access.message
                : context.S.botsAccessDisabled,
          ),
        ],
      );
    }
    if (state.error.isNotEmpty && state.bots.isEmpty) {
      return ListView(
        children: [
          const SizedBox(height: 120),
          EmptyState(
            icon: Icons.cloud_off,
            title: state.error,
            action: FilledButton.tonal(
              onPressed: () => ref.read(botsProvider.notifier).refresh(),
              child: Text(context.S.botsRetry),
            ),
          ),
        ],
      );
    }
    if (state.bots.isEmpty) {
      return ListView(
        children: [
          const SizedBox(height: 140),
          EmptyState(
            icon: Icons.smart_toy_outlined,
            title: context.S.botsEmptyTitle,
            hint: context.S.botsEmptyHint,
          ),
        ],
      );
    }
    final showSearch = state.bots.length >= 3;
    final q = showSearch ? _query.trim().toLowerCase() : '';
    final visibleBots = q.isEmpty
        ? state.bots
        : state.bots
            .where(
              (b) =>
                  b.title.toLowerCase().contains(q) ||
                  b.description.toLowerCase().contains(q),
            )
            .toList();

    return ListView.builder(
      keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
      padding: const EdgeInsets.only(bottom: 104),
      itemCount: visibleBots.length + 1 + (visibleBots.isEmpty ? 1 : 0),
      itemBuilder: (context, index) {
        if (index == 0) {
          return _HomeHeader(
            botCount: state.bots.length,
            filteredCount: visibleBots.length,
            showSearch: showSearch,
            searchController: _searchCtrl,
            query: _query,
            onQueryChanged: (v) => setState(() => _query = v),
            onClearQuery: () {
              _searchCtrl.clear();
              setState(() => _query = '');
            },
          );
        }
        if (visibleBots.isEmpty) {
          final isZh =
              Localizations.localeOf(context).languageCode.startsWith('zh');
          return Padding(
            padding: const EdgeInsets.only(top: 48),
            child: EmptyState(
              icon: Icons.search_off_rounded,
              title: isZh ? '未找到匹配的 MBot' : 'No matching MBot',
              hint: isZh ? '换个关键词试试' : 'Try a different keyword',
            ),
          );
        }
        final bot = visibleBots[index - 1];
        return Padding(
          padding: const EdgeInsets.fromLTRB(
            AppSpacing.lg,
            0,
            AppSpacing.lg,
            AppSpacing.sm + 2,
          ),
          child: _BotCard(bot: bot, index: index - 1),
        );
      },
    );
  }

  Future<void> _showCreateSheet(BuildContext context) async {
    final created = await showModalBottomSheet<Bot>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (context) => const CreateBotSheet(),
    );
    if (created != null && context.mounted) {
      context.push('/bot/${Uri.encodeComponent(created.id)}');
    }
  }
}

/// 豆包式轻量化工作台顶栏：空气感欢迎卡片 + 实时运行态胶囊 + 快捷搜索栏。
class _HomeHeader extends ConsumerWidget {
  final int botCount;
  final int filteredCount;
  final bool showSearch;
  final TextEditingController searchController;
  final String query;
  final ValueChanged<String> onQueryChanged;
  final VoidCallback onClearQuery;

  const _HomeHeader({
    required this.botCount,
    required this.filteredCount,
    required this.showSearch,
    required this.searchController,
    required this.query,
    required this.onQueryChanged,
    required this.onClearQuery,
  });

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;
    final S = context.S;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final running = ref.watch(_runningCountProvider);
    final busy = running > 0;

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Container(
          margin: const EdgeInsets.fromLTRB(
            AppSpacing.lg,
            AppSpacing.sm,
            AppSpacing.lg,
            AppSpacing.xs,
          ),
          padding: const EdgeInsets.fromLTRB(18, 16, 16, 16),
          decoration: BoxDecoration(
            borderRadius: BorderRadius.circular(22),
            gradient: LinearGradient(
              begin: Alignment.topLeft,
              end: Alignment.bottomRight,
              colors: isDark
                  ? [
                      const Color(0xFF1A2233),
                      AppTheme.sheetDark,
                    ]
                  : [
                      scheme.primaryContainer.withValues(alpha: 0.45),
                      Colors.white,
                    ],
            ),
            border: Border.all(
              color: isDark
                  ? Colors.white.withValues(alpha: 0.08)
                  : scheme.outlineVariant.withValues(alpha: 0.65),
            ),
          ),
          child: Row(
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(
                      children: [
                        Container(
                          width: 8,
                          height: 8,
                          decoration: BoxDecoration(
                            color: busy
                                ? const Color(0xFF22C55E)
                                : scheme.primary,
                            shape: BoxShape.circle,
                          ),
                        ),
                        const SizedBox(width: 6),
                        Text(
                          S.homeEyebrow,
                          style: theme.textTheme.labelSmall?.copyWith(
                            color: scheme.primary,
                            fontWeight: FontWeight.w700,
                            letterSpacing: 0.4,
                          ),
                        ),
                      ],
                    ),
                    const SizedBox(height: 6),
                    Text(
                      busy
                          ? S.homeHeroRunning(running)
                          : S.homeHeroBots(botCount),
                      style: theme.textTheme.titleMedium?.copyWith(
                        fontSize: 18,
                        fontWeight: FontWeight.w700,
                        letterSpacing: -0.2,
                      ),
                    ),
                    const SizedBox(height: 3),
                    Text(
                      busy
                          ? S.homeHeroBots(botCount)
                          : (isZh
                              ? '点选任意 MBot，语音或文字下达电脑任务'
                              : 'Pick an MBot to chat or run desktop tasks'),
                      style: theme.textTheme.bodySmall?.copyWith(
                        color: scheme.onSurfaceVariant,
                      ),
                    ),
                  ],
                ),
              ),
              const SizedBox(width: 10),
              if (busy)
                FilledButton.tonalIcon(
                  onPressed: () => context.push('/status'),
                  style: FilledButton.styleFrom(
                    visualDensity: VisualDensity.compact,
                    padding: const EdgeInsets.symmetric(
                      horizontal: 12,
                      vertical: 8,
                    ),
                  ),
                  icon: const Icon(Icons.bolt_rounded, size: 16),
                  label: Text(isZh ? '查看进度' : 'Status'),
                )
              else
                FilledButton.tonalIcon(
                  onPressed: () => context.push('/assistant'),
                  style: FilledButton.styleFrom(
                    visualDensity: VisualDensity.compact,
                    padding: const EdgeInsets.symmetric(
                      horizontal: 12,
                      vertical: 8,
                    ),
                  ),
                  icon: const Icon(Icons.graphic_eq_rounded, size: 16),
                  label: Text(isZh ? '语音对话' : 'Voice'),
                ),
            ],
          ),
        ),
        Padding(
          padding: const EdgeInsets.fromLTRB(
            AppSpacing.lg,
            AppSpacing.sm,
            AppSpacing.lg,
            0,
          ),
          child: SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            child: Row(
              children: [
                _QuickDockChip(
                  icon: Icons.auto_awesome_outlined,
                  label: S.tabAssistant,
                  accent: const Color(0xFF0A84FF),
                  onTap: () => context.push('/assistant'),
                ),
                const SizedBox(width: AppSpacing.sm),
                _QuickDockChip(
                  icon: Icons.groups_outlined,
                  label: S.stBotRooms,
                  accent: const Color(0xFF22C55E),
                  onTap: () => context.push('/rooms'),
                ),
                const SizedBox(width: AppSpacing.sm),
                _QuickDockChip(
                  icon: Icons.cloud_outlined,
                  label: S.rcCloudTasks,
                  accent: const Color(0xFF3B82F6),
                  onTap: () => context.push('/cloud'),
                ),
                const SizedBox(width: AppSpacing.sm),
                _QuickDockChip(
                  icon: Icons.fact_check_outlined,
                  label: busy ? '${S.tabStatus} ($running)' : S.tabStatus,
                  accent: const Color(0xFFF59E0B),
                  onTap: () => context.push('/status'),
                ),
              ],
            ),
          ),
        ),
        if (showSearch)
          Padding(
            padding: const EdgeInsets.fromLTRB(
              AppSpacing.lg,
              AppSpacing.sm,
              AppSpacing.lg,
              0,
            ),
            child: Container(
              height: 42,
              decoration: BoxDecoration(
                color: isDark
                    ? scheme.surfaceContainerHigh
                    : scheme.surfaceContainerLowest,
                borderRadius: BorderRadius.circular(21),
                border: Border.all(
                  color: scheme.outlineVariant.withValues(alpha: 0.65),
                ),
              ),
              child: TextField(
                controller: searchController,
                onChanged: onQueryChanged,
                textAlignVertical: TextAlignVertical.center,
                decoration: InputDecoration(
                  hintText: isZh ? '搜索 MBot 名称或简介…' : 'Search MBots…',
                  filled: false,
                  border: InputBorder.none,
                  enabledBorder: InputBorder.none,
                  isDense: true,
                  prefixIcon: Icon(
                    Icons.search_rounded,
                    size: 19,
                    color: scheme.onSurfaceVariant,
                  ),
                  suffixIcon: query.isEmpty
                      ? null
                      : IconButton(
                          icon: const Icon(Icons.close_rounded, size: 17),
                          onPressed: onClearQuery,
                        ),
                  contentPadding: const EdgeInsets.symmetric(vertical: 10),
                ),
              ),
            ),
          ),
        Padding(
          padding: const EdgeInsets.fromLTRB(
            AppSpacing.lg + AppSpacing.xs,
            AppSpacing.md + 2,
            AppSpacing.lg + AppSpacing.xs,
            AppSpacing.sm,
          ),
          child: Row(
            children: [
              Text(
                S.homeSectionBots,
                style: TextStyle(
                  fontSize: 12.5,
                  fontWeight: FontWeight.w700,
                  letterSpacing: 0.6,
                  color: scheme.onSurfaceVariant,
                ),
              ),
              const Spacer(),
              Text(
                (!showSearch || query.trim().isEmpty)
                    ? '$botCount'
                    : '$filteredCount / $botCount',
                style: TextStyle(
                  fontSize: 12.5,
                  fontWeight: FontWeight.w600,
                  color: scheme.onSurfaceVariant.withValues(alpha: 0.8),
                ),
              ),
            ],
          ),
        ),
      ],
    );
  }
}

/// 活动 run 数量 — 接口不可达时返回 0，不阻塞首页。
final _runningCountProvider = Provider<int>((ref) {
  final api = ref.watch(botApiProvider);
  if (api == null) return 0;
  var count = 0;
  for (final bot in ref.watch(botsProvider).bots) {
    final runs = ref.watch(_homeRunsProvider((api, bot.id))).value;
    count += runs?.length ?? 0;
  }
  return count;
});

final _homeRunsProvider = FutureProvider.autoDispose
    .family<List<ActiveRun>, (BotApi, String)>((ref, key) async {
      try {
        return await key.$1.activeRuns(key.$2);
      } on Object {
        return const <ActiveRun>[];
      }
    });

class _BotCard extends ConsumerWidget {
  final Bot bot;
  final int index;

  const _BotCard({required this.bot, this.index = 0});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final api = ref.watch(botApiProvider);
    final runs = api == null
        ? const <ActiveRun>[]
        : (ref.watch(_homeRunsProvider((api, bot.id))).value ??
              const <ActiveRun>[]);
    final runningCount = runs.length;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');

    final meta = <Widget>[
      if (runningCount > 0)
        AppBadge(
          label: isZh ? '执行中 · $runningCount' : 'Running · $runningCount',
          color: const Color(0xFF16A34A),
          icon: Icons.bolt_rounded,
        ),
      if (bot.primary)
        AppBadge(
          label: context.S.botsPrimaryMark,
          color: scheme.primary,
          icon: Icons.star_rounded,
        ),
      AppBadge(
        label: desktopModeMark(bot.desktopMode, context.S),
        color: botHasComputer(bot.desktopMode)
            ? scheme.primary
            : scheme.onSurfaceVariant,
        icon: botHasComputer(bot.desktopMode) ? Icons.computer_rounded : null,
      ),
    ];
    final isDark = theme.brightness == Brightness.dark;
    return Card(
          clipBehavior: Clip.antiAlias,
          shape: runningCount > 0
              ? RoundedRectangleBorder(
                  borderRadius: BorderRadius.circular(AppRadius.lg),
                  side: BorderSide(
                    color: const Color(0xFF22C55E).withValues(
                      alpha: isDark ? 0.35 : 0.45,
                    ),
                  ),
                )
              : null,
          child: InkWell(
            onTap: () {
              HapticFeedback.selectionClick();
              context.push('/bot/${Uri.encodeComponent(bot.id)}');
            },
            child: Padding(
              padding: const EdgeInsets.fromLTRB(
                AppSpacing.lg,
                AppSpacing.md + 2,
                AppSpacing.md,
                AppSpacing.md + 2,
              ),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  BotAvatar(
                    bot: bot,
                    radius: 24,
                    showAttention: bot.primary,
                    running: runningCount > 0,
                  ),
                  const SizedBox(width: AppSpacing.md + 2),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          bot.title,
                          style: theme.textTheme.titleMedium?.copyWith(
                            fontSize: 16.5,
                            fontWeight: FontWeight.w700,
                          ),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                        ),
                        if (bot.description.isNotEmpty)
                          Padding(
                            padding: const EdgeInsets.only(top: 3),
                            child: Text(
                              bot.description,
                              style: theme.textTheme.bodySmall?.copyWith(
                                color: scheme.onSurfaceVariant,
                                height: 1.35,
                              ),
                              maxLines: 2,
                              overflow: TextOverflow.ellipsis,
                            ),
                          ),
                        if (meta.isNotEmpty)
                          Padding(
                            padding: const EdgeInsets.only(top: AppSpacing.sm),
                            child: Wrap(
                              spacing: 6,
                              runSpacing: 4,
                              children: meta,
                            ),
                          ),
                      ],
                    ),
                  ),
                  const SizedBox(width: AppSpacing.xs),
                  // 电脑画面入口以清晰胶囊按钮呈现，单手也能准确点按。
                  Column(
                    mainAxisSize: MainAxisSize.min,
                    crossAxisAlignment: CrossAxisAlignment.end,
                    children: [
                      if (botHasComputer(bot.desktopMode))
                        Tooltip(
                          message: context.S.botsDesktopTooltip,
                          child: Material(
                            color: scheme.primary.withValues(
                              alpha: isDark ? 0.14 : 0.1,
                            ),
                            borderRadius: AppRadius.pill,
                            child: InkWell(
                              borderRadius: AppRadius.pill,
                              onTap: () {
                                HapticFeedback.selectionClick();
                                context.push(
                                  '/bot/${Uri.encodeComponent(bot.id)}/desktop',
                                );
                              },
                              child: Padding(
                                padding: const EdgeInsets.symmetric(
                                  horizontal: 10,
                                  vertical: 6,
                                ),
                                child: Row(
                                  mainAxisSize: MainAxisSize.min,
                                  children: [
                                    Icon(
                                      Icons.desktop_windows_outlined,
                                      size: 15,
                                      color: scheme.primary,
                                    ),
                                    const SizedBox(width: 4),
                                    Text(
                                      isZh ? '桌面' : 'Screen',
                                      style: TextStyle(
                                        fontSize: 11.5,
                                        fontWeight: FontWeight.w600,
                                        color: scheme.primary,
                                      ),
                                    ),
                                  ],
                                ),
                              ),
                            ),
                          ),
                        ),
                      if (botHasComputer(bot.desktopMode))
                        const SizedBox(height: 6),
                      Icon(
                        Icons.chevron_right_rounded,
                        size: 20,
                        color: scheme.onSurfaceVariant,
                      ),
                    ],
                  ),
                ],
              ),
            ),
          ),
        )
        .animate(delay: (index * 40).ms)
        .fadeIn(duration: 240.ms)
        .slideY(
          begin: 0.03,
          end: 0,
          duration: 240.ms,
          curve: Curves.easeOutCubic,
        );
  }
}

class _QuickDockChip extends StatelessWidget {
  final IconData icon;
  final String label;
  final Color accent;
  final VoidCallback onTap;

  const _QuickDockChip({
    required this.icon,
    required this.label,
    required this.accent,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final isDark = theme.brightness == Brightness.dark;
    return Material(
      color: isDark ? AppTheme.sheetDark : Colors.white,
      shape: RoundedRectangleBorder(
        borderRadius: AppRadius.pill,
        side: BorderSide(
          color: isDark
              ? Colors.white.withValues(alpha: 0.08)
              : theme.colorScheme.outlineVariant.withValues(alpha: 0.65),
        ),
      ),
      child: InkWell(
        borderRadius: AppRadius.pill,
        onTap: () {
          HapticFeedback.selectionClick();
          onTap();
        },
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(icon, size: 15, color: accent),
              const SizedBox(width: 6),
              Text(
                label,
                style: theme.textTheme.labelMedium?.copyWith(
                  color: theme.colorScheme.onSurface,
                  fontWeight: FontWeight.w600,
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// 新建 Bot 底部表单。
class CreateBotSheet extends ConsumerStatefulWidget {
  const CreateBotSheet({super.key});

  @override
  ConsumerState<CreateBotSheet> createState() => _CreateBotSheetState();
}

class _CreateBotSheetState extends ConsumerState<CreateBotSheet> {
  final _nameCtrl = TextEditingController();
  final _descCtrl = TextEditingController();
  bool _saving = false;
  String _error = '';
  String _color = botColors[0];
  String _shape = 'blob';
  bool _needsComputer = true;

  @override
  void initState() {
    super.initState();
    // Refresh so the computer switch locks against the live grant, not the
    // quota cached by the last list fetch (mirrors the desktop dialog, which
    // re-reads the quota when it opens).
    unawaited(
      Future.microtask(() => ref.read(botsProvider.notifier).refresh()),
    );
    _nameCtrl.addListener(() => setState(() {}));
  }

  @override
  void dispose() {
    _nameCtrl.dispose();
    _descCtrl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final bottom = MediaQuery.of(context).viewInsets.bottom;
    final quota = ref.watch(botsProvider).quota;
    final locked = quota.exhausted || quota.computerMissing;
    final needsComputer = locked ? false : _needsComputer;
    final taken = botNameTaken(_nameCtrl.text, ref.watch(botsProvider).bots);
    final quotaLabel = quota.label(context.S);
    return SingleChildScrollView(
      padding: EdgeInsets.fromLTRB(20, 0, 20, 20 + bottom),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Text(
            context.S.botsCreate,
            style: Theme.of(context).textTheme.titleLarge,
          ),
          const SizedBox(height: 16),
          TextField(
            controller: _nameCtrl,
            autofocus: true,
            textInputAction: TextInputAction.next,
            decoration: InputDecoration(
              labelText: context.S.botsNameLabel,
              hintText: context.S.botsNameHint,
            ),
            maxLength: 40,
          ),
          TextField(
            controller: _descCtrl,
            decoration: InputDecoration(
              labelText: context.S.botsDescLabel,
              hintText: context.S.botsDescHint,
            ),
            maxLines: 2,
          ),
          const SizedBox(height: 12),
          SizedBox(
            height: 28,
            child: ListView(
              scrollDirection: Axis.horizontal,
              children: [
                for (final hex in botColors)
                  GestureDetector(
                    onTap: () => setState(() => _color = hex),
                    child: Container(
                      width: 28,
                      height: 28,
                      margin: const EdgeInsets.only(right: 8),
                      decoration: BoxDecoration(
                        color: hexColor(hex),
                        shape: BoxShape.circle,
                        border: _color == hex
                            ? Border.all(
                                color: Theme.of(context).colorScheme.onSurface,
                                width: 2,
                              )
                            : null,
                      ),
                      child: _color == hex
                          ? const Icon(
                              Icons.check,
                              color: Colors.white,
                              size: 14,
                            )
                          : null,
                    ),
                  ),
              ],
            ),
          ),
          const SizedBox(height: 8),
          SwitchListTile(
            contentPadding: EdgeInsets.zero,
            title: Text(context.S.botsNeedsComputer),
            subtitle: quota.computerMissing
                ? Text(context.S.botsNoComputerQuota)
                : (quotaLabel.isEmpty ? null : Text(quotaLabel)),
            value: needsComputer,
            onChanged: locked || _saving
                ? null
                : (value) => setState(() => _needsComputer = value),
          ),
          Wrap(
            spacing: 6,
            children: [
              for (final shape in botShapes)
                ChoiceChip(
                  label: Text(botShapeLabel(shape, context.S)),
                  visualDensity: VisualDensity.compact,
                  selected: _shape == shape,
                  onSelected: (_) => setState(() => _shape = shape),
                ),
            ],
          ),
          if (taken)
            Padding(
              padding: const EdgeInsets.only(bottom: 8),
              child: Text(
                context.S.botsNameTaken,
                style: TextStyle(color: Theme.of(context).colorScheme.error),
              ),
            ),
          if (_error.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(bottom: 8),
              child: Text(
                _error,
                style: TextStyle(color: Theme.of(context).colorScheme.error),
              ),
            ),
          const SizedBox(height: 8),
          FilledButton(
            onPressed: _saving || taken ? null : _create,
            child: _saving
                ? const SizedBox(
                    width: 20,
                    height: 20,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                : Text(context.S.botsCreateAction),
          ),
        ],
      ),
    );
  }

  Future<void> _create() async {
    final name = _nameCtrl.text.trim();
    if (name.isEmpty) {
      setState(() => _error = context.S.botsNameRequired);
      return;
    }
    setState(() {
      _saving = true;
      _error = '';
    });
    try {
      final bot = await ref
          .read(botsProvider.notifier)
          .create(
            name,
            _descCtrl.text.trim(),
            color: _color,
            shape: _shape,
            needsComputer:
                _needsComputer &&
                !ref.read(botsProvider).quota.exhausted &&
                !ref.read(botsProvider).quota.computerMissing,
          );
      if (mounted) Navigator.of(context).pop(bot);
    } on Object catch (error) {
      if (mounted) {
        setState(() {
          _saving = false;
          _error = failureMessage(error);
        });
      }
    }
  }
}
