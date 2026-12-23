import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../shared/theme.dart';
import '../account/account_agent_status_card.dart';

/// Quick slash-command entry matching MacLaw GUI's expert/workflow presets and
/// installed Hub agent skills.
class AssistantSlashCommand {
  final String command;
  final String title;
  final String description;
  final String promptPrefix;
  final IconData icon;
  final bool isSkill;

  const AssistantSlashCommand({
    required this.command,
    required this.title,
    required this.description,
    required this.promptPrefix,
    required this.icon,
    this.isSkill = false,
  });
}

const List<AssistantSlashCommand> defaultAssistantSlashCommands = [
  AssistantSlashCommand(
    command: '/review',
    title: '代码与架构审查',
    description: '按专业标准审查代码风险、边界与性能瓶颈',
    promptPrefix: '请作为资深架构师审查以下代码或变更，重点指出安全风险、边界问题与优化建议：\n',
    icon: Icons.code_rounded,
  ),
  AssistantSlashCommand(
    command: '/debug',
    title: '远程故障排查',
    description: '分析报错日志、定位根因并给出安全命令草案',
    promptPrefix: '请帮我排查以下故障日志，先给出可能根因，再提供只读排查命令草案：\n',
    icon: Icons.terminal_rounded,
  ),
  AssistantSlashCommand(
    command: '/doc',
    title: '结构化文档起草',
    description: '生成方案、周报、PRD 或纪要草稿并可导出',
    promptPrefix: '请帮我起草一份结构清晰的专业文档，主题如下：\n',
    icon: Icons.description_outlined,
  ),
  AssistantSlashCommand(
    command: '/summary',
    title: '会议与长文纪要',
    description: '提炼结论、待办事项、负责人与时间节点',
    promptPrefix: '请将以下内容整理为结构化纪要（核心结论、关键决议、待办清单）：\n',
    icon: Icons.summarize_outlined,
  ),
  AssistantSlashCommand(
    command: '/research',
    title: '联网核查与对比',
    description: '检索最新资料并输出带依据的对比结论',
    promptPrefix: '请联网核查并对比以下主题的最新信息，给出关键数据与结论：\n',
    icon: Icons.travel_explore_outlined,
  ),
  AssistantSlashCommand(
    command: '/server',
    title: '服务器健康巡检',
    description: '生成 CPU、内存、磁盘与核心服务巡检清单',
    promptPrefix: '请为我生成一套只读 Linux 服务器健康巡检命令与异常判别标准，目标环境：\n',
    icon: Icons.dns_outlined,
  ),
];

/// Inline floating slash-command palette displayed above the assistant composer
/// whenever the user starts typing `/...`.
class AssistantSlashCommandBar extends ConsumerWidget {
  final String inputText;
  final ValueChanged<AssistantSlashCommand> onSelect;

  const AssistantSlashCommandBar({
    super.key,
    required this.inputText,
    required this.onSelect,
  });

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final trimmed = inputText.trimLeft();
    if (!trimmed.startsWith('/') || trimmed.contains('\n')) {
      return const SizedBox.shrink();
    }
    final firstToken = trimmed.split(RegExp(r'\s+')).first.toLowerCase();
    // Hide once the user has already typed a space after the slash command.
    if (trimmed.contains(' ')) return const SizedBox.shrink();

    final skills = ref.watch(accountSkillsProvider).valueOrNull;
    final allCommands = <AssistantSlashCommand>[
      ...defaultAssistantSlashCommands,
      if (skills != null)
        for (final skill in skills.skills.take(8))
          AssistantSlashCommand(
            command: '/${skill.name.trim().replaceAll(' ', '_')}',
            title: skill.name,
            description: skill.description.isNotEmpty
                ? skill.description
                : 'Hub 已安装技能（${skill.type}）',
            promptPrefix: '请使用技能「${skill.name}」帮我处理：\n',
            icon: Icons.auto_awesome_outlined,
            isSkill: true,
          ),
    ];

    final matches = allCommands.where((item) {
      if (firstToken == '/') return true;
      return item.command.toLowerCase().contains(firstToken) ||
          item.title.toLowerCase().contains(firstToken.substring(1));
    }).take(6).toList();

    if (matches.isEmpty) return const SizedBox.shrink();

    final scheme = Theme.of(context).colorScheme;
    final text = Theme.of(context).textTheme;
    final dark = Theme.of(context).brightness == Brightness.dark;

    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 0, 12, 6),
      child: Material(
        color: dark ? MaClawColors.darkCard : MaClawColors.lightCard,
        borderRadius: BorderRadius.circular(MaClawColors.radiusMd),
        elevation: 2,
        shadowColor: Colors.black.withValues(alpha: 0.08),
        child: DecoratedBox(
          decoration: BoxDecoration(
            borderRadius: BorderRadius.circular(MaClawColors.radiusMd),
            border: Border.all(color: scheme.outlineVariant, width: 0.85),
          ),
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxHeight: 220),
            child: ListView.separated(
              shrinkWrap: true,
              padding: const EdgeInsets.symmetric(vertical: 4),
              itemCount: matches.length,
              separatorBuilder: (_, __) => Divider(
                height: 1,
                color: scheme.outlineVariant.withValues(alpha: 0.5),
              ),
              itemBuilder: (context, index) {
                final item = matches[index];
                return InkWell(
                  onTap: () => onSelect(item),
                  child: Padding(
                    padding: const EdgeInsets.symmetric(
                      horizontal: 12,
                      vertical: 8,
                    ),
                    child: Row(
                      children: [
                        Icon(
                          item.icon,
                          size: 17,
                          color: item.isSkill
                              ? MaClawColors.success
                              : scheme.primary,
                        ),
                        const SizedBox(width: 10),
                        Expanded(
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Row(
                                children: [
                                  Text(
                                    item.command,
                                    style: text.labelLarge?.copyWith(
                                      color: scheme.primary,
                                      fontFamily: 'monospace',
                                      fontWeight: FontWeight.w700,
                                    ),
                                  ),
                                  const SizedBox(width: 8),
                                  Expanded(
                                    child: Text(
                                      item.title,
                                      maxLines: 1,
                                      overflow: TextOverflow.ellipsis,
                                      style: text.labelLarge?.copyWith(
                                        fontWeight: FontWeight.w600,
                                      ),
                                    ),
                                  ),
                                ],
                              ),
                              Text(
                                item.description,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: text.bodySmall?.copyWith(
                                  color: scheme.onSurfaceVariant,
                                ),
                              ),
                            ],
                          ),
                        ),
                      ],
                    ),
                  ),
                );
              },
            ),
          ),
        ),
      ),
    );
  }
}
