import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'activity_rows.dart';
import 'remote_models.dart';

/// Builds a concise Codex/Muse-style tool activity summary line such as
/// `Used Run command, Edit file, and 19 more` (or Chinese equivalent).
String formatToolActivitySummary(
  List<String> toolNames, {
  bool isZh = true,
}) {
  final cleaned = [
    for (final raw in toolNames)
      if (raw.trim().isNotEmpty) raw.trim(),
  ];
  if (cleaned.isEmpty) return '';

  final uniqueLead = <String>[];
  for (final name in cleaned) {
    if (!uniqueLead.contains(name)) uniqueLead.add(name);
    if (uniqueLead.length == 2) break;
  }

  final total = cleaned.length;
  if (total == 1) {
    return isZh ? '调用了 ${uniqueLead[0]}' : 'Used ${uniqueLead[0]}';
  }
  if (uniqueLead.length == 1) {
    final rest = total - 1;
    return isZh
        ? '调用了 ${uniqueLead[0]} 等共 $total 项'
        : 'Used ${uniqueLead[0]} and $rest more';
  }
  final rest = total - 2;
  if (rest <= 0) {
    return isZh
        ? '调用了 ${uniqueLead[0]}、${uniqueLead[1]}'
        : 'Used ${uniqueLead[0]} and ${uniqueLead[1]}';
  }
  return isZh
      ? '调用了 ${uniqueLead[0]}、${uniqueLead[1]} 等共 $total 项'
      : 'Used ${uniqueLead[0]}, ${uniqueLead[1]}, and $rest more';
}

/// One live background task surfaced in the floating pill above the composer.
class CodingBackgroundTask {
  final String title;
  final String detail;
  final ToolKind kind;
  final bool running;

  const CodingBackgroundTask({
    required this.title,
    this.detail = '',
    this.kind = ToolKind.run,
    this.running = true,
  });
}

/// Extracts active background tasks from the live viewer activity rows and
/// task workflow status.
List<CodingBackgroundTask> extractBackgroundTasks({
  required RemoteTask? task,
  required List<ActivityRow> activityRows,
  bool isZh = true,
}) {
  final out = <CodingBackgroundTask>[];
  final seen = <String>{};

  for (final row in activityRows) {
    if (row.kind == ActivityRowKind.tool &&
        row.toolState == ToolState.running) {
      final title = row.toolTarget.trim().isNotEmpty
          ? row.toolTarget.trim()
          : (row.toolAction.trim().isNotEmpty
                ? row.toolAction.trim()
                : row.toolName.trim());
      if (title.isEmpty) continue;
      if (seen.add(title.toLowerCase())) {
        out.add(
          CodingBackgroundTask(
            title: title,
            detail: row.toolName.trim(),
            kind: row.toolKind,
            running: true,
          ),
        );
      }
    }
  }

  if (out.isEmpty && task != null && task.running) {
    final phase = task.activePhase.trim();
    final status = task.activeStatus.trim();
    final title = phase.isNotEmpty
        ? phase
        : (status.isNotEmpty
              ? status
              : (isZh ? '后台编程任务执行中…' : 'Background coding task running…'));
    out.add(
      CodingBackgroundTask(
        title: title,
        detail: status.isNotEmpty && status != title ? status : '',
        kind: ToolKind.run,
        running: true,
      ),
    );
  }

  return out;
}

/// 2x2 four-dot animated indicator (matches the coding session reference UI for
/// live running / reconnecting / background task states).
class FourDotPulseIndicator extends StatefulWidget {
  final Color color;
  final double size;
  final bool animate;

  const FourDotPulseIndicator({
    super.key,
    required this.color,
    this.size = 13,
    this.animate = true,
  });

  @override
  State<FourDotPulseIndicator> createState() => _FourDotPulseIndicatorState();
}

