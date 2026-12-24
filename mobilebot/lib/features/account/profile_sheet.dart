import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/theme.dart';
import '../../core/ui_kit.dart' show SkeletonBox;
import '../assistant/assistant_api.dart';

/// 用户画像 — bottom sheet opened from 我的.
///
/// Read-only view of the Hub-synced desktop-user profile, with an optional
/// clear action (DELETE /api/profile). Soft-fails when the account has no
/// cloud document yet.
Future<void> showProfileSheet(BuildContext context) {
  return showModalBottomSheet<void>(
    context: context,
    isScrollControlled: true,
    showDragHandle: true,
    builder: (_) => const _ProfileSheet(),
  );
}

const _dimensionLabels = <String, String>{
  'communication_style': '沟通方式',
  'work_patterns': '办事偏好',
  'delivery_preferences': '交付偏好',
  'domain_expertise': '领域与专长',
  'technical_level': '技术水平',
  'preferred_languages': '偏好语言',
  'tool_preferences': '工具偏好',
  'current_goals': '当前主线与目标',
  'taboos': '雷区与禁忌',
  'collaboration_rhythm': '协作节奏',
};

class ProfileDisplayRow {
  final String label;
  final String value;
  final bool confirmed;

  const ProfileDisplayRow({
    required this.label,
    required this.value,
    this.confirmed = false,
  });
}

const _dimensionOrder = <String>[
  'communication_style',
  'work_patterns',
  'delivery_preferences',
  'domain_expertise',
  'technical_level',
  'preferred_languages',
  'tool_preferences',
  'current_goals',
  'taboos',
  'collaboration_rhythm',
];

List<ProfileDisplayRow> profileRowsFromDoc(Map<String, dynamic> doc) {
  final dims = doc['dimensions'];
  if (dims is! Map) return const [];
  final keys = dims.keys.map((k) => '$k').toList()
    ..sort((a, b) {
      final ia = _dimensionOrder.indexOf(a);
      final ib = _dimensionOrder.indexOf(b);
      final sa = ia < 0 ? _dimensionOrder.length : ia;
      final sb = ib < 0 ? _dimensionOrder.length : ib;
      if (sa != sb) return sa.compareTo(sb);
      return a.compareTo(b);
    });
  final out = <ProfileDisplayRow>[];
  for (final name in keys) {
    final dim = dims[name];
    if (dim is! Map) continue;
    // Skip cleared_at / value_cleared_at tombstones — same as Hub inject.
    final live = AssistantApi.profileDimLiveValues(dim, dimName: name);
    if (live.isEmpty) continue;
    out.add(
      ProfileDisplayRow(
        label: _dimensionLabels[name] ?? name.replaceAll('_', ' '),
        value: live.join('、'),
        confirmed: dim['user_confirmed'] == true,
      ),
    );
  }
  return out;
}

class _ProfileSheet extends ConsumerStatefulWidget {
  const _ProfileSheet();

  @override
  ConsumerState<_ProfileSheet> createState() => _ProfileSheetState();
}

