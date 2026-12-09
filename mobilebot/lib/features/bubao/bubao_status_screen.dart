import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../core/locale.dart';
import '../../core/mobile_realtime.dart';
import '../../core/theme.dart';
import '../../core/ui_kit.dart';
import '../bots/widgets.dart' show runStatusColor;
import '../cloud/cloud_models.dart' show cloudTaskIdKey, cloudTaskInstanceKey;
import 'bubao_api.dart';
import 'bubao_models.dart';

/// 布宝的板面摘要 —— 手机上那一份（只读）。
///
/// 这一页只回答一件事：布宝现在在跑什么、跑到哪了。它不能插需求、不能停
/// 任务 —— 那是桌面端的活。
class BubaoStatusScreen extends ConsumerStatefulWidget {
  const BubaoStatusScreen({super.key});

  @override
  ConsumerState<BubaoStatusScreen> createState() => _BubaoStatusScreenState();
}

class _BubaoStatusScreenState extends ConsumerState<BubaoStatusScreen> {
  Timer? _poll;

  @override
  void initState() {
    super.initState();
    // The Hub's push channel: it says when the board moved, so the phone does
    // not have to ask every second.
    ref.read(mobileRealtimeProvider)?.start();
    // The channel is shared with the assistant page, and that page closes it
    // when it has nothing to wait for. A light poll keeps the numbers honest
    // even then.
    _poll = Timer.periodic(const Duration(seconds: 10), (_) {
      unawaited(ref.read(bubaoStatusProvider.notifier).refresh());
    });
  }

  @override
  void dispose() {
    _poll?.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final status = ref.watch(bubaoStatusProvider);
    return Scaffold(
      appBar: AppBar(title: Text(context.S.bubaoTitle)),
      body: RefreshIndicator(
        onRefresh: () => ref.read(bubaoStatusProvider.notifier).refresh(),
        child: status.when(
          loading: () => const _BubaoList(children: [AppLoading()]),
          error: (error, _) => _BubaoList(
            children: [
              EmptyState(
                icon: Icons.cloud_off_outlined,
                title: context.S.bubaoUnavailable,
              ),
            ],
          ),
          data: (snapshot) => _BubaoBody(status: snapshot),
        ),
      ),
    );
  }
}

/// 板面摘要本身：一行件数 + 每件活一行。
class _BubaoBody extends StatelessWidget {
  final BubaoStatus status;

  const _BubaoBody({required this.status});

  @override
  Widget build(BuildContext context) {
    if (!status.available) {
      return _BubaoList(
        children: [
          EmptyState(
            icon: Icons.cloud_off_outlined,
            title: context.S.bubaoNotReported,
          ),
        ],
      );
    }
    final tasks = status.tasks;
    // 件数说的是**全部**在盯的活，列出来的最多 20 件 —— 两者对不上时
    // 得说清楚还有几件没列，不能让人以为板上就是全部。
    final hidden =
        status.running + status.waiting + status.settled - tasks.length;
    return _BubaoList(
      children: [
        _BubaoCounts(status: status),
        if (tasks.isEmpty)
          EmptyState(
            icon: Icons.inbox_outlined,
            title: context.S.bubaoEmpty,
          )
        else
          ...tasks.map((task) => _BubaoTaskRow(task: task)),
        if (hidden > 0) _BubaoMore(count: hidden),
        _BubaoFreshness(status: status),
      ],
    );
  }
}

/// 三个数：在跑、等人、已结束。
class _BubaoCounts extends StatelessWidget {
  final BubaoStatus status;

  const _BubaoCounts({required this.status});

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.only(bottom: AppSpacing.sm),
      child: Wrap(
        spacing: AppSpacing.xs,
        runSpacing: AppSpacing.xs,
        children: [
          StateChip(
            label: context.S.bubaoRunning(status.running),
            color: runStatusColor('running'),
          ),
          StateChip(
            label: context.S.bubaoWaiting(status.waiting),
            color: runStatusColor('waiting'),
          ),
          StateChip(
            label: context.S.bubaoSettled(status.settled),
            color: runStatusColor('completed'),
          ),
        ],
      ),
    );
  }
}

/// 件数比列出来的多：说清楚还有几件没列。
class _BubaoMore extends StatelessWidget {
  const _BubaoMore({required this.count});

  final int count;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Padding(
      padding: const EdgeInsets.only(bottom: AppSpacing.sm),
      child: Text(
        context.S.bubaoMore(count),
        style: theme.textTheme.bodySmall,
      ),
    );
  }
}

/// 这份板面有多新。
///
/// 桌面端每 10 秒推一次；几分钟没动，说明那台电脑已经不报了 —— 手机上
/// 得说清楚，不能让人以为那些数字是此刻的。
class _BubaoFreshness extends StatelessWidget {
  const _BubaoFreshness({required this.status});

  final BubaoStatus status;

  /// 超过这个时长没更新，就当桌面端已经不报了。
  static const staleAfter = Duration(minutes: 5);

