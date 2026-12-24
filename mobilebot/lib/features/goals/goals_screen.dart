import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../core/chat_ui.dart' show MuseOptionList;
import '../../core/ui_kit.dart' show SkeletonBox;
import '../account/profile_sheet.dart';
import '../ideas/idea_generator.dart' show pendingIdeaPromptProvider;
import 'goal_models.dart';

/// Muse-style "目标" (Goals) setup & execution screen.
///
/// Mirrors Muse's dark editorial hierarchy:
/// - Top "目标" title + optional Bot pill
/// - "追踪" section (glowing green dot + `+` custom goal creator) listing active
///   tracked goals with rounded checkboxes, 2-line execution status, and `⋮`
///   action menus
/// - "创建目标" section (健康 / 人际关系 / 金融 / 事业) where tapping `+` opens
///   a Muse-style dashed-card guided setup sheet or launches the starter prompt
///   directly into Bot chat / AI Assistant.
class GoalsScreen extends ConsumerStatefulWidget {
  final ValueChanged<String>? onPickPrompt;
  final String? botTitle;

  const GoalsScreen({
    super.key,
    this.onPickPrompt,
    this.botTitle,
  });

  @override
  ConsumerState<GoalsScreen> createState() => _GoalsScreenState();
}

class _GoalsScreenState extends ConsumerState<GoalsScreen> {
  bool _showCompleted = false;

  void _launchPrompt(String prompt) {
    HapticFeedback.selectionClick();
    if (widget.onPickPrompt != null) {
      Navigator.of(context).pop();
      widget.onPickPrompt!(prompt);
      return;
    }
    ref.read(pendingIdeaPromptProvider.notifier).state = prompt;
    context.push('/assistant');
  }

