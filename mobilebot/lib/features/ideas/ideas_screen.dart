import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../core/theme.dart';
import '../../core/ui_kit.dart' show SkeletonList;
import '../account/profile_sheet.dart';
import 'idea_generator.dart';

/// Muse-style "点子" (Ideas) screen powered by the user's Hub-synced profile.
///
/// When [onPickPrompt] is supplied (e.g. opened from a Bot chat screen),
/// tapping an idea invokes [onPickPrompt] and pops back to that chat; otherwise
/// it stages the prompt into [pendingIdeaPromptProvider] and navigates to
/// `/assistant`.
class IdeasScreen extends ConsumerStatefulWidget {
  final ValueChanged<String>? onPickPrompt;
  final String? botTitle;

  const IdeasScreen({
    super.key,
    this.onPickPrompt,
    this.botTitle,
  });

  @override
  ConsumerState<IdeasScreen> createState() => _IdeasScreenState();
}

class _IdeasScreenState extends ConsumerState<IdeasScreen> {
  IdeaCategory? _filter;

  void _launchIdea(ProfileIdea idea) {
    HapticFeedback.selectionClick();
    if (widget.onPickPrompt != null) {
      Navigator.of(context).pop();
      widget.onPickPrompt!(idea.prompt);
      return;
    }
    ref.read(pendingIdeaPromptProvider.notifier).state = idea.prompt;
    context.push('/assistant');
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final asyncBundle = ref.watch(profileIdeasProvider);

    return Scaffold(
      backgroundColor: isDark ? AppTheme.canvasDark : scheme.surface,
      appBar: AppBar(
        backgroundColor: Colors.transparent,
        surfaceTintColor: Colors.transparent,
        title: widget.botTitle != null && widget.botTitle!.trim().isNotEmpty
            ? Container(
                padding: const EdgeInsets.symmetric(
                  horizontal: 12,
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
        centerTitle: true,
        actions: [
          IconButton(
            tooltip: isZh ? '查看用户画像' : 'User Profile',
            icon: const Icon(Icons.person_search_outlined),
            onPressed: () => showProfileSheet(context),
          ),
          IconButton(
            tooltip: isZh ? '刷新点子' : 'Refresh ideas',
            icon: const Icon(Icons.refresh_rounded),
            onPressed: () {
              HapticFeedback.selectionClick();
              ref.invalidate(profileIdeasProvider);
            },
          ),
        ],
      ),
      body: RefreshIndicator(
        onRefresh: () async {
          ref.invalidate(profileIdeasProvider);
          await ref.read(profileIdeasProvider.future);
        },
        child: asyncBundle.when(
          loading: () => const SkeletonList(itemCount: 4, itemHeight: 112),
          error: (_, __) => _buildContent(
            context,
            generateIdeasFromProfile(const {}, isZh: isZh),
            isZh: isZh,
          ),
          data: (bundle) => _buildContent(context, bundle, isZh: isZh),
        ),
      ),
    );
  }

  Widget _buildContent(
    BuildContext context,
    ProfileIdeasBundle bundle, {
    required bool isZh,
  }) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;

    final visibleIdeas = _filter == null
        ? bundle.ideas
        : bundle.ideas.where((i) => i.category == _filter).toList();

    return ListView(
      padding: const EdgeInsets.fromLTRB(20, 4, 20, 32),
      children: [
        Text(
          isZh ? '点子' : 'Ideas',
          style: theme.textTheme.headlineMedium?.copyWith(
            fontWeight: FontWeight.w800,
            letterSpacing: -0.5,
          ),
        ),
        const SizedBox(height: 10),
        // Profile grounding banner (tap to inspect/manage user profile)
        InkWell(
          onTap: () => showProfileSheet(context),
          borderRadius: BorderRadius.circular(14),
          child: Container(
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
            decoration: BoxDecoration(
              color: isDark
                  ? const Color(0xFF161922)
                  : scheme.surfaceContainerLow,
              borderRadius: BorderRadius.circular(14),
              border: Border.all(
                color: scheme.outlineVariant.withValues(
                  alpha: isDark ? 0.35 : 0.7,
                ),
                width: 0.85,
              ),
            ),
            child: Row(
              children: [
                Icon(
                  bundle.hasProfile
                      ? Icons.auto_awesome_rounded
                      : Icons.lightbulb_outline_rounded,
                  size: 18,
                  color: scheme.primary,
                ),
                const SizedBox(width: 10),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        bundle.hasProfile
                            ? (isZh
                                ? '已结合你的用户画像（${bundle.activeDimensionCount} 项维度）为你定制'
                                : 'Tailored from ${bundle.activeDimensionCount} profile dimensions')
                            : (isZh
                                ? '开启桌面端对话后，点子将自动结合你的用户画像定制'
                                : 'Ideas automatically personalize as your profile grows'),
                        style: theme.textTheme.labelMedium?.copyWith(
                          fontWeight: FontWeight.w600,
                          color: scheme.onSurface,
                        ),
                      ),
                      if (bundle.profileTags.isNotEmpty) ...[
                        const SizedBox(height: 3),
                        Text(
                          bundle.profileTags.join(' · '),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: theme.textTheme.labelSmall?.copyWith(
                            color: scheme.onSurfaceVariant,
                          ),
                        ),
                      ],
                    ],
                  ),
                ),
                Icon(
                  Icons.chevron_right_rounded,
                  size: 18,
                  color: scheme.onSurfaceVariant,
                ),
              ],
            ),
          ),
        ),
        const SizedBox(height: 14),
        SingleChildScrollView(
          scrollDirection: Axis.horizontal,
          child: Row(
            children: [
              for (final entry in <(IdeaCategory?, String)>[
                (null, isZh ? '全部' : 'All'),
                if (bundle.hasProfile)
                  (IdeaCategory.personalized, isZh ? '为你定制' : 'For You'),
                (IdeaCategory.automation, isZh ? '效率自动化' : 'Automation'),
                (IdeaCategory.daily, isZh ? '日常与探索' : 'Explore'),
              ])
                Padding(
                  padding: const EdgeInsets.only(right: 8),
                  child: ChoiceChip(
                    label: Text(entry.$2),
                    selected: _filter == entry.$1,
                    onSelected: (_) => setState(() => _filter = entry.$1),
                  ),
                ),
            ],
          ),
        ),
        const SizedBox(height: 8),
        for (var i = 0; i < visibleIdeas.length; i++) ...[
          if (i > 0)
            Divider(
              height: 1,
              thickness: 0.7,
              color: scheme.outlineVariant.withValues(
                alpha: isDark ? 0.28 : 0.6,
              ),
            ),
          _MuseIdeaRow(
            idea: visibleIdeas[i],
            onTap: () => _launchIdea(visibleIdeas[i]),
          ),
        ],
      ],
    );
  }
}

