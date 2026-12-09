import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../core/locale.dart';
import '../../core/theme.dart';
import '../../core/ui_kit.dart';
import '../bots/widgets.dart' show runStatusColor;
import 'bubao_api.dart';

/// 状态页顶上那张卡：布宝现在有几件在跑。
///
/// 它是入口，也是角标：角标上的数字就是板面上的数字，用户不用点进去就知道
/// 有没有活在跑。
class BubaoSummaryCard extends ConsumerWidget {
  const BubaoSummaryCard({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final state = ref.watch(bubaoStatusProvider);
    final status = state.asData?.value;
    final available = status != null && status.available;
    final running = available ? status.running : 0;
    // 「读不到」和「还没报过」是两回事：读不到是手机连不上 Hub，还没报过是
    // 电脑上那台还没报。混成一句会让人以为活已经跑完了。
    final subtitle = state.hasError
        ? context.S.bubaoUnavailable
        : (available
              ? context.S.bubaoRunning(running)
              : context.S.bubaoNotReported);
    return Card(
      margin: const EdgeInsets.fromLTRB(
        AppSpacing.lg,
        AppSpacing.xs,
        AppSpacing.lg,
        0,
      ),
      child: ListTile(
        leading: const Icon(Icons.pets_outlined),
        title: Text(context.S.bubaoEntryLabel),
        subtitle: Text(subtitle),
        trailing: running > 0
            ? AppBadge(
                label: '$running',
                color: runStatusColor('running'),
                solid: true,
              )
            : const Icon(Icons.chevron_right),
        onTap: () => context.push('/bubao'),
      ),
    );
  }
}