class _ProfileSheetState extends ConsumerState<_ProfileSheet> {
  bool _loading = true;
  bool _clearing = false;
  /// True when Hub has a desktop-user document (even if every dim is blank).
  /// Distinguishes "not synced yet" from "empty shell that can still be cleared".
  bool _hasDocument = false;
  String? _error;
  List<ProfileDisplayRow> _rows = const [];

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    final api = ref.read(assistantApiProvider);
    if (api == null) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _hasDocument = false;
        _error = '需要先登录账号';
        _rows = const [];
      });
      return;
    }
    try {
      final doc = await api.fetchDesktopUserProfile();
      if (!mounted) return;
      setState(() {
        // fetchDesktopUserProfile returns {} only when Hub has no document.
        _hasDocument = doc.isNotEmpty;
        _rows = profileRowsFromDoc(doc);
        _loading = false;
      });
    } catch (_) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _hasDocument = false;
        _error = '读不到用户画像';
        _rows = const [];
      });
    }
  }

  Future<void> _clear() async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('清空云端画像'),
        content: const Text('清空后各端助手将不再参考这份偏好，确定？'),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(false),
            child: Text(MaterialLocalizations.of(ctx).cancelButtonLabel),
          ),
          FilledButton(
            style: FilledButton.styleFrom(
              backgroundColor: Theme.of(ctx).colorScheme.error,
              foregroundColor: Theme.of(ctx).colorScheme.onError,
            ),
            onPressed: () => Navigator.of(ctx).pop(true),
            child: const Text('清空'),
          ),
        ],
      ),
    );
    if (confirmed != true || !mounted) return;
    final api = ref.read(assistantApiProvider);
    if (api == null) return;
    setState(() => _clearing = true);
    try {
      final ok = await api.clearDesktopUserProfile();
      if (!mounted) return;
      if (!ok) {
        setState(() {
          _clearing = false;
          _error = '清空失败，再试一次';
        });
        return;
      }
      ref.read(profileHintsEpochProvider.notifier).state++;
      setState(() {
        _clearing = false;
        _hasDocument = false;
        _rows = const [];
        _error = null;
      });
    } catch (_) {
      if (!mounted) return;
      setState(() {
        _clearing = false;
        _error = '清空失败，再试一次';
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final maxHeight = MediaQuery.sizeOf(context).height * 0.75;
    return SafeArea(
      child: ConstrainedBox(
        constraints: BoxConstraints(maxHeight: maxHeight),
        child: Padding(
          padding: const EdgeInsets.fromLTRB(
            AppSpacing.lg,
            0,
            AppSpacing.lg,
            AppSpacing.lg,
          ),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Text('用户画像', style: theme.textTheme.titleLarge),
              const SizedBox(height: AppSpacing.xs),
              Text(
                '这份画像由桌面端同步到 Hub，助手对话会参考其中的偏好与雷区。',
                style: theme.textTheme.bodySmall?.copyWith(
                  color: theme.colorScheme.onSurfaceVariant,
                ),
              ),
              const SizedBox(height: AppSpacing.md),
              if (_loading)
                const Padding(
                  padding: EdgeInsets.symmetric(vertical: 16),
                  child: Column(
                    children: [
                      SkeletonBox(width: double.infinity, height: 52),
                      SizedBox(height: AppSpacing.sm),
                      SkeletonBox(width: double.infinity, height: 52),
                      SizedBox(height: AppSpacing.sm),
                      SkeletonBox(width: double.infinity, height: 52),
                    ],
                  ),
                )
              else if (_error != null && _rows.isEmpty)
                Padding(
                  padding: const EdgeInsets.symmetric(vertical: 24),
                  child: Text(_error!, textAlign: TextAlign.center),
                )
              else if (_rows.isEmpty && !_hasDocument)
                const Padding(
                  padding: EdgeInsets.symmetric(vertical: 24),
                  child: Text(
                    '还没有从桌面同步过来的用户画像。',
                    textAlign: TextAlign.center,
                  ),
                )
              else if (_rows.isEmpty)
                const Padding(
                  padding: EdgeInsets.symmetric(vertical: 24),
                  child: Text(
                    '云端有画像文档，但还没有可读的维度。',
                    textAlign: TextAlign.center,
                  ),
                )
              else
                Flexible(
                  child: ListView.separated(
                    shrinkWrap: true,
                    itemCount: _rows.length,
                    separatorBuilder: (_, _) => const Divider(height: 1),
                    itemBuilder: (context, index) {
                      final row = _rows[index];
                      return ListTile(
                        contentPadding: EdgeInsets.zero,
                        title: Text(row.label),
                        subtitle: Text(row.value),
                        trailing: row.confirmed
                            ? Chip(
                                label: const Text('已确认'),
                                visualDensity: VisualDensity.compact,
                                materialTapTargetSize:
                                    MaterialTapTargetSize.shrinkWrap,
                                labelStyle: theme.textTheme.labelSmall,
                              )
                            : null,
                      );
                    },
                  ),
                ),
              if (_error != null && _rows.isNotEmpty) ...[
                const SizedBox(height: AppSpacing.sm),
                Text(
                  _error!,
                  style: theme.textTheme.bodySmall?.copyWith(
                    color: theme.colorScheme.error,
                  ),
                ),
              ],
              if (!_loading && _hasDocument) ...[
                const SizedBox(height: AppSpacing.md),
                FilledButton.tonalIcon(
                  style: FilledButton.styleFrom(
                    foregroundColor: theme.colorScheme.error,
                  ),
                  onPressed: _clearing ? null : _clear,
                  icon: _clearing
                      ? const SizedBox(
                          width: 16,
                          height: 16,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        )
                      : const Icon(Icons.delete_outline),
                  label: Text(_clearing ? '正在清空…' : '清空云端画像'),
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }
}