class _FourDotPulseIndicatorState extends State<FourDotPulseIndicator>
    with SingleTickerProviderStateMixin {
  late final AnimationController _ctrl;

  @override
  void initState() {
    super.initState();
    _ctrl = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 1100),
    );
    if (widget.animate) _ctrl.repeat();
  }

  @override
  void didUpdateWidget(covariant FourDotPulseIndicator oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.animate && !_ctrl.isAnimating) {
      _ctrl.repeat();
    } else if (!widget.animate && _ctrl.isAnimating) {
      _ctrl.stop();
    }
  }

  @override
  void dispose() {
    _ctrl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final dot = (widget.size - 3) / 2;
    return SizedBox(
      width: widget.size,
      height: widget.size,
      child: AnimatedBuilder(
        animation: _ctrl,
        builder: (_, _) {
          double alphaFor(int idx) {
            if (!widget.animate) return 0.7;
            final phase = (_ctrl.value * 4 - idx) % 4;
            final dist = phase.abs().clamp(0.0, 2.0);
            return (1.0 - dist * 0.35).clamp(0.28, 1.0);
          }

          Widget dotBox(int idx) => Container(
            width: dot,
            height: dot,
            decoration: BoxDecoration(
              shape: BoxShape.circle,
              color: widget.color.withValues(alpha: alphaFor(idx)),
            ),
          );

          return Column(
            mainAxisAlignment: MainAxisAlignment.spaceBetween,
            children: [
              Row(
                mainAxisAlignment: MainAxisAlignment.spaceBetween,
                children: [dotBox(0), dotBox(1)],
              ),
              Row(
                mainAxisAlignment: MainAxisAlignment.spaceBetween,
                children: [dotBox(3), dotBox(2)],
              ),
            ],
          );
        },
      ),
    );
  }
}

/// Top AppBar file/artifact count pill (`[layers] 14`).
class CodingSessionFileCountPill extends StatelessWidget {
  final int count;
  final VoidCallback onTap;