class _MuseIdeaRow extends StatelessWidget {
  final ProfileIdea idea;
  final VoidCallback onTap;

  const _MuseIdeaRow({
    required this.idea,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;

    return InkWell(
      onTap: onTap,
      borderRadius: BorderRadius.circular(14),
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 18, horizontal: 4),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Container(
              width: 44,
              height: 44,
              decoration: BoxDecoration(
                color: idea.accentColor.withValues(alpha: isDark ? 0.16 : 0.12),
                borderRadius: BorderRadius.circular(14),
              ),
              child: Icon(
                idea.icon,
                size: 23,
                color: idea.accentColor,
              ),
            ),
            const SizedBox(width: 16),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    idea.title,
                    style: theme.textTheme.titleMedium?.copyWith(
                      fontWeight: FontWeight.w700,
                      height: 1.38,
                      fontSize: 16,
                    ),
                  ),
                  const SizedBox(height: 6),
                  Text(
                    idea.description,
                    style: theme.textTheme.bodyMedium?.copyWith(
                      color: scheme.onSurfaceVariant,
                      height: 1.48,
                      fontSize: 13.5,
                    ),
                  ),
                  if (idea.isPersonalized) ...[
                    const SizedBox(height: 8),
                    Container(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 8,
                        vertical: 3,
                      ),
                      decoration: BoxDecoration(
                        color: idea.accentColor.withValues(
                          alpha: isDark ? 0.14 : 0.1,
                        ),
                        borderRadius: BorderRadius.circular(8),
                      ),
                      child: Text(
                        '来自画像 · ${idea.sourceDimensionLabel}',
                        style: theme.textTheme.labelSmall?.copyWith(
                          color: idea.accentColor,
                          fontWeight: FontWeight.w600,
                          fontSize: 11,
                        ),
                      ),
                    ),
                  ],
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}