  Future<void> _openCreateCustomGoalSheet(bool isZh) async {
    final titleCtrl = TextEditingController();
    final stepCtrl = TextEditingController();
    GoalCategory selectedCat = GoalCategory.custom;

    final result = await showModalBottomSheet<({
      String title,
      String nextStep,
      GoalCategory category,
      bool launchNow,
    })>(
      context: context,
      isScrollControlled: true,
      useSafeArea: true,
      showDragHandle: true,
      builder: (ctx) {
        final theme = Theme.of(ctx);
        return StatefulBuilder(
          builder: (ctx, setModalState) => Padding(
            padding: EdgeInsets.fromLTRB(
              20,
              4,
              20,
              MediaQuery.of(ctx).viewInsets.bottom + 20,
            ),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  isZh ? '新建追踪目标' : 'New Tracked Goal',
                  style: theme.textTheme.titleLarge?.copyWith(
                    fontWeight: FontWeight.w700,
                  ),
                ),
                const SizedBox(height: 14),
                TextField(
                  controller: titleCtrl,
                  autofocus: true,
                  textInputAction: TextInputAction.next,
                  decoration: InputDecoration(
                    labelText: isZh ? '目标名称' : 'Goal title',
                    hintText: isZh
                        ? '例如：家庭服务器状态检查、每周跑步 3 次'
                        : 'e.g. Home server health check',
                  ),
                ),
                const SizedBox(height: 12),
                TextField(
                  controller: stepCtrl,
                  maxLines: 2,
                  decoration: InputDecoration(
                    labelText: isZh ? '当前进度 / 下一步说明（可选）' : 'Current status / next step',
                    hintText: isZh
                        ? '例如：等你运行只读检查清单后贴回输出'
                        : 'e.g. Waiting for read-only checklist output',
                  ),
                ),
                const SizedBox(height: 12),
                Wrap(
                  spacing: 8,
                  runSpacing: 6,
                  children: [
                    for (final cat in GoalCategory.values)
                      ChoiceChip(
                        label: Text(cat.label(isZh: isZh)),
                        selected: selectedCat == cat,
                        onSelected: (_) {
                          HapticFeedback.selectionClick();
                          setModalState(() => selectedCat = cat);
                        },
                      ),
                  ],
                ),
                const SizedBox(height: 18),
                Row(
                  children: [
                    Expanded(
                      child: OutlinedButton(
                        onPressed: () {
                          final t = titleCtrl.text.trim();
                          if (t.isEmpty) return;
                          Navigator.of(ctx).pop((
                            title: t,
                            nextStep: stepCtrl.text.trim(),
                            category: selectedCat,
                            launchNow: false,
                          ));
                        },
                        child: Text(isZh ? '仅保存追踪' : 'Save only'),
                      ),
                    ),
                    const SizedBox(width: 10),
                    Expanded(
                      child: FilledButton(
                        onPressed: () {
                          final t = titleCtrl.text.trim();
                          if (t.isEmpty) return;
                          Navigator.of(ctx).pop((
                            title: t,
                            nextStep: stepCtrl.text.trim(),
                            category: selectedCat,
                            launchNow: true,
                          ));
                        },
                        child: Text(isZh ? '保存并去执行' : 'Save & run'),
                      ),
                    ),
                  ],
                ),
              ],
            ),
          ),
        );
      },
    );

    titleCtrl.dispose();
    stepCtrl.dispose();
    if (result == null || !mounted) return;

    final created = await ref.read(goalsProvider.notifier).addGoal(
          title: result.title,
          nextStep: result.nextStep.isEmpty
              ? (isZh ? '已加入追踪，点击即可发起 AI 拆解与推进。' : 'Added to tracking. Tap to advance.')
              : result.nextStep,
          category: result.category,
        );
    if (result.launchNow && mounted) {
      _launchPrompt(created.buildAdvancePrompt(isZh: isZh));
    }
  }

  Future<void> _openEditGoalSheet(TrackedGoal goal, bool isZh) async {
    final titleCtrl = TextEditingController(text: goal.title);
    final stepCtrl = TextEditingController(text: goal.nextStep);

    final updated = await showModalBottomSheet<({String title, String nextStep})>(
      context: context,
      isScrollControlled: true,
      useSafeArea: true,
      showDragHandle: true,
      builder: (ctx) => Padding(
        padding: EdgeInsets.fromLTRB(
          20,
          4,
          20,
          MediaQuery.of(ctx).viewInsets.bottom + 20,
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              isZh ? '编辑目标与当前进度' : 'Edit Goal & Progress',
              style: Theme.of(ctx).textTheme.titleLarge?.copyWith(
                fontWeight: FontWeight.w700,
              ),
            ),
            const SizedBox(height: 14),
            TextField(
              controller: titleCtrl,
              textInputAction: TextInputAction.next,
              decoration: InputDecoration(
                labelText: isZh ? '目标名称' : 'Goal title',
              ),
            ),
            const SizedBox(height: 12),
            TextField(
              controller: stepCtrl,
              maxLines: 3,
              decoration: InputDecoration(
                labelText: isZh ? '当前进度 / 下一步说明' : 'Current status / next step',
              ),
            ),
            const SizedBox(height: 16),
            SizedBox(
              width: double.infinity,
              child: FilledButton(
                onPressed: () {
                  final t = titleCtrl.text.trim();
                  if (t.isEmpty) return;
                  Navigator.of(ctx).pop((
                    title: t,
                    nextStep: stepCtrl.text.trim(),
                  ));
                },
                child: Text(isZh ? '保存更新' : 'Save changes'),
              ),
            ),
          ],
        ),
      ),
    );

    titleCtrl.dispose();
    stepCtrl.dispose();
    if (updated == null || !mounted) return;
    await ref.read(goalsProvider.notifier).updateGoal(
          goal.id,
          title: updated.title,
          nextStep: updated.nextStep,
        );
  }

  Future<void> _openCategoryGuidedSheet(
    GoalCategory category,
    bool isZh,
  ) async {
    HapticFeedback.selectionClick();
    final options = category.guidedOptions(isZh: isZh);
    final isDark = Theme.of(context).brightness == Brightness.dark;

    await showModalBottomSheet<void>(
      context: context,
      isScrollControlled: true,
      useSafeArea: true,
      showDragHandle: true,
      backgroundColor: isDark ? const Color(0xFF16181D) : null,
      builder: (ctx) {
        final theme = Theme.of(ctx);
        final scheme = theme.colorScheme;
        return Padding(
          padding: const EdgeInsets.fromLTRB(20, 4, 20, 24),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              // User starter bubble preview (Muse blue pill).
              Align(
                alignment: Alignment.centerRight,
                child: Container(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 16,
                    vertical: 10,
                  ),
                  decoration: BoxDecoration(
                    color: const Color(0xFF0A84FF),
                    borderRadius: BorderRadius.circular(22),
                  ),
                  child: Text(
                    category.starterPrompt(isZh: isZh),
                    style: theme.textTheme.bodyMedium?.copyWith(
                      color: Colors.white,
                      fontWeight: FontWeight.w500,
                    ),
                  ),
                ),
              ),
              const SizedBox(height: 14),
              // Assistant Muse card with dashed option list.
              Container(
                width: double.infinity,
                padding: const EdgeInsets.all(16),
                decoration: BoxDecoration(
                  color: isDark
                      ? const Color(0xFF1E2026)
                      : scheme.surfaceContainerLow,
                  borderRadius: BorderRadius.circular(20),
                ),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      category.guidedQuestion(isZh: isZh),
                      style: theme.textTheme.bodyLarge?.copyWith(
                        height: 1.45,
                        fontWeight: FontWeight.w500,
                      ),
                    ),
                    if (options.isNotEmpty) ...[
                      MuseOptionList(
                        options: options,
                        used: false,
                        selectedOption: '',
                        onSelect: (chosen) async {
                          Navigator.of(ctx).pop();
                          await ref.read(goalsProvider.notifier).addGoal(
                                title: chosen,
                                nextStep: isZh
                                    ? '已发起对话设定计划，等待确认执行节奏与检查点。'
                                    : 'Setup started in chat; awaiting schedule & checkpoints.',
                                category: category,
                              );
                          if (!mounted) return;
                          final prompt = isZh
                              ? '${category.starterPrompt(isZh: true)}：我想先往「$chosen」努力，请帮我拆解具体可追踪的行动计划和检查点。'
                              : '${category.starterPrompt(isZh: false)}: I want to focus on "$chosen" first. Please help me build a concrete, trackable plan with checkpoints.';
                          _launchPrompt(prompt);
                        },
                      ),
                    ],
                  ],
                ),
              ),
              const SizedBox(height: 14),
              Row(
                children: [
                  Expanded(
                    child: OutlinedButton.icon(
                      onPressed: () {
                        Navigator.of(ctx).pop();
                        _launchPrompt(category.starterPrompt(isZh: isZh));
                      },
                      icon: const Icon(Icons.chat_bubble_outline_rounded, size: 18),
                      label: Text(
                        isZh ? '直接发给 AI 引导设定' : 'Ask AI to guide me',
                      ),
                    ),
                  ),
                ],
              ),
            ],
          ),
        );
      },
    );
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final state = ref.watch(goalsProvider);
    final active = state.activeGoals;
    final completed = state.completedGoals;

    return Scaffold(
      backgroundColor: isDark ? const Color(0xFF0A0C10) : scheme.surface,
      appBar: AppBar(
        backgroundColor: Colors.transparent,
        surfaceTintColor: Colors.transparent,
        centerTitle: true,
        title: widget.botTitle != null && widget.botTitle!.trim().isNotEmpty
            ? Container(
                padding: const EdgeInsets.symmetric(
                  horizontal: 14,
                  vertical: 5,
                ),
                decoration: BoxDecoration(
                  color: isDark
                      ? const Color(0xFF1F232C)
                      : scheme.surfaceContainerHigh,
                  borderRadius: BorderRadius.circular(18),
                ),
                child: Text(
                  widget.botTitle!.trim(),
                  style: theme.textTheme.labelLarge?.copyWith(
                    fontWeight: FontWeight.w600,
                  ),
                ),
              )
            : null,
        actions: [
          PopupMenuButton<String>(
            tooltip: isZh ? '更多选项' : 'More',
            icon: const Icon(Icons.more_horiz_rounded),
            onSelected: (value) {
              switch (value) {
                case 'sync':
                  ref.read(goalsProvider.notifier).syncFromProfile(isZh: isZh);
                case 'profile':
                  showProfileSheet(context);
                case 'toggle_completed':
                  setState(() => _showCompleted = !_showCompleted);
              }
            },
            itemBuilder: (_) => [
              PopupMenuItem(
                value: 'sync',
                child: Text(isZh ? '从用户画像同步目标' : 'Sync goals from profile'),
              ),
              PopupMenuItem(
                value: 'profile',
                child: Text(isZh ? '查看用户画像' : 'View user profile'),
              ),
              PopupMenuItem(
                value: 'toggle_completed',
                child: Text(
                  _showCompleted
                      ? (isZh ? '隐藏已完成目标' : 'Hide completed')
                      : (isZh
                          ? '显示已完成目标 (${completed.length})'
                          : 'Show completed (${completed.length})'),
                ),
              ),
            ],
          ),
        ],
      ),
      body: RefreshIndicator(
        onRefresh: () =>
            ref.read(goalsProvider.notifier).syncFromProfile(isZh: isZh),
        child: ListView(
          padding: const EdgeInsets.fromLTRB(20, 4, 20, 36),
          children: [
            Text(
              isZh ? '目标' : 'Goals',
              style: theme.textTheme.headlineMedium?.copyWith(
                fontWeight: FontWeight.w700,
                letterSpacing: -0.4,
              ),
            ),
            const SizedBox(height: 18),

            // Section 1: 追踪 (Active Tracked Goals)
            Row(
              children: [
                const _TrackingGreenDot(),
                const SizedBox(width: 12),
                Text(
                  isZh ? '追踪' : 'Tracking',
                  style: theme.textTheme.titleMedium?.copyWith(
                    color: const Color(0xFF22C55E),
                    fontWeight: FontWeight.w700,
                  ),
                ),
                if (active.isNotEmpty) ...[
                  const SizedBox(width: 8),
                  Text(
                    '${active.length}',
                    style: theme.textTheme.labelMedium?.copyWith(
                      color: const Color(0xFF22C55E).withValues(alpha: 0.75),
                      fontWeight: FontWeight.w600,
                    ),
                  ),
                ],
                const Spacer(),
                IconButton(
                  tooltip: isZh ? '新建追踪目标' : 'Add tracked goal',
                  icon: Icon(
                    Icons.add_rounded,
                    size: 24,
                    color: isDark
                        ? Colors.white.withValues(alpha: 0.65)
                        : scheme.onSurfaceVariant,
                  ),
                  onPressed: () => _openCreateCustomGoalSheet(isZh),
                ),
              ],
            ),
            const SizedBox(height: 6),

            if (state.loading && state.goals.isEmpty)
              const Padding(
                padding: EdgeInsets.symmetric(vertical: 12),
                child: Column(
                  children: [
                    SkeletonBox(width: double.infinity, height: 64),
                    SizedBox(height: 10),
                    SkeletonBox(width: double.infinity, height: 64),
                  ],
                ),
              )
            else if (active.isEmpty)
              Padding(
                padding: const EdgeInsets.fromLTRB(4, 6, 4, 18),
                child: Text(
                  isZh
                      ? '还没有追踪中的目标。点击右上角 + 添加，或从下方分类快速设定。'
                      : 'No active tracked goals yet. Tap + above or pick a category below.',
                  style: theme.textTheme.bodyMedium?.copyWith(
                    color: isDark
                        ? Colors.white.withValues(alpha: 0.5)
                        : scheme.onSurfaceVariant,
                    height: 1.5,
                  ),
                ),
              )
            else
              for (final goal in active)
                _MuseGoalRow(
                  goal: goal,
                  isDark: isDark,
                  isZh: isZh,
                  onToggle: () {
                    HapticFeedback.selectionClick();
                    ref.read(goalsProvider.notifier).toggleCompleted(goal.id);
                  },
                  onAdvance: () =>
                      _launchPrompt(goal.buildAdvancePrompt(isZh: isZh)),
                  onEdit: () => _openEditGoalSheet(goal, isZh),
                  onDelete: () =>
                      ref.read(goalsProvider.notifier).removeGoal(goal.id),
                ),

            if (_showCompleted && completed.isNotEmpty) ...[
              const SizedBox(height: 12),
              Text(
                isZh ? '已完成 (${completed.length})' : 'Completed (${completed.length})',
                style: theme.textTheme.labelLarge?.copyWith(
                  color: isDark
                      ? Colors.white.withValues(alpha: 0.45)
                      : scheme.onSurfaceVariant,
                ),
              ),
              const SizedBox(height: 6),
              for (final goal in completed)
                _MuseGoalRow(
                  goal: goal,
                  isDark: isDark,
                  isZh: isZh,
                  onToggle: () {
                    HapticFeedback.selectionClick();
                    ref.read(goalsProvider.notifier).toggleCompleted(goal.id);
                  },
                  onAdvance: () =>
                      _launchPrompt(goal.buildAdvancePrompt(isZh: isZh)),
                  onEdit: () => _openEditGoalSheet(goal, isZh),
                  onDelete: () =>
                      ref.read(goalsProvider.notifier).removeGoal(goal.id),
                ),
            ],

            const SizedBox(height: 12),
            Divider(
              height: 1,
              thickness: 0.8,
              color: isDark
                  ? Colors.white.withValues(alpha: 0.1)
                  : scheme.outlineVariant.withValues(alpha: 0.55),
            ),
            const SizedBox(height: 22),

            // Section 2: 创建目标 (Create Goal Categories)
            Text(
              isZh ? '创建目标' : 'Create Goal',
              style: theme.textTheme.titleMedium?.copyWith(
                fontWeight: FontWeight.w700,
              ),
            ),
            const SizedBox(height: 10),
            for (final cat in kCreateGoalCategories)
              _CreateGoalCategoryRow(
                category: cat,
                isDark: isDark,
                isZh: isZh,
                onTap: () => _openCategoryGuidedSheet(cat, isZh),
              ),
          ],
        ),
      ),
    );
  }
}

