import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../l10n/app_strings.dart';
import '../../shared/theme.dart';
import '../bots/bots_controller.dart';
import '../digital_employees/digital_employees_controller.dart';

/// Unified Risk Approvals & Pending Confirmations card for the Tasks tab,
/// aggregating Bot confirmations and Digital Employee manual-approval tasks.
class PendingApprovalsCard extends ConsumerWidget {
  const PendingApprovalsCard({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final s = ref.watch(appStringsProvider);
    final scheme = Theme.of(context).colorScheme;
    final text = Theme.of(context).textTheme;
    final botActivity = ref.watch(botActivityProvider);
    final bots = ref.watch(botListProvider).valueOrNull ?? const [];
    final employeeTask = ref.watch(digitalEmployeeTaskProvider).valueOrNull;

    final botTitleById = {for (final b in bots) b.id: b.title};
    final items = <_ApprovalItem>[
      for (final botId in botActivity.awaitingUser)
        _ApprovalItem(
          icon: Icons.smart_toy_outlined,
          title: botTitleById[botId] ?? 'Bot',
          subtitle: s.isZh
              ? 'Bot 计划或桌面操作等待你的确认'
              : 'Bot plan or desktop action awaiting your confirmation',
          route: '/bots',
          actionLabel: s.isZh ? '去确认' : 'Review',
        ),
    ];

    if (employeeTask != null) {
      final st = employeeTask.status.toLowerCase();
      if (st.contains('confirm') ||
          st.contains('approval') ||
          st.contains('wait')) {
        final employees =
            ref.watch(digitalEmployeesProvider).valueOrNull ?? const [];
        String? matchedName;
        for (final emp in employees) {
          if (emp.id == employeeTask.employeeId) {
            matchedName = emp.name;
            break;
          }
        }
        items.add(
          _ApprovalItem(
            icon: Icons.verified_user_outlined,
            title: (matchedName != null && matchedName.isNotEmpty)
                ? matchedName
                : (employeeTask.employeeId.isNotEmpty
                    ? employeeTask.employeeId
                    : (s.isZh ? '数字员工任务' : 'Employee task')),
            subtitle: employeeTask.message.trim().isNotEmpty
                ? employeeTask.message.trim()
                : (s.isZh
                    ? '高风险操作等待人工审批'
                    : 'Action requires manual approval'),
            route: '/employees',
            actionLabel: s.isZh ? '去审批' : 'Approve',
          ),
        );
      }
    }

    if (items.isEmpty) {
      return Card(
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 11),
          child: Row(
            children: [
              const Icon(
                Icons.verified_user_outlined,
                size: 18,
                color: MaClawColors.success,
              ),
              const SizedBox(width: 10),
              Expanded(
                child: Text(
                  s.isZh
                      ? '风险审批中心：当前无待确认项，安全策略守护中'
                      : 'Risk Approvals: no pending confirmations',
                  style: text.bodySmall?.copyWith(
                    color: scheme.onSurfaceVariant,
                  ),
                ),
              ),
            ],
          ),
        ),
      );
    }

    return Card(
      child: Padding(
        padding: const EdgeInsets.all(14),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                const Icon(
                  Icons.gpp_maybe_outlined,
                  size: 18,
                  color: Color(0xFFD97706),
                ),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    s.isZh ? '待审批与人工确认' : 'Pending Approvals',
                    style: text.titleSmall?.copyWith(
                      fontWeight: FontWeight.w700,
                    ),
                  ),
                ),
                Container(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
                  decoration: BoxDecoration(
                    color: const Color(0xFFD97706).withValues(alpha: 0.14),
                    borderRadius: BorderRadius.circular(10),
                  ),
                  child: Text(
                    '${items.length}',
                    style: text.labelSmall?.copyWith(
                      color: const Color(0xFFD97706),
                      fontWeight: FontWeight.w700,
                    ),
                  ),
                ),
              ],
            ),
            const SizedBox(height: 10),
            for (var i = 0; i < items.length; i++) ...[
              if (i > 0) const Divider(height: 14),
              Row(
                children: [
                  Icon(items[i].icon, size: 18, color: scheme.primary),
                  const SizedBox(width: 10),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          items[i].title,
                          style: text.bodyMedium?.copyWith(
                            fontWeight: FontWeight.w600,
                          ),
                        ),
                        Text(
                          items[i].subtitle,
                          maxLines: 2,
                          overflow: TextOverflow.ellipsis,
                          style: text.bodySmall?.copyWith(
                            color: scheme.onSurfaceVariant,
                          ),
                        ),
                      ],
                    ),
                  ),
                  const SizedBox(width: 8),
                  FilledButton.tonal(
                    onPressed: () => context.go(items[i].route),
                    child: Text(items[i].actionLabel),
                  ),
                ],
              ),
            ],
          ],
        ),
      ),
    );
  }
}

class _ApprovalItem {
  final IconData icon;
  final String title;
  final String subtitle;
  final String route;
  final String actionLabel;

  const _ApprovalItem({
    required this.icon,
    required this.title,
    required this.subtitle,
    required this.route,
    required this.actionLabel,
  });
}