  const CodingSessionFileCountPill({
    super.key,
    required this.count,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final isDark = theme.brightness == Brightness.dark;
    final scheme = theme.colorScheme;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 8),
      child: Material(
        color: isDark ? const Color(0xFF1F2229) : scheme.surfaceContainerHigh,
        borderRadius: BorderRadius.circular(20),
        child: InkWell(
          key: const ValueKey('coding-session-files-pill'),
          onTap: onTap,
          borderRadius: BorderRadius.circular(20),
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 11, vertical: 6),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(
                  Icons.layers_outlined,
                  size: 15,
                  color: isDark ? Colors.white70 : scheme.onSurfaceVariant,
                ),
                const SizedBox(width: 5),
                Text(
                  '$count',
                  style: theme.textTheme.labelMedium?.copyWith(
                    fontWeight: FontWeight.w600,
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// Floating pill strip right above the composer showing active background tasks:
/// `:: 1 background tasks · Run Go unit tests f...  >`
class CodingBackgroundTasksBar extends StatelessWidget {
  final List<CodingBackgroundTask> tasks;
  final VoidCallback onTap;

  const CodingBackgroundTasksBar({
    super.key,
    required this.tasks,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    if (tasks.isEmpty) return const SizedBox.shrink();
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final first = tasks.first;
    final countLabel = isZh
        ? '${tasks.length} 个后台任务'
        : '${tasks.length} background ${tasks.length == 1 ? 'task' : 'tasks'}';

    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 4, 12, 6),
      child: Material(
        color: isDark ? const Color(0xFF17191F) : scheme.surfaceContainerHigh,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(22),
          side: BorderSide(
            color: isDark
                ? Colors.white.withValues(alpha: 0.1)
                : scheme.outlineVariant.withValues(alpha: 0.55),
          ),
        ),
        child: InkWell(
          key: const ValueKey('coding-background-tasks-bar'),
          onTap: onTap,
          borderRadius: BorderRadius.circular(22),
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
            child: Row(
              children: [
                FourDotPulseIndicator(
                  color: isDark ? Colors.white60 : scheme.primary,
                  size: 13,
                ),
                const SizedBox(width: 10),
                Text(
                  countLabel,
                  style: theme.textTheme.labelLarge?.copyWith(
                    fontWeight: FontWeight.w600,
                  ),
                ),
                Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 6),
                  child: Text(
                    '·',
                    style: theme.textTheme.labelLarge?.copyWith(
                      color: isDark ? Colors.white38 : scheme.onSurfaceVariant,
                    ),
                  ),
                ),
                Expanded(
                  child: Text(
                    first.title,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: theme.textTheme.bodySmall?.copyWith(
                      color: isDark
                          ? Colors.white.withValues(alpha: 0.62)
                          : scheme.onSurfaceVariant,
                    ),
                  ),
                ),
                const SizedBox(width: 6),
                Icon(
                  Icons.chevron_right_rounded,
                  size: 18,
                  color: isDark ? Colors.white54 : scheme.onSurfaceVariant,
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// Modal bottom sheet displaying all active background tasks with status and
/// optional stop/refresh actions.
Future<void> showBackgroundTasksSheet(
  BuildContext context, {
  required List<CodingBackgroundTask> tasks,
  VoidCallback? onRefresh,
  VoidCallback? onStop,
}) {
  final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
  return showModalBottomSheet<void>(
    context: context,
    useSafeArea: true,
    showDragHandle: true,
    builder: (ctx) {
      final theme = Theme.of(ctx);
      final scheme = theme.colorScheme;
      final isDark = theme.brightness == Brightness.dark;
      return Padding(
        padding: const EdgeInsets.fromLTRB(20, 4, 20, 24),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                FourDotPulseIndicator(color: scheme.primary, size: 14),
                const SizedBox(width: 10),
                Text(
                  isZh
                      ? '后台任务 (${tasks.length})'
                      : 'Background Tasks (${tasks.length})',
                  style: theme.textTheme.titleMedium?.copyWith(
                    fontWeight: FontWeight.w700,
                  ),
                ),
                const Spacer(),
                if (onRefresh != null)
                  IconButton(
                    tooltip: isZh ? '刷新状态' : 'Refresh',
                    icon: const Icon(Icons.refresh_rounded, size: 20),
                    onPressed: () {
                      Navigator.of(ctx).pop();
                      onRefresh();
                    },
                  ),
              ],
            ),
            const SizedBox(height: 10),
            for (final task in tasks)
              Container(
                margin: const EdgeInsets.only(bottom: 10),
                padding: const EdgeInsets.all(14),
                decoration: BoxDecoration(
                  color: isDark
                      ? const Color(0xFF1A1D24)
                      : scheme.surfaceContainerLow,
                  borderRadius: BorderRadius.circular(14),
                  border: Border.all(
                    color: isDark
                        ? Colors.white.withValues(alpha: 0.08)
                        : scheme.outlineVariant.withValues(alpha: 0.45),
                  ),
                ),
                child: Row(
                  children: [
                    Icon(
                      Icons.terminal_rounded,
                      size: 18,
                      color: scheme.primary,
                    ),
                    const SizedBox(width: 12),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            task.title,
                            style: theme.textTheme.bodyMedium?.copyWith(
                              fontWeight: FontWeight.w600,
                            ),
                          ),
                          if (task.detail.isNotEmpty) ...[
                            const SizedBox(height: 3),
                            Text(
                              task.detail,
                              style: theme.textTheme.bodySmall?.copyWith(
                                color: scheme.onSurfaceVariant,
                              ),
                            ),
                          ],
                        ],
                      ),
                    ),
                    Container(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 8,
                        vertical: 3,
                      ),
                      decoration: BoxDecoration(
                        color: const Color(0xFF22C55E).withValues(alpha: 0.16),
                        borderRadius: BorderRadius.circular(10),
                      ),
                      child: Text(
                        isZh ? '运行中' : 'Running',
                        style: theme.textTheme.labelSmall?.copyWith(
                          color: const Color(0xFF22C55E),
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            if (onStop != null) ...[
              const SizedBox(height: 6),
              SizedBox(
                width: double.infinity,
                child: OutlinedButton.icon(
                  onPressed: () {
                    Navigator.of(ctx).pop();
                    onStop();
                  },
                  icon: Icon(
                    Icons.stop_circle_outlined,
                    size: 18,
                    color: scheme.error,
                  ),
                  label: Text(
                    isZh ? '停止当前后台任务' : 'Stop running task',
                    style: TextStyle(color: scheme.error),
                  ),
                ),
              ),
            ],
          ],
        ),
      );
    },
  );
}

/// Compact "N files changed" card matching the coding-session reference UI.
class CodingFilesSummaryCard extends StatelessWidget {
  final int fileCount;
  final int totalArtifactCount;
  final String subtitle;
  final VoidCallback onTap;
  final VoidCallback? onViewAll;

  const CodingFilesSummaryCard({
    super.key,
    required this.fileCount,
    this.totalArtifactCount = 0,
    this.subtitle = '',
    required this.onTap,
    this.onViewAll,
  });

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');

    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Material(
          color: isDark ? const Color(0xFF14161B) : scheme.surfaceContainerLow,
          shape: RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(16),
            side: BorderSide(
              color: isDark
                  ? Colors.white.withValues(alpha: 0.1)
                  : scheme.outlineVariant.withValues(alpha: 0.55),
            ),
          ),
          child: InkWell(
            key: const ValueKey('coding-files-summary-card'),
            onTap: onTap,
            borderRadius: BorderRadius.circular(16),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 13),
              child: Row(
                children: [
                  Container(
                    width: 40,
                    height: 40,
                    decoration: BoxDecoration(
                      color: isDark
                          ? const Color(0xFF20232B)
                          : scheme.surfaceContainerHighest,
                      borderRadius: BorderRadius.circular(11),
                    ),
                    alignment: Alignment.center,
                    child: Icon(
                      Icons.code_rounded,
                      size: 20,
                      color: isDark ? Colors.white70 : scheme.onSurfaceVariant,
                    ),
                  ),
                  const SizedBox(width: 12),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          isZh
                              ? '$fileCount 个文件已变更'
                              : '$fileCount ${fileCount == 1 ? 'file' : 'files'} changed',
                          style: theme.textTheme.titleSmall?.copyWith(
                            fontWeight: FontWeight.w600,
                          ),
                        ),
                        if (subtitle.isNotEmpty) ...[
                          const SizedBox(height: 2),
                          Text(
                            subtitle,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: theme.textTheme.bodySmall?.copyWith(
                              color: isDark
                                  ? Colors.white54
                                  : scheme.onSurfaceVariant,
                            ),
                          ),
                        ],
                      ],
                    ),
                  ),
                  Icon(
                    Icons.chevron_right_rounded,
                    size: 20,
                    color: isDark ? Colors.white54 : scheme.onSurfaceVariant,
                  ),
                ],
              ),
            ),
          ),
        ),
        if (onViewAll != null && totalArtifactCount > fileCount) ...[
          const SizedBox(height: 10),
          GestureDetector(
            onTap: onViewAll,
            child: Text(
              isZh
                  ? '查看全部 $totalArtifactCount 个文件'
                  : 'View all $totalArtifactCount files',
              style: theme.textTheme.bodyMedium?.copyWith(
                color: const Color(0xFF3B82F6),
                fontWeight: FontWeight.w500,
              ),
            ),
          ),
        ],
      ],
    );
  }
}