/// Muse-style glowing green status indicator beside "追踪".
class _TrackingGreenDot extends StatelessWidget {
  const _TrackingGreenDot();

  @override
  Widget build(BuildContext context) {
    return Container(
      width: 24,
      height: 24,
      decoration: BoxDecoration(
        shape: BoxShape.circle,
        color: const Color(0xFF22C55E).withValues(alpha: 0.18),
      ),
      alignment: Alignment.center,
      child: Container(
        width: 8,
        height: 8,
        decoration: const BoxDecoration(
          shape: BoxShape.circle,
          color: Color(0xFF22C55E),
        ),
      ),
    );
  }
}

class _MuseGoalRow extends StatelessWidget {
  final TrackedGoal goal;
  final bool isDark;
  final bool isZh;
  final VoidCallback onToggle;
  final VoidCallback onAdvance;
  final VoidCallback onEdit;
  final VoidCallback onDelete;

  const _MuseGoalRow({
    required this.goal,
    required this.isDark,
    required this.isZh,
    required this.onToggle,
    required this.onAdvance,
    required this.onEdit,
    required this.onDelete,
  });

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final mutedText = isDark
        ? Colors.white.withValues(alpha: 0.55)
        : scheme.onSurfaceVariant;

    return InkWell(
      onTap: onAdvance,
      borderRadius: BorderRadius.circular(14),
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 12),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            // Rounded square Muse checkbox
            GestureDetector(
              behavior: HitTestBehavior.opaque,
              onTap: onToggle,
              child: Padding(
                padding: const EdgeInsets.only(top: 2, right: 14),
                child: AnimatedContainer(
                  duration: const Duration(milliseconds: 160),
                  width: 24,
                  height: 24,
                  decoration: BoxDecoration(
                    color: goal.completed
                        ? const Color(0xFF22C55E)
                        : Colors.transparent,
                    borderRadius: BorderRadius.circular(6),
                    border: Border.all(
                      color: goal.completed
                          ? const Color(0xFF22C55E)
                          : (isDark
                                ? Colors.white.withValues(alpha: 0.4)
                                : scheme.outline),
                      width: 1.6,
                    ),
                  ),
                  child: goal.completed
                      ? const Icon(
                          Icons.check_rounded,
                          size: 16,
                          color: Colors.white,
                        )
                      : null,
                ),
              ),
            ),
            // Title + 2-line execution status
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    goal.title,
                    style: theme.textTheme.titleMedium?.copyWith(
                      fontSize: 16,
                      fontWeight: FontWeight.w600,
                      height: 1.32,
                      decoration: goal.completed
                          ? TextDecoration.lineThrough
                          : null,
                      color: goal.completed ? mutedText : null,
                    ),
                  ),
                  if (goal.nextStep.trim().isNotEmpty) ...[
                    const SizedBox(height: 5),
                    Text(
                      goal.nextStep,
                      maxLines: 3,
                      overflow: TextOverflow.ellipsis,
                      style: theme.textTheme.bodyMedium?.copyWith(
                        fontSize: 14,
                        height: 1.48,
                        color: mutedText,
                      ),
                    ),
                  ],
                ],
              ),
            ),
            // Right-side ⋮ action menu
            PopupMenuButton<String>(
              padding: EdgeInsets.zero,
              icon: Icon(
                Icons.more_vert_rounded,
                size: 20,
                color: isDark
                    ? Colors.white.withValues(alpha: 0.5)
                    : scheme.onSurfaceVariant,
              ),
              onSelected: (value) {
                switch (value) {
                  case 'advance':
                    onAdvance();
                  case 'edit':
                    onEdit();
                  case 'toggle':
                    onToggle();
                  case 'delete':
                    onDelete();
                }
              },
              itemBuilder: (_) => [
                PopupMenuItem(
                  value: 'advance',
                  child: Text(isZh ? '去对话继续推进' : 'Continue in chat'),
                ),
                PopupMenuItem(
                  value: 'edit',
                  child: Text(isZh ? '编辑进度说明' : 'Edit status'),
                ),
                PopupMenuItem(
                  value: 'toggle',
                  child: Text(
                    goal.completed
                        ? (isZh ? '恢复追踪' : 'Resume tracking')
                        : (isZh ? '标记已完成' : 'Mark completed'),
                  ),
                ),
                PopupMenuItem(
                  value: 'delete',
                  child: Text(
                    isZh ? '删除目标' : 'Delete goal',
                    style: TextStyle(color: scheme.error),
                  ),
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

class _CreateGoalCategoryRow extends StatelessWidget {
  final GoalCategory category;
  final bool isDark;
  final bool isZh;
  final VoidCallback onTap;

  const _CreateGoalCategoryRow({
    required this.category,
    required this.isDark,
    required this.isZh,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final iconColor = isDark
        ? Colors.white.withValues(alpha: 0.52)
        : scheme.onSurfaceVariant;

    return InkWell(
      onTap: onTap,
      borderRadius: BorderRadius.circular(12),
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 15, horizontal: 2),
        child: Row(
          children: [
            Icon(category.icon, size: 22, color: iconColor),
            const SizedBox(width: 16),
            Expanded(
              child: Text(
                category.label(isZh: isZh),
                style: theme.textTheme.titleMedium?.copyWith(
                  fontSize: 16,
                  fontWeight: FontWeight.w500,
                ),
              ),
            ),
            Icon(Icons.add_rounded, size: 22, color: iconColor),
          ],
        ),
      ),
    );
  }
}
