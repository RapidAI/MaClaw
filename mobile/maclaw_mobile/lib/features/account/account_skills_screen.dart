import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../shared/surface.dart';
import '../../shared/theme.dart';
import '../auth/session_controller.dart';
import 'account_agent_status_card.dart';

/// Read-only list of skills available to the Hub mobile full agent,
/// with search and category filtering inspired by MacLaw GUI.
class AccountSkillsScreen extends ConsumerStatefulWidget {
  const AccountSkillsScreen({super.key});

  @override
  ConsumerState<AccountSkillsScreen> createState() =>
      _AccountSkillsScreenState();
}

class _AccountSkillsScreenState extends ConsumerState<AccountSkillsScreen> {
  final _searchController = TextEditingController();
  String _query = '';
  String _selectedType = 'all';

  @override
  void dispose() {
    _searchController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final skills = ref.watch(accountSkillsProvider);
    final scheme = Theme.of(context).colorScheme;
    final text = Theme.of(context).textTheme;
    return ScreenScaffold(
      title: 'Agent 技能',
      subtitle: 'Hub 官方助手可用的技能（含市场种子）。重活由 Hub 执行。',
      trailing: IconButton.filledTonal(
        tooltip: '刷新',
        onPressed: () => ref.invalidate(accountSkillsProvider),
        icon: const Icon(Icons.refresh),
      ),
      children: [
        skills.when(
          data: (list) {
            if (list == null) {
              return const Card(
                child: ListTile(
                  title: Text('无法加载技能'),
                  subtitle: Text('请确认已登录且 Hub 已启用官方 Agent。'),
                ),
              );
            }
            if (list.skills.isEmpty) {
              return Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  const StatusBanner(
                    tone: StatusTone.info,
                    icon: Icons.info_outline,
                    message:
                        '当前没有已安装技能。可从 Hub 技能种子目录重新同步，或通过助手 manage_skill 安装。',
                  ),
                  const SizedBox(height: 12),
                  FilledButton.tonalIcon(
                    onPressed: () => _reseed(context, ref),
                    icon: const Icon(Icons.cloud_sync_outlined),
                    label: const Text('重新同步种子技能'),
                  ),
                ],
              );
            }

            final types = <String>{
              for (final s in list.skills)
                if (s.type.trim().isNotEmpty) s.type.trim(),
            }.toList()
              ..sort();
            final activeCount = list.skills
                .where(
                  (s) =>
                      s.status.toLowerCase() == 'active' ||
                      s.status.toLowerCase() == 'enabled',
                )
                .length;
            final totalSteps =
                list.skills.fold<int>(0, (sum, s) => sum + s.stepCount);

            final q = _query.trim().toLowerCase();
            final filtered = list.skills.where((s) {
              if (_selectedType != 'all' && s.type.trim() != _selectedType) {
                return false;
              }
              if (q.isEmpty) return true;
              return s.name.toLowerCase().contains(q) ||
                  s.description.toLowerCase().contains(q) ||
                  s.type.toLowerCase().contains(q);
            }).toList();

            return Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Row(
                  children: [
                    Expanded(
                      child: MetricKpiTile(
                        icon: Icons.auto_awesome_outlined,
                        label: '已安装技能',
                        value: '${list.count}',
                      ),
                    ),
                    const SizedBox(width: 8),
                    Expanded(
                      child: MetricKpiTile(
                        icon: Icons.check_circle_outline,
                        label: '已启用',
                        value: '$activeCount',
                        accent: MaClawColors.success,
                      ),
                    ),
                    const SizedBox(width: 8),
                    Expanded(
                      child: MetricKpiTile(
                        icon: Icons.account_tree_outlined,
                        label: '总步骤数',
                        value: '$totalSteps',
                      ),
                    ),
                  ],
                ),
                const SizedBox(height: 12),
                TextField(
                  controller: _searchController,
                  onChanged: (value) => setState(() => _query = value),
                  decoration: InputDecoration(
                    hintText: '搜索技能名称、类型或描述…',
                    prefixIcon: const Icon(Icons.search, size: 20),
                    suffixIcon: _query.isNotEmpty
                        ? IconButton(
                            tooltip: '清空搜索',
                            onPressed: () {
                              _searchController.clear();
                              setState(() => _query = '');
                            },
                            icon: const Icon(Icons.close, size: 18),
                          )
                        : null,
                    isDense: true,
                  ),
                ),
                if (types.length > 1) ...[
                  const SizedBox(height: 10),
                  SingleChildScrollView(
                    scrollDirection: Axis.horizontal,
                    child: Row(
                      children: [
                        Padding(
                          padding: const EdgeInsets.only(right: 8),
                          child: FilterChip(
                            label: Text('全部 (${list.skills.length})'),
                            selected: _selectedType == 'all',
                            onSelected: (_) =>
                                setState(() => _selectedType = 'all'),
                          ),
                        ),
                        for (final type in types)
                          Padding(
                            padding: const EdgeInsets.only(right: 8),
                            child: FilterChip(
                              label: Text(type),
                              selected: _selectedType == type,
                              onSelected: (_) =>
                                  setState(() => _selectedType = type),
                            ),
                          ),
                      ],
                    ),
                  ),
                ],
                const SizedBox(height: 12),
                SettingsSectionHeader(
                  title: '技能清单（${filtered.length}/${list.skills.length}）',
                ),
                if (filtered.isEmpty)
                  const EmptyStatePanel(
                    icon: Icons.search_off_outlined,
                    title: '没有匹配的技能',
                    message: '尝试清除搜索关键词或切换分类筛选。',
                  ),
                for (final skill in filtered) ...[
                  Card(
                    child: Padding(
                      padding: const EdgeInsets.all(14),
                      child: Row(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          DecoratedBox(
                            decoration: BoxDecoration(
                              color: scheme.primaryContainer
                                  .withValues(alpha: 0.65),
                              borderRadius: BorderRadius.circular(10),
                            ),
                            child: Padding(
                              padding: const EdgeInsets.all(8),
                              child: Icon(
                                Icons.auto_awesome_outlined,
                                size: 18,
                                color: scheme.primary,
                              ),
                            ),
                          ),
                          const SizedBox(width: 12),
                          Expanded(
                            child: Column(
                              crossAxisAlignment: CrossAxisAlignment.start,
                              children: [
                                Row(
                                  children: [
                                    Expanded(
                                      child: Text(
                                        skill.name,
                                        style: text.titleSmall?.copyWith(
                                          fontWeight: FontWeight.w600,
                                        ),
                                      ),
                                    ),
                                    Container(
                                      padding: const EdgeInsets.symmetric(
                                        horizontal: 8,
                                        vertical: 2,
                                      ),
                                      decoration: BoxDecoration(
                                        color: (skill.status.toLowerCase() ==
                                                    'active' ||
                                                skill.status.toLowerCase() ==
                                                    'enabled')
                                            ? MaClawColors.success
                                                .withValues(alpha: 0.12)
                                            : scheme.surfaceContainerHighest,
                                        borderRadius: BorderRadius.circular(10),
                                      ),
                                      child: Text(
                                        skill.status,
                                        style: text.labelSmall?.copyWith(
                                          color: (skill.status.toLowerCase() ==
                                                      'active' ||
                                                  skill.status.toLowerCase() ==
                                                      'enabled')
                                              ? MaClawColors.success
                                              : scheme.onSurfaceVariant,
                                          fontWeight: FontWeight.w600,
                                        ),
                                      ),
                                    ),
                                  ],
                                ),
                                if (skill.description.isNotEmpty) ...[
                                  const SizedBox(height: 4),
                                  Text(
                                    skill.description,
                                    style: text.bodySmall?.copyWith(
                                      color: scheme.onSurfaceVariant,
                                      height: 1.4,
                                    ),
                                  ),
                                ],
                                const SizedBox(height: 6),
                                Wrap(
                                  spacing: 8,
                                  runSpacing: 4,
                                  children: [
                                    Text(
                                      skill.type,
                                      style: text.labelSmall?.copyWith(
                                        color: scheme.primary,
                                        fontWeight: FontWeight.w500,
                                      ),
                                    ),
                                    if (skill.version.isNotEmpty)
                                      Text(
                                        'v${skill.version}',
                                        style: text.labelSmall?.copyWith(
                                          color: scheme.onSurfaceVariant,
                                        ),
                                      ),
                                    if (skill.stepCount > 0)
                                      Text(
                                        '${skill.stepCount} 步',
                                        style: text.labelSmall?.copyWith(
                                          color: scheme.onSurfaceVariant,
                                        ),
                                      ),
                                  ],
                                ),
                              ],
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                  const SizedBox(height: 8),
                ],
                const SizedBox(height: 8),
                OutlinedButton.icon(
                  onPressed: () => _reseed(context, ref),
                  icon: const Icon(Icons.cloud_sync_outlined),
                  label: const Text('重新同步种子技能'),
                ),
              ],
            );
          },
          loading: () => const LoadingCard(label: '加载技能列表…'),
          error: (error, _) => Card(
            child: ListTile(
              leading: const Icon(Icons.error_outline),
              title: const Text('技能列表加载失败'),
              subtitle: Text('$error'),
            ),
          ),
        ),
      ],
    );
  }

  Future<void> _reseed(BuildContext context, WidgetRef ref) async {
    final client = ref.read(apiClientProvider);
    if (client == null) return;
    final messenger = ScaffoldMessenger.of(context);
    try {
      final list = await client.reseedAgentSkills();
      ref.invalidate(accountSkillsProvider);
      messenger.showSnackBar(
        SnackBar(content: Text('已同步，当前技能 ${list.count} 个')),
      );
    } on Object catch (error) {
      messenger.showSnackBar(
        SnackBar(content: Text('同步失败：$error')),
      );
    }
  }
}