/// Modal bottom sheet listing all artifacts & produced files for a coding session.
Future<void> showCodingFilesSheet(
  BuildContext context, {
  required List<RemoteArtifact> artifacts,
  required List<String> filePaths,
  required Future<void> Function(String path) onOpen,
  required Future<void> Function(String path) onFetch,
}) {
  final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
  return showModalBottomSheet<void>(
    context: context,
    isScrollControlled: true,
    useSafeArea: true,
    showDragHandle: true,
    builder: (ctx) {
      final theme = Theme.of(ctx);
      final scheme = theme.colorScheme;
      final total = artifacts.length + filePaths.length;
      return ConstrainedBox(
        constraints: BoxConstraints(
          maxHeight: MediaQuery.of(ctx).size.height * 0.72,
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 4, 20, 12),
              child: Text(
                isZh ? '会话文件与产物 ($total)' : 'Session Files & Artifacts ($total)',
                style: theme.textTheme.titleMedium?.copyWith(
                  fontWeight: FontWeight.w700,
                ),
              ),
            ),
            Flexible(
              child: ListView(
                shrinkWrap: true,
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 24),
                children: [
                  for (final artifact in artifacts)
                    ListTile(
                      dense: true,
                      leading: Icon(
                        Icons.description_outlined,
                        color: scheme.primary,
                      ),
                      title: Text(
                        artifact.title.isNotEmpty
                            ? artifact.title
                            : artifact.sourceUrl,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                      ),
                      subtitle: artifact.preview.isNotEmpty
                          ? Text(
                              artifact.preview,
                              maxLines: 2,
                              overflow: TextOverflow.ellipsis,
                            )
                          : null,
                      onTap: artifact.downloadable && artifact.sourceUrl.isNotEmpty
                          ? () {
                              Navigator.of(ctx).pop();
                              onOpen(artifact.sourceUrl);
                            }
                          : null,
                      trailing: artifact.downloadable && artifact.sourceUrl.isNotEmpty
                          ? IconButton(
                              icon: const Icon(Icons.download_outlined, size: 20),
                              onPressed: () {
                                Navigator.of(ctx).pop();
                                onFetch(artifact.sourceUrl);
                              },
                            )
                          : null,
                    ),
                  for (final path in filePaths)
                    ListTile(
                      dense: true,
                      leading: Icon(
                        Icons.code_rounded,
                        color: scheme.tertiary,
                      ),
                      title: Text(
                        path.split(RegExp(r'[/\\]')).last,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                      ),
                      subtitle: Text(
                        path,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                      ),
                      onTap: () {
                        Navigator.of(ctx).pop();
                        onOpen(path);
                      },
                      trailing: IconButton(
                        icon: const Icon(Icons.download_outlined, size: 20),
                        onPressed: () {
                          Navigator.of(ctx).pop();
                          onFetch(path);
                        },
                      ),
                    ),
                ],
              ),
            ),
          ],
        ),
      );
    },
  );
}

/// Compact copy action row under assistant coding responses.
class CodingCopyFooterRow extends StatelessWidget {
  final String text;

  const CodingCopyFooterRow({super.key, required this.text});

  @override
  Widget build(BuildContext context) {
    if (text.trim().isEmpty) return const SizedBox.shrink();
    final theme = Theme.of(context);
    final isDark = theme.brightness == Brightness.dark;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final muted = isDark
        ? Colors.white.withValues(alpha: 0.48)
        : theme.colorScheme.onSurfaceVariant;

    return Padding(
      padding: const EdgeInsets.only(top: 8),
      child: InkWell(
        onTap: () {
          HapticFeedback.selectionClick();
          Clipboard.setData(ClipboardData(text: text));
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(
              content: Text(isZh ? '已复制回复内容' : 'Copied response'),
              duration: const Duration(seconds: 1),
            ),
          );
        },
        borderRadius: BorderRadius.circular(8),
        child: Padding(
          padding: const EdgeInsets.symmetric(vertical: 4, horizontal: 2),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(Icons.copy_rounded, size: 15, color: muted),
              const SizedBox(width: 6),
              Text(
                isZh ? '复制' : 'Copy',
                style: theme.textTheme.labelSmall?.copyWith(color: muted),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