  @override
  Widget build(BuildContext context) {
    final stamp = status.updatedAt;
    if (stamp == null) {
      return const SizedBox.shrink();
    }
    final theme = Theme.of(context);
    final stale = DateTime.now().difference(stamp) > staleAfter;
    return Padding(
      padding: const EdgeInsets.only(bottom: AppSpacing.sm),
      child: Text(
        stale
            ? context.S.bubaoBoardStale
            : context.S.bubaoUpdatedAt(_bubaoStamp(stamp)),
        style: theme.textTheme.bodySmall,
      ),
    );
  }
}

/// 一句话的时间：几月几号几点。
String _bubaoStamp(DateTime time) {
  final month = time.month.toString().padLeft(2, '0');
  final day = time.day.toString().padLeft(2, '0');
  final hour = time.hour.toString().padLeft(2, '0');
  final minute = time.minute.toString().padLeft(2, '0');
  return '$month-$day $hour:$minute';
}

/// 一件活：一行字 + 一枚状态角标。
class _BubaoTaskRow extends StatelessWidget {
  final BubaoTask task;

  const _BubaoTaskRow({required this.task});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final color = _bucketColor(task.bucket);
    final stamp = task.updatedAt;
    return Card(
      margin: const EdgeInsets.only(bottom: AppSpacing.xs),
      child: ListTile(
        leading: Icon(_bucketIcon(task.bucket), color: color),
        title: Text(
          task.name.isEmpty ? context.S.bubaoUnnamedTask : task.name,
          maxLines: 2,
          overflow: TextOverflow.ellipsis,
        ),
        subtitle: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            if (task.stage.isNotEmpty)
              Text(task.stage, style: theme.textTheme.bodySmall),
            if (stamp != null)
              Text(
                context.S.bubaoUpdatedAt(_stamp(stamp)),
                style: theme.textTheme.bodySmall,
              ),
          ],
        ),
        trailing: StateChip(
          label: _bucketLabel(context, task.bucket),
          color: color,
        ),
        onTap: () => _open(context),
      ),
    );
  }

  /// 点进去。
  ///
  /// 云端活有一场 Hub 侧的会话，跳过去看；本地活没有 —— 手机只读，说清楚
  /// 就行，不能假装有一个会话可以打开。
  void _open(BuildContext context) {
    if (task.hasHubSession) {
      final instance = Uri.encodeComponent(task.cloudInstance);
      final id = Uri.encodeComponent(task.cloudTask);
      context.push(
        '/cloud/task?$cloudTaskInstanceKey=$instance&$cloudTaskIdKey=$id',
      );
      return;
    }
    showModalBottomSheet<void>(
      context: context,
      builder: (context) => _BubaoTaskSheet(task: task),
    );
  }

  String _bucketLabel(BuildContext context, String bucket) {
    switch (bucket) {
      case 'running':
        return context.S.bubaoStatusRunning;
      case 'waiting':
        return context.S.bubaoStatusWaiting;
      default:
        return context.S.bubaoStatusSettled;
    }
  }

  Color _bucketColor(String bucket) {
    switch (bucket) {
      case 'running':
        return runStatusColor('running');
      case 'waiting':
        return runStatusColor('waiting');
      default:
        return runStatusColor('completed');
    }
  }

  IconData _bucketIcon(String bucket) {
    switch (bucket) {
      case 'running':
        return Icons.play_circle_outline;
      case 'waiting':
        return Icons.hourglass_empty;
      default:
        return Icons.check_circle_outline;
    }
  }

  /// 一句话的时间：几月几号几点。
  String _stamp(DateTime time) => _bubaoStamp(time);
}

/// 本地活的说明：手机上看得到它在跑，看不到细节。
class _BubaoTaskSheet extends StatelessWidget {
  final BubaoTask task;

  const _BubaoTaskSheet({required this.task});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return SafeArea(
      child: Padding(
        padding: const EdgeInsets.all(AppSpacing.lg),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              task.name.isEmpty ? context.S.bubaoUnnamedTask : task.name,
              style: theme.textTheme.titleMedium,
            ),
            if (task.stage.isNotEmpty) ...[
              const SizedBox(height: AppSpacing.xs),
              Text(task.stage, style: theme.textTheme.bodyMedium),
            ],
            const SizedBox(height: AppSpacing.sm),
            Text(
              context.S.bubaoLocalOnlyNote,
              style: theme.textTheme.bodySmall,
            ),
          ],
        ),
      ),
    );
  }
}

/// 页面骨架：一个永远能滚的列表，下拉刷新才拉得动。
class _BubaoList extends StatelessWidget {
  final List<Widget> children;

  const _BubaoList({required this.children});

  @override
  Widget build(BuildContext context) {
    return ListView(
      physics: const AlwaysScrollableScrollPhysics(),
      padding: const EdgeInsets.all(AppSpacing.lg),
      children: children,
    );
  }
}
