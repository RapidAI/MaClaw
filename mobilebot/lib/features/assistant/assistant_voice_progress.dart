/// 助手页顶部的语音模型下载进度条。
///
/// 首屏有几百 MB 的模型在后台下载，用户只看到 App 安静地待着——这条进度
/// 把它说清楚。下载结束（或失败）后它自己消失或变成一行原因。
library;

import 'package:flutter/material.dart';

import '../../core/locale.dart';
import '../../core/theme.dart';
import '../../core/voice_engine.dart';

class AssistantVoiceProgress extends StatefulWidget {
  const AssistantVoiceProgress({
    super.key,
    required this.engine,
    this.onRetry,
  });

  /// The engine whose download is mirrored.
  final VoiceEngine engine;

  /// Runs the download again after a failure.
  ///
  /// Null hides the button: a failure that cannot be retried must not
  /// offer one.
  final VoidCallback? onRetry;

  @override
  State<AssistantVoiceProgress> createState() => _AssistantVoiceProgressState();
}

class _AssistantVoiceProgressState extends State<AssistantVoiceProgress> {
  /// Whether the failure reason is shown in full.
  ///
  /// The reason carries the URL that failed. Two lines cut it off, and a
  /// line that ends in "…" tells the reader nothing — so a tap opens it.
  bool _expanded = false;

  @override
  Widget build(BuildContext context) {
    return ValueListenableBuilder<({String stage, double progress})?>(
      valueListenable: widget.engine.downloadProgress,
      builder: (context, value, _) {
        if (value == null) return const SizedBox.shrink();
        final theme = Theme.of(context);
        final scheme = theme.colorScheme;
        // A negative progress means the download failed: the stage carries
        // the reason and there is no bar to draw.
        final failed = value.progress < 0;
        final tint = failed ? scheme.error : scheme.onSurfaceVariant;
        final expanded = failed && _expanded;
        return Padding(
          key: const ValueKey('assistant-voice-progress'),
          padding: const EdgeInsets.fromLTRB(12, 8, 12, 0),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Icon(
                    failed
                        ? Icons.error_outline
                        : Icons.downloading_outlined,
                    size: 14,
                    color: tint,
                  ),
                  const SizedBox(width: 6),
                  Expanded(
                    child: GestureDetector(
                      onTap: failed
                          ? () => setState(() => _expanded = !_expanded)
                          : null,
                      child: Text(
                        value.stage,
                        maxLines: expanded ? null : 2,
                        overflow: expanded
                            ? TextOverflow.clip
                            : TextOverflow.ellipsis,
                        style: theme.textTheme.bodySmall?.copyWith(color: tint),
                      ),
                    ),
                  ),
                  if (failed)
                    GestureDetector(
                      key: const ValueKey('assistant-voice-progress-expand'),
                      onTap: () => setState(() => _expanded = !_expanded),
                      child: Padding(
                        padding: const EdgeInsets.symmetric(horizontal: 4),
                        child: Icon(
                          expanded ? Icons.expand_less : Icons.expand_more,
                          size: 16,
                          color: tint,
                        ),
                      ),
                    ),
                  if (!failed && value.progress > 0)
                    Text(
                      '${(value.progress * 100).round()}%',
                      style: theme.textTheme.bodySmall?.copyWith(
                        color: scheme.onSurfaceVariant,
                      ),
                    ),
                  // A failed download with no way to try again is a dead end
                  // on the page: the retry is one tap away.
                  if (failed && widget.onRetry != null)
                    TextButton(
                      key: const ValueKey('assistant-voice-progress-retry'),
                      onPressed: widget.onRetry,
                      style: TextButton.styleFrom(
                        visualDensity: VisualDensity.compact,
                        padding: const EdgeInsets.symmetric(horizontal: 8),
                        minimumSize: const Size(0, 28),
                        tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                      ),
                      child: Text(context.S.retry),
                    ),
                ],
              ),
              if (!failed) ...[
                const SizedBox(height: 6),
                ClipRRect(
                  borderRadius: BorderRadius.circular(AppRadius.sm),
                  child: LinearProgressIndicator(
                    value: value.progress > 0 ? value.progress : null,
                    minHeight: 3,
                  ),
                ),
              ],
            ],
          ),
        );
      },
    );
  }
}
