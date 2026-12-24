import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/theme.dart';
import '../../core/ui_kit.dart';
import '../bots/bot_models.dart';
import '../bots/bots_controller.dart';

/// 友好用户 — invite another user by email/phone, accept/reject/ignore incoming
/// invites with MBot selection, adjust shared MBots, and cancel or remove
/// collaborations.
class FriendsScreen extends ConsumerStatefulWidget {
  const FriendsScreen({super.key});

  @override
  ConsumerState<FriendsScreen> createState() => _FriendsScreenState();
}

class _FriendsScreenState extends ConsumerState<FriendsScreen> {
  final _contactCtrl = TextEditingController();
  List<BotCollabFriendEntry> _entries = const [];
  bool _loading = true;
  bool _sending = false;
  bool _openingPicker = false;
  final Set<String> _busyInviteIds = <String>{};
  String _loadError = '';
  int _loadGen = 0;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _contactCtrl.dispose();
    super.dispose();
  }

  bool get _isZh => Localizations.localeOf(context).languageCode.startsWith('zh');

  Future<void> _load({bool showSpinner = true}) async {
    final api = ref.read(botApiProvider);
    if (api == null) {
      if (mounted) {
        setState(() {
          _loading = false;
          _entries = const [];
        });
      }
      return;
    }
    final gen = ++_loadGen;
    if (showSpinner && mounted) {
      setState(() {
        _loading = true;
        _loadError = '';
      });
    }
    try {
      final list = await api.collabFriends();
      if (!mounted || gen != _loadGen) return;
      setState(() {
        _entries = list;
        _loadError = '';
        _loading = false;
      });
    } on Object catch (error) {
      if (!mounted || gen != _loadGen) return;
      setState(() {
        _loadError = failureMessage(error);
        _loading = false;
      });
    }
  }

  void _snack(String message) {
    if (!mounted) return;
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(SnackBar(content: Text(message)));
  }

  Future<void> _sendInvite() async {
    final api = ref.read(botApiProvider);
    if (api == null) return;
    final contact = _contactCtrl.text.trim();
    if (contact.isEmpty) {
      _snack(_isZh ? '先输入对方的邮箱或手机号。' : 'Enter an email or phone number first.');
      return;
    }
    if (contact.length > 200 || contact.codeUnits.any((c) => c < 0x20 || c == 0x7f)) {
      _snack(_isZh ? '请输入有效的邮箱或手机号。' : 'Enter a valid email or phone number.');
      return;
    }
    FocusScope.of(context).unfocus();
    setState(() => _sending = true);
    try {
      await api.inviteCollabFriend(contact);
      if (!mounted) return;
      _contactCtrl.clear();
      _snack(
        _isZh
            ? '邀请已发送，对方会在消息铃铛收到通知。'
            : 'Invitation sent. They will see it in their notifications.',
      );
      await _load(showSpinner: false);
    } on Object catch (error) {
      _snack(failureMessage(error));
    } finally {
      if (mounted) setState(() => _sending = false);
    }
  }

  Future<void> _quickRespond(String inviteId, String action) async {
    if (_busyInviteIds.contains(inviteId)) return;
    final api = ref.read(botApiProvider);
    if (api == null) return;
    setState(() => _busyInviteIds.add(inviteId));
    try {
      await api.respondCollabInvite(inviteId, action);
      if (!mounted) return;
      await _load(showSpinner: false);
    } on Object catch (error) {
      _snack(failureMessage(error));
    } finally {
      if (mounted) setState(() => _busyInviteIds.remove(inviteId));
    }
  }

  Future<void> _remove(BotCollabFriendEntry entry) async {
    if (_busyInviteIds.contains(entry.inviteId)) return;
    final api = ref.read(botApiProvider);
    if (api == null) return;
    setState(() => _busyInviteIds.add(entry.inviteId));
    try {
      if (entry.status == 'accepted') {
        final confirmed = await showDialog<bool>(
          context: context,
          builder: (ctx) {
            final isZh = Localizations.localeOf(ctx).languageCode.startsWith('zh');
            final who = entry.contact.isNotEmpty ? entry.contact : entry.userId;
            return AlertDialog(
              title: Text(isZh ? '移除友好用户' : 'Remove friendly user'),
              content: Text(
                isZh
                    ? '确定移除与「$who」的协作关系吗？移除后双方将无法继续通过该协作对话。'
                    : 'Remove collaboration with "$who"? Shared MBot chats will stop.',
              ),
              actions: [
                TextButton(
                  onPressed: () => Navigator.pop(ctx, false),
                  child: Text(isZh ? '取消' : 'Cancel'),
                ),
                FilledButton(
                  style: FilledButton.styleFrom(
                    backgroundColor: Theme.of(ctx).colorScheme.error,
                    foregroundColor: Theme.of(ctx).colorScheme.onError,
                  ),
                  onPressed: () => Navigator.pop(ctx, true),
                  child: Text(isZh ? '移除' : 'Remove'),
                ),
              ],
            );
          },
        );
        if (confirmed != true || !mounted) return;
      }
      await api.removeCollabFriend(entry.inviteId);
      if (!mounted) return;
      await _load(showSpinner: false);
    } on Object catch (error) {
      _snack(failureMessage(error));
    } finally {
      if (mounted) setState(() => _busyInviteIds.remove(entry.inviteId));
    }
  }

  Future<void> _openBotPicker(BotCollabFriendEntry entry) async {
    if (_openingPicker || _busyInviteIds.contains(entry.inviteId)) return;
    final api = ref.read(botApiProvider);
    if (api == null) return;
    _openingPicker = true;
    List<String>? picked;
    try {
      List<Bot> bots = ref.read(botsProvider).bots;
      if (bots.isEmpty) {
        setState(() => _busyInviteIds.add(entry.inviteId));
        try {
          bots = await api.listBots();
        } on Object catch (error) {
          _snack(failureMessage(error));
          return;
        } finally {
          if (mounted) setState(() => _busyInviteIds.remove(entry.inviteId));
        }
      }
      if (!mounted) return;
      if (bots.isEmpty) {
        _snack(
          _isZh
              ? '你还没有 MBot，请先创建一个 MBot 再接受协作。'
              : 'Create an MBot first before accepting collaboration.',
        );
        return;
      }

      final initialIds = entry.sharedBotIds.isNotEmpty
          ? entry.sharedBotIds
          : [for (final b in entry.bots) b.botId];
      final validIds = {for (final b in bots) b.id};
      final selected = <String>{
        for (final id in initialIds)
          if (validIds.contains(id)) id,
      };
      if (selected.isEmpty && bots.length == 1) {
        selected.add(bots.first.id);
      }

      picked = await showModalBottomSheet<List<String>>(
        context: context,
        isScrollControlled: true,
        showDragHandle: true,
        builder: (sheetCtx) => StatefulBuilder(
          builder: (ctx, setSheetState) {
            final isZh = Localizations.localeOf(ctx).languageCode.startsWith('zh');
            return SafeArea(
              child: Padding(
                padding: const EdgeInsets.fromLTRB(
                  AppSpacing.lg,
                  AppSpacing.xs,
                  AppSpacing.lg,
                  AppSpacing.lg,
                ),
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    Text(
                      isZh ? '选择参与协作的 MBot' : 'Select MBots to collaborate',
                      style: Theme.of(ctx).textTheme.titleMedium,
                    ),
                    const SizedBox(height: AppSpacing.xs),
                    Text(
                      isZh
                          ? '选中的机器人可以与对方的机器人协作；它们只能在本协作内通信，不能转发给未被邀请的机器人。'
                          : 'Selected MBots can collaborate within this pair and cannot forward messages to uninvited MBots.',
                      style: Theme.of(ctx).textTheme.bodySmall?.copyWith(
                        color: Theme.of(ctx).colorScheme.onSurfaceVariant,
                      ),
                    ),
                    const SizedBox(height: AppSpacing.md),
                    ConstrainedBox(
                      constraints: const BoxConstraints(maxHeight: 300),
                      child: ListView(
                        shrinkWrap: true,
                        children: [
                          for (final bot in bots)
                            CheckboxListTile(
                              dense: true,
                              contentPadding: EdgeInsets.zero,
                              value: selected.contains(bot.id),
                              title: Text(bot.name.isEmpty ? bot.id : bot.name),
                              onChanged: (checked) {
                                setSheetState(() {
                                  if (checked == true) {
                                    selected.add(bot.id);
                                  } else {
                                    selected.remove(bot.id);
                                  }
                                });
                              },
                            ),
                        ],
                      ),
                    ),
                    const SizedBox(height: AppSpacing.md),
                    Row(
                      mainAxisAlignment: MainAxisAlignment.end,
                      children: [
                        TextButton(
                          onPressed: () => Navigator.pop(ctx),
                          child: Text(isZh ? '取消' : 'Cancel'),
                        ),
                        const SizedBox(width: AppSpacing.sm),
                        FilledButton(
                          onPressed: selected.isEmpty
                              ? null
                              : () => Navigator.pop(ctx, selected.toList()),
                          child: Text(isZh ? '确认协作' : 'Confirm'),
                        ),
                      ],
                    ),
                  ],
                ),
              ),
            );
          },
        ),
      );
    } finally {
      _openingPicker = false;
    }
    if (picked == null || picked.isEmpty || !mounted) return;
    setState(() => _busyInviteIds.add(entry.inviteId));
    try {
      await api.respondCollabInvite(entry.inviteId, 'accept', botIds: picked);
      if (!mounted) return;
      await _load(showSpinner: false);
    } on Object catch (error) {
      _snack(failureMessage(error));
    } finally {
      if (mounted) setState(() => _busyInviteIds.remove(entry.inviteId));
    }
  }

  String _statusLabel(BotCollabFriendEntry entry, bool isZh) {
    if (entry.direction == 'outgoing') {
      return switch (entry.status) {
        'pending' => isZh ? '等待对方处理' : 'Pending',
        'accepted' => isZh ? '已接受协作' : 'Collaborating',
        'rejected' => isZh ? '已拒绝' : 'Declined',
        'ignored' => isZh ? '已忽略' : 'Ignored',
        _ => entry.status,
      };
    }
    return switch (entry.status) {
      'pending' => isZh ? '邀请你协作' : 'Invited you',
      'accepted' => isZh ? '已接受协作' : 'Collaborating',
      'rejected' => isZh ? '已拒绝' : 'Declined',
      'ignored' => isZh ? '已忽略' : 'Ignored',
      _ => entry.status,
    };
  }

  Color _statusColor(BotCollabFriendEntry entry, ColorScheme cs) {
    return switch (entry.status) {
      'accepted' => const Color(0xFF16A34A),
      'pending' => cs.primary,
      'rejected' => cs.error,
      _ => cs.onSurfaceVariant,
    };
  }

  @override
  Widget build(BuildContext context) {
    final isZh = _isZh;
    final theme = Theme.of(context);
    final cs = theme.colorScheme;

    return Scaffold(
      appBar: AppBar(
        title: Text(isZh ? '友好用户' : 'Friendly users'),
      ),
      body: RefreshIndicator(
        onRefresh: () => _load(showSpinner: false),
        child: ListView(
          physics: const AlwaysScrollableScrollPhysics(),
          keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
          padding: const EdgeInsets.fromLTRB(
            AppSpacing.lg,
            AppSpacing.md,
            AppSpacing.lg,
            AppSpacing.xxl + 16,
          ),
          children: [
            Card(
              child: Padding(
                padding: const EdgeInsets.all(AppSpacing.md),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    Text(
                      isZh ? '添加友好用户' : 'Add friendly user',
                      style: theme.textTheme.titleSmall,
                    ),
                    const SizedBox(height: AppSpacing.xs),
                    Text(
                      isZh
                          ? '输入对方的邮箱或手机号发送协作邀请。对方接受后可选择哪些 MBot 参与协作。'
                          : 'Enter an email or phone number to invite another user to collaborate with your MBots.',
                      style: theme.textTheme.bodySmall?.copyWith(
                        color: cs.onSurfaceVariant,
                      ),
                    ),
                    const SizedBox(height: AppSpacing.md),
                    Row(
                      children: [
                        Expanded(
                          child: TextField(
                            controller: _contactCtrl,
                            enabled: !_sending,
                            keyboardType: TextInputType.emailAddress,
                            autocorrect: false,
                            enableSuggestions: false,
                            textInputAction: TextInputAction.send,
                            onSubmitted: (_) => _sendInvite(),
                            decoration: InputDecoration(
                              hintText: isZh
                                  ? '对方的邮箱或手机号'
                                  : 'Email or phone number',
                              isDense: true,
                              border: const OutlineInputBorder(),
                            ),
                          ),
                        ),
                        const SizedBox(width: AppSpacing.sm),
                        FilledButton(
                          onPressed: _sending ? null : _sendInvite,
                          child: Text(
                            _sending
                                ? (isZh ? '发送中…' : 'Sending…')
                                : (isZh ? '发送邀请' : 'Invite'),
                          ),
                        ),
                      ],
                    ),
                  ],
                ),
              ),
            ),
            SectionHeader(title: isZh ? '友好用户列表' : 'Friendly users'),
            if (_loading)
              const Padding(
                padding: EdgeInsets.symmetric(vertical: AppSpacing.xl),
                child: Center(child: CircularProgressIndicator()),
              )
            else if (_loadError.isNotEmpty)
              Card(
                child: Padding(
                  padding: const EdgeInsets.all(AppSpacing.md),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(_loadError, style: TextStyle(color: cs.error)),
                      const SizedBox(height: AppSpacing.sm),
                      OutlinedButton(
                        onPressed: () => _load(showSpinner: true),
                        child: Text(isZh ? '重试' : 'Retry'),
                      ),
                    ],
                  ),
                ),
              )
            else if (_entries.isEmpty)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: AppSpacing.lg),
                child: Center(
                  child: Text(
                    isZh ? '还没有友好用户。' : 'No friendly users yet.',
                    style: theme.textTheme.bodyMedium?.copyWith(
                      color: cs.onSurfaceVariant,
                    ),
                  ),
                ),
              )
            else
              for (final entry in _entries) _buildEntryCard(entry, isZh, theme, cs),
          ],
        ),
      ),
    );
  }

  Widget _buildEntryCard(
    BotCollabFriendEntry entry,
    bool isZh,
    ThemeData theme,
    ColorScheme cs,
  ) {
    final rowBusy = _busyInviteIds.contains(entry.inviteId);
    final statusColor = _statusColor(entry, cs);
    final botNames = entry.direction == 'outgoing'
        ? [for (final b in entry.bots) b.alias.isNotEmpty ? b.alias : b.name]
        : [for (final b in entry.bots) b.name.isNotEmpty ? b.name : b.botId];

    String? botsLine;
    if (entry.direction == 'outgoing' && entry.status == 'accepted') {
      botsLine = botNames.isNotEmpty
          ? (isZh ? '协作机器人：${botNames.join('、')}' : 'Shared MBots: ${botNames.join(', ')}')
          : (isZh ? '对方还没有选择参与协作的 MBot。' : 'No MBots selected yet.');
    } else if (entry.direction == 'incoming' && entry.status == 'accepted') {
      botsLine = botNames.isNotEmpty
          ? (isZh ? '我开放的协作机器人：${botNames.join('、')}' : 'My shared MBots: ${botNames.join(', ')}')
          : (isZh ? '尚未选择参与协作的 MBot。' : 'No MBots selected yet.');
    }

    return Padding(
      padding: const EdgeInsets.only(bottom: AppSpacing.sm),
      child: Card(
        child: Padding(
          padding: const EdgeInsets.all(AppSpacing.md),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Expanded(
                    child: Text(
                      entry.contact.isNotEmpty ? entry.contact : entry.userId,
                      style: theme.textTheme.titleSmall,
                    ),
                  ),
                  const SizedBox(width: AppSpacing.sm),
                  Container(
                    padding: const EdgeInsets.symmetric(
                      horizontal: 8,
                      vertical: 2,
                    ),
                    decoration: BoxDecoration(
                      color: statusColor.withValues(alpha: 0.14),
                      borderRadius: BorderRadius.circular(999),
                    ),
                    child: Text(
                      _statusLabel(entry, isZh),
                      style: theme.textTheme.labelSmall?.copyWith(
                        color: statusColor,
                        fontWeight: FontWeight.w600,
                      ),
                    ),
                  ),
                ],
              ),
              if (botsLine != null) ...[
                const SizedBox(height: AppSpacing.xs),
                Text(
                  botsLine,
                  style: theme.textTheme.bodySmall?.copyWith(
                    color: cs.onSurfaceVariant,
                  ),
                ),
              ],
              const SizedBox(height: AppSpacing.sm),
              Wrap(
                spacing: AppSpacing.sm,
                runSpacing: AppSpacing.xs,
                children: [
                  if (entry.direction == 'incoming' && entry.status == 'pending') ...[
                    FilledButton.tonal(
                      onPressed: rowBusy ? null : () => _openBotPicker(entry),
                      child: Text(isZh ? '接受' : 'Accept'),
                    ),
                    OutlinedButton(
                      onPressed: rowBusy
                          ? null
                          : () => _quickRespond(entry.inviteId, 'reject'),
                      child: Text(isZh ? '拒绝' : 'Decline'),
                    ),
                    OutlinedButton(
                      onPressed: rowBusy
                          ? null
                          : () => _quickRespond(entry.inviteId, 'ignore'),
                      child: Text(isZh ? '忽略' : 'Ignore'),
                    ),
                  ] else ...[
                    if (entry.direction == 'incoming' &&
                        entry.status == 'accepted')
                      OutlinedButton(
                        onPressed: rowBusy ? null : () => _openBotPicker(entry),
                        child: Text(isZh ? '调整机器人' : 'Adjust MBots'),
                      ),
                    OutlinedButton(
                      style: OutlinedButton.styleFrom(
                        foregroundColor: cs.error,
                      ),
                      onPressed: rowBusy ? null : () => _remove(entry),
                      child: Text(
                        entry.direction == 'outgoing' && entry.status == 'pending'
                            ? (isZh ? '撤销邀请' : 'Cancel invite')
                            : (isZh ? '移除' : 'Remove'),
                      ),
                    ),
                  ],
                ],
              ),
            ],
          ),
        ),
      ),
    );
  }
}
