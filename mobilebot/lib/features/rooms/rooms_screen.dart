import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:intl/intl.dart';

import '../bots/bot_models.dart';
import '../bots/bots_controller.dart';
import '../bots/widgets.dart' show BotAvatar;
import '../../core/chat_ui.dart' show ChatComposer;
import '../../core/locale.dart';
import '../../core/theme.dart';
import '../../core/ui_kit.dart';
import '../status/status_screen.dart' show shareInboxFile;

final _roomsProvider = FutureProvider.autoDispose<List<BotRoom>>((ref) async {
  final api = ref.watch(botApiProvider);
  if (api == null) return const [];
  return api.rooms();
});

/// Bot 协作与互联界面 — 参考 Muse 互联风格：
/// 顶部互联说明 + 蓝色主按钮创建协作房间；下方展示现有协作房间，以及可搜索、
/// 一键「邀请 / 已选中」的 Bot 列表。
class RoomsScreen extends ConsumerStatefulWidget {
  final String? initialInvitedBotId;

  const RoomsScreen({super.key, this.initialInvitedBotId});

  @override
  ConsumerState<RoomsScreen> createState() => _RoomsScreenState();
}

class _RoomsScreenState extends ConsumerState<RoomsScreen> {
  final _searchCtrl = TextEditingController();
  String _query = '';
  final Set<String> _invitedBotIds = {};

  @override
  void initState() {
    super.initState();
    final initial = widget.initialInvitedBotId?.trim();
    if (initial != null && initial.isNotEmpty) {
      _invitedBotIds.add(initial);
    }
  }

  @override
  void dispose() {
    _searchCtrl.dispose();
    super.dispose();
  }

  Future<void> _openEditor(
    BuildContext context,
    List<Bot> bots,
    BotRoom? room, {
    Set<String>? initialMembers,
  }) async {
    final changed = await showModalBottomSheet<bool>(
      context: context,
      isScrollControlled: true,
      builder: (_) => RoomEditorSheet(
        bots: bots,
        room: room,
        initialMembers: initialMembers,
      ),
    );
    if (changed == true) {
      if (mounted && initialMembers != null) {
        setState(() => _invitedBotIds.clear());
      }
      ref.invalidate(_roomsProvider);
    }
  }

  void _copyCollabInvite(BuildContext context, List<BotRoom> rooms, bool isZh) {
    HapticFeedback.selectionClick();
    final roomSummary = rooms.isEmpty
        ? (isZh ? '邀请你加入 MaClaw Bot 协作空间，一起协同处理任务。' : 'Join my MaClaw Bot collaboration workspace.')
        : (isZh
              ? '邀请你加入 MaClaw Bot 协作房间「${rooms.first.name.isEmpty ? context.S.roomUnnamed : rooms.first.name}」。'
              : 'Join MaClaw Bot room "${rooms.first.name}".');
    Clipboard.setData(ClipboardData(text: roomSummary));
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(
        content: Text(isZh ? '已复制协作邀请信息' : 'Copied collaboration invite'),
        duration: const Duration(seconds: 2),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;
    final isZh = Localizations.localeOf(context).languageCode.startsWith('zh');
    final data = ref.watch(_roomsProvider);
    final bots = ref.watch(botsProvider).bots;
    final q = _query.trim().toLowerCase();

    final filteredBots = q.isEmpty
        ? bots
        : bots
              .where(
                (b) =>
                    b.title.toLowerCase().contains(q) ||
                    b.id.toLowerCase().contains(q),
              )
              .toList();

    return Scaffold(
      backgroundColor: isDark ? const Color(0xFF0A0C10) : scheme.surface,
      appBar: AppBar(
        backgroundColor: Colors.transparent,
        surfaceTintColor: Colors.transparent,
        title: Row(
          children: [
            const BrandMark(size: 24, tile: true),
            const SizedBox(width: AppSpacing.sm),
            Text(context.S.stBotRooms),
          ],
        ),
        actions: [
          IconButton(
            tooltip: isZh ? '分享协作邀请' : 'Share invite',
            icon: const Icon(Icons.ios_share_rounded, size: 20),
            onPressed: () =>
                _copyCollabInvite(context, data.valueOrNull ?? const [], isZh),
          ),
          const SizedBox(width: 4),
        ],
      ),
      body: RefreshIndicator(
        onRefresh: () async {
          ref.invalidate(_roomsProvider);
          ref.read(botsProvider.notifier).refresh();
          try {
            await ref.read(_roomsProvider.future);
          } on Object {
            // Error state renders via data.when(error:).
          }
        },
        child: ListView(
          padding: const EdgeInsets.fromLTRB(20, 4, 20, 36),
          children: [
            // Hero section matching Muse's editorial Interconnect layout
            Text(
              isZh ? 'Bot 协作与互联' : 'Bot Collaboration',
              style: theme.textTheme.headlineSmall?.copyWith(
                fontWeight: FontWeight.w700,
                letterSpacing: -0.3,
              ),
            ),
            const SizedBox(height: 10),
            Text(
              isZh
                  ? '把多个 Bot 组织进同一协作空间，按成员关注策略（全部 / 仅@提及 / 关闭）协同处理任务，并在需要确认前保持可控。'
                  : 'Bring multiple Bots into one shared workspace with per-member attention rules (All / Mentions / Off) and clear handoffs.',
              style: theme.textTheme.bodyMedium?.copyWith(
                color: isDark
                    ? Colors.white.withValues(alpha: 0.65)
                    : scheme.onSurfaceVariant,
                height: 1.52,
              ),
            ),
            const SizedBox(height: 18),
            SizedBox(
              width: double.infinity,
              height: 48,
              child: FilledButton(
                style: FilledButton.styleFrom(
                  backgroundColor: const Color(0xFF0A84FF),
                  foregroundColor: Colors.white,
                  shape: RoundedRectangleBorder(
                    borderRadius: BorderRadius.circular(24),
                  ),
                ),
                onPressed: () => _openEditor(
                  context,
                  bots,
                  null,
                  initialMembers: _invitedBotIds.isEmpty
                      ? null
                      : Set<String>.from(_invitedBotIds),
                ),
                child: Text(
                  _invitedBotIds.isEmpty
                      ? context.S.roomNew
                      : (isZh
                            ? '创建协作房间（已选 ${_invitedBotIds.length} 位 Bot）'
                            : 'Create Room (${_invitedBotIds.length} Bots)'),
                  style: const TextStyle(
                    fontSize: 15,
                    fontWeight: FontWeight.w600,
                  ),
                ),
              ),
            ),
            const SizedBox(height: 22),
            Divider(
              height: 1,
              thickness: 0.8,
              color: isDark
                  ? Colors.white.withValues(alpha: 0.1)
                  : scheme.outlineVariant.withValues(alpha: 0.55),
            ),
            const SizedBox(height: 18),

            // Search bar (filters both rooms & bots)
            TextField(
              controller: _searchCtrl,
              onChanged: (v) => setState(() => _query = v),
              decoration: InputDecoration(
                hintText: isZh ? '搜索 Bot 或协作房间' : 'Search Bots or rooms',
                prefixIcon: const Icon(Icons.person_search_outlined, size: 20),
                suffixIcon: _query.isNotEmpty
                    ? IconButton(
                        icon: const Icon(Icons.close_rounded, size: 18),
                        onPressed: () {
                          _searchCtrl.clear();
                          setState(() => _query = '');
                        },
                      )
                    : null,
                filled: true,
                fillColor: isDark
                    ? const Color(0xFF16181E)
                    : scheme.surfaceContainerHighest.withValues(alpha: 0.6),
                contentPadding: const EdgeInsets.symmetric(
                  horizontal: 16,
                  vertical: 12,
                ),
                border: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(24),
                  borderSide: BorderSide(
                    color: isDark
                        ? Colors.white.withValues(alpha: 0.08)
                        : scheme.outlineVariant.withValues(alpha: 0.4),
                  ),
                ),
                enabledBorder: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(24),
                  borderSide: BorderSide(
                    color: isDark
                        ? Colors.white.withValues(alpha: 0.08)
                        : scheme.outlineVariant.withValues(alpha: 0.4),
                  ),
                ),
              ),
            ),
            const SizedBox(height: 20),

            // Existing collaboration rooms
            data.when(
              loading: () => const Padding(
                padding: EdgeInsets.symmetric(vertical: 16),
                child: SkeletonList(itemCount: 2),
              ),
              error: (error, _) => Padding(
                padding: const EdgeInsets.symmetric(vertical: 16),
                child: EmptyState(
                  icon: Icons.cloud_off_rounded,
                  title: failureMessage(error),
                ),
              ),
              data: (rooms) {
                final filteredRooms = q.isEmpty
                    ? rooms
                    : rooms.where((r) {
                        if (r.name.toLowerCase().contains(q)) return true;
                        return r.members.any((id) {
                          final b = bots.where((x) => x.id == id).firstOrNull;
                          return id.toLowerCase().contains(q) ||
                              (b?.title.toLowerCase().contains(q) ?? false);
                        });
                      }).toList();
                if (filteredRooms.isEmpty) return const SizedBox.shrink();
                return Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      isZh
                          ? '协作房间 (${filteredRooms.length})'
                          : 'Collaboration Rooms (${filteredRooms.length})',
                      style: theme.textTheme.titleMedium?.copyWith(
                        fontWeight: FontWeight.w700,
                      ),
                    ),
                    const SizedBox(height: 10),
                    for (final room in filteredRooms) ...[
                      _MuseRoomRow(
                        room: room,
                        bots: bots,
                        isDark: isDark,
                        onOpen: () => context.push(
                          '/rooms/${Uri.encodeComponent(room.id)}',
                          extra: room,
                        ),
                        onEdit: () => _openEditor(context, bots, room),
                      ),
                      const SizedBox(height: 8),
                    ],
                    const SizedBox(height: 14),
                  ],
                );
              },
            ),

            // Discoverable / Invitable Bots (Muse recommended users style)
            Text(
              isZh ? '可邀请协作的 Bot' : 'Bots Available to Collaborate',
              style: theme.textTheme.titleMedium?.copyWith(
                fontWeight: FontWeight.w700,
              ),
            ),
            const SizedBox(height: 10),
            if (filteredBots.isEmpty)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 20),
                child: Text(
                  isZh ? '未找到匹配的 Bot' : 'No matching Bots found',
                  style: theme.textTheme.bodyMedium?.copyWith(
                    color: scheme.onSurfaceVariant,
                  ),
                ),
              )
            else
              for (final bot in filteredBots)
                _MuseBotInviteRow(
                  bot: bot,
                  invited: _invitedBotIds.contains(bot.id),
                  isDark: isDark,
                  isZh: isZh,
                  onToggleInvite: () {
                    HapticFeedback.selectionClick();
                    setState(() {
                      if (_invitedBotIds.contains(bot.id)) {
                        _invitedBotIds.remove(bot.id);
                      } else {
                        _invitedBotIds.add(bot.id);
                      }
                    });
                  },
                ),
          ],
        ),
      ),
    );
  }
}

class _MuseRoomRow extends StatelessWidget {
  final BotRoom room;
  final List<Bot> bots;
  final bool isDark;
  final VoidCallback onOpen;
  final VoidCallback onEdit;

  const _MuseRoomRow({
    required this.room,
    required this.bots,
    required this.isDark,
    required this.onOpen,
    required this.onEdit,
  });

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final memberNames = [
      for (final id in room.members)
        bots.where((b) => b.id == id).firstOrNull?.title ?? id,
    ].join('、');

    return Material(
      color: isDark ? const Color(0xFF151820) : scheme.surfaceContainerLow,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(16),
        side: BorderSide(
          color: isDark
              ? Colors.white.withValues(alpha: 0.08)
              : scheme.outlineVariant.withValues(alpha: 0.45),
        ),
      ),
      child: InkWell(
        onTap: onOpen,
        borderRadius: BorderRadius.circular(16),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 12),
          child: Row(
            children: [
              _RoomMark(
                label: room.name.isEmpty
                    ? context.S.roomInitial
                    : room.name.characters.first,
              ),
              const SizedBox(width: 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      room.name.isEmpty ? context.S.roomUnnamed : room.name,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: theme.textTheme.titleSmall?.copyWith(
                        fontWeight: FontWeight.w600,
                      ),
                    ),
                    const SizedBox(height: 2),
                    Text(
                      memberNames.isEmpty
                          ? context.S.roomNoMembers
                          : memberNames,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: theme.textTheme.bodySmall?.copyWith(
                        color: isDark
                            ? Colors.white54
                            : scheme.onSurfaceVariant,
                      ),
                    ),
                  ],
                ),
              ),
              IconButton(
                icon: const Icon(Icons.tune_rounded, size: 19),
                tooltip: context.S.roomEdit,
                onPressed: onEdit,
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _MuseBotInviteRow extends StatelessWidget {
  final Bot bot;
  final bool invited;
  final bool isDark;
  final bool isZh;
  final VoidCallback onToggleInvite;

  const _MuseBotInviteRow({
    required this.bot,
    required this.invited,
    required this.isDark,
    required this.isZh,
    required this.onToggleInvite,
  });

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;

    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 8),
      child: Row(
        children: [
          BotAvatar(bot: bot, radius: 22),
          const SizedBox(width: 14),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  bot.title,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.titleMedium?.copyWith(
                    fontSize: 16,
                    fontWeight: FontWeight.w600,
                  ),
                ),
                const SizedBox(height: 2),
                Text(
                  invited
                      ? (isZh ? '已选中加入协作' : 'Selected for room')
                      : '@${bot.id}',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.bodySmall?.copyWith(
                    color: invited
                        ? const Color(0xFF38BDF8)
                        : (isDark
                              ? Colors.white54
                              : scheme.onSurfaceVariant),
                    fontWeight: invited ? FontWeight.w500 : FontWeight.w400,
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(width: 10),
          if (invited)
            InkWell(
              onTap: onToggleInvite,
              borderRadius: BorderRadius.circular(22),
              child: Container(
                width: 42,
                height: 42,
                decoration: const BoxDecoration(
                  shape: BoxShape.circle,
                  color: Color(0xFF0A84FF),
                ),
                alignment: Alignment.center,
                child: const Icon(
                  Icons.check_rounded,
                  size: 20,
                  color: Colors.white,
                ),
              ),
            )
          else
            InkWell(
              onTap: onToggleInvite,
              borderRadius: BorderRadius.circular(20),
              child: Container(
                padding: const EdgeInsets.symmetric(
                  horizontal: 18,
                  vertical: 9,
                ),
                decoration: BoxDecoration(
                  color: isDark
                      ? const Color(0xFF23262F)
                      : scheme.surfaceContainerHigh,
                  borderRadius: BorderRadius.circular(20),
                ),
                child: Text(
                  isZh ? '邀请' : 'Invite',
                  style: theme.textTheme.labelLarge?.copyWith(
                    fontWeight: FontWeight.w600,
                  ),
                ),
              ),
            ),
        ],
      ),
    );
  }
}

/// Rounded initial tile so a room reads as a workspace card, not a contact.
class _RoomMark extends StatelessWidget {
  final String label;

  const _RoomMark({required this.label});

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Container(
      width: 40,
      height: 40,
      alignment: Alignment.center,
      decoration: BoxDecoration(
        color: scheme.primary.withValues(alpha: 0.14),
        borderRadius: BorderRadius.circular(AppRadius.sm),
      ),
      child: Text(
        label,
        style: Theme.of(context).textTheme.titleSmall?.copyWith(
          color: scheme.primary,
          fontWeight: FontWeight.w700,
        ),
      ),
    );
  }
}

/// 创建/编辑房间：名称、成员勾选、每成员 attention（全部/提及/关闭）。
class RoomEditorSheet extends ConsumerStatefulWidget {
  final List<Bot> bots;
  final BotRoom? room;
  final Set<String>? initialMembers;

  const RoomEditorSheet({
    super.key,
    required this.bots,
    this.room,
    this.initialMembers,
  });

  @override
  ConsumerState<RoomEditorSheet> createState() => _RoomEditorSheetState();
}

class _RoomEditorSheetState extends ConsumerState<RoomEditorSheet> {
  late final TextEditingController _nameCtrl;
  late final Set<String> _members;
  late final Map<String, String> _attention;
  bool _saving = false;

  @override
  void initState() {
    super.initState();
    _nameCtrl = TextEditingController(text: widget.room?.name ?? '');
    _members = {
      ...(widget.room?.members ?? const <String>[]),
      ...(widget.initialMembers ?? const <String>{}),
    };
    _attention = {...(widget.room?.attention ?? const <String, String>{})};
  }

  @override
  void dispose() {
    _nameCtrl.dispose();
    super.dispose();
  }

  String _attentionOf(String botId) =>
      _attention[botId] == 'mentions' || _attention[botId] == 'off'
      ? _attention[botId]!
      : 'all';

  Future<void> _save() async {
    final api = ref.read(botApiProvider);
    if (api == null) return;
    setState(() => _saving = true);
    try {
      await api.saveRoom(
        id: widget.room?.id ?? '',
        name: _nameCtrl.text.trim(),
        members: _members.toList(),
        attention: {for (final id in _members) id: _attentionOf(id)},
      );
      if (mounted) Navigator.of(context).pop(true);
    } on Object catch (error) {
      if (mounted) {
        setState(() => _saving = false);
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(failureMessage(error))));
      }
    }
  }

  Future<void> _delete() async {
    final S = context.S;
    final api = ref.read(botApiProvider);
    if (api == null || widget.room == null) return;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(S.roomDeleteTitle),
        content: Text(
          S.roomDeleteBody(
            widget.room!.name.isEmpty ? S.roomUnnamed : widget.room!.name,
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(context).pop(false),
            child: Text(S.cancel),
          ),
          FilledButton(
            style: FilledButton.styleFrom(
              backgroundColor: Theme.of(context).colorScheme.error,
              foregroundColor: Theme.of(context).colorScheme.onError,
            ),
            onPressed: () {
              HapticFeedback.mediumImpact();
              Navigator.of(context).pop(true);
            },
            child: Text(S.roomDelete),
          ),
        ],
      ),
    );
    if (confirmed != true || !mounted) return;
    setState(() => _saving = true);
    try {
      await api.deleteRoom(widget.room!.id);
      if (mounted) Navigator.of(context).pop(true);
    } on Object catch (error) {
      if (mounted) {
        setState(() => _saving = false);
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(failureMessage(error))));
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final S = context.S;
    return Padding(
      padding: EdgeInsets.only(
        left: AppSpacing.lg,
        right: AppSpacing.lg,
        top: AppSpacing.lg,
        bottom: MediaQuery.of(context).viewInsets.bottom + AppSpacing.lg,
      ),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Text(
            widget.room == null ? S.roomNew : S.roomEdit,
            style: theme.textTheme.titleMedium,
          ),
          const SizedBox(height: AppSpacing.md),
          TextField(
            controller: _nameCtrl,
            decoration: InputDecoration(labelText: S.roomNameLabel),
          ),
          const SizedBox(height: AppSpacing.md),
          Text(S.roomMembers, style: theme.textTheme.titleSmall),
          Flexible(
            child: ListView(
              shrinkWrap: true,
              children: [
                for (final bot in widget.bots)
                  CheckboxListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    value: _members.contains(bot.id),
                    onChanged: (v) => setState(() {
                      if (v == true) {
                        _members.add(bot.id);
                      } else {
                        _members.remove(bot.id);
                        _attention.remove(bot.id);
                      }
                    }),
                    title: Text(bot.title),
                    secondary: _members.contains(bot.id)
                        ? DropdownButton<String>(
                            value: _attentionOf(bot.id),
                            underline: const SizedBox.shrink(),
                            items: [
                              DropdownMenuItem(
                                value: 'all',
                                child: Text(S.roomAttnAll),
                              ),
                              DropdownMenuItem(
                                value: 'mentions',
                                child: Text(S.roomAttnMentions),
                              ),
                              DropdownMenuItem(
                                value: 'off',
                                child: Text(S.roomAttnOff),
                              ),
                            ],
                            onChanged: (v) =>
                                setState(() => _attention[bot.id] = v!),
                          )
                        : null,
                  ),
              ],
            ),
          ),
          const SizedBox(height: AppSpacing.sm),
          Row(
            children: [
              if (widget.room != null)
                TextButton(
                  onPressed: _saving ? null : _delete,
                  child: Text(
                    S.roomDelete,
                    style: TextStyle(color: theme.colorScheme.error),
                  ),
                ),
              const Spacer(),
              FilledButton(
                onPressed: _saving ? null : _save,
                child: _saving
                    ? const SizedBox(
                        width: 16,
                        height: 16,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : Text(widget.room == null ? S.botsCreateAction : S.save),
              ),
            ],
          ),
        ],
      ),
    );
  }
}

/// 房间聊天 — `GET /bots/said?room=<rid>` 拉对话，
/// `POST /bot-rooms/{rid}/messages` 发言并唤醒成员 Bot。
class RoomChatScreen extends ConsumerStatefulWidget {
  final BotRoom room;

  const RoomChatScreen({super.key, required this.room});

  @override
  ConsumerState<RoomChatScreen> createState() => _RoomChatScreenState();
}

class _RoomChatScreenState extends ConsumerState<RoomChatScreen> {
  final _inputCtrl = TextEditingController();
  final _scrollCtrl = ScrollController();
  bool _sending = false;

  @override
  void dispose() {
    _inputCtrl.dispose();
    _scrollCtrl.dispose();
    super.dispose();
  }

  Future<void> _send() async {
    final S = context.S;
    final api = ref.read(botApiProvider);
    final text = _inputCtrl.text.trim();
    if (api == null || text.isEmpty || _sending) return;
    setState(() => _sending = true);
    try {
      final woken = await api.postRoomMessage(widget.room.id, text);
      _inputCtrl.clear();
      ref.invalidate(_roomSaidProvider(widget.room.id));
      // Land on the just-sent bubble instead of leaving the scroll where it
      // was — matches every chat client's post-send convention.
      try {
        await ref.read(_roomSaidProvider(widget.room.id).future);
      } on Object {
        // Error state renders via data.when(error:).
      }
      if (mounted && _scrollCtrl.hasClients) {
        _scrollCtrl.animateTo(
          _scrollCtrl.position.maxScrollExtent,
          duration: const Duration(milliseconds: 250),
          curve: Curves.easeOut,
        );
      }
      if (mounted && woken.isNotEmpty) {
        final bots = ref.read(botsProvider).bots;
        final names = [
          for (final id in woken)
            bots.where((b) => b.id == id).firstOrNull?.title ?? id,
        ].join('、');
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(S.roomWoken(names))));
        // Woken bots answer asynchronously — without a stream the first
        // replies only show on a manual pull, so poll a few times.
        for (final delay in const [4, 12, 30]) {
          Future.delayed(Duration(seconds: delay), () {
            if (mounted) ref.invalidate(_roomSaidProvider(widget.room.id));
          });
        }
      }
    } on Object catch (error) {
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(failureMessage(error))));
      }
    } finally {
      if (mounted) setState(() => _sending = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final bots = ref.watch(botsProvider).bots;
    final S = context.S;
    return Scaffold(
      appBar: AppBar(
        title: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              widget.room.name.isEmpty ? S.roomDefaultName : widget.room.name,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
            ),
            Text(
              widget.room.members
                  .map(
                    (id) =>
                        bots.where((b) => b.id == id).firstOrNull?.title ?? id,
                  )
                  .join('、'),
              style: Theme.of(context).textTheme.bodySmall,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
            ),
          ],
        ),
      ),
      body: Column(
        children: [
          Expanded(
            child: _RoomTranscript(
              room: widget.room,
              bots: bots,
              scrollCtrl: _scrollCtrl,
            ),
          ),
          ChatComposer(
            controller: _inputCtrl,
            hint: S.roomComposerHint,
            sending: _sending,
            onSend: _send,
            onSubmitted: (_) => _send(),
          ),
        ],
      ),
    );
  }
}

final _roomSaidProvider = FutureProvider.autoDispose
    .family<List<SaidNote>, String>((ref, roomId) async {
      final api = ref.watch(botApiProvider);
      if (api == null) return const [];
      return api.said(room: roomId);
    });

class _RoomTranscript extends ConsumerWidget {
  final BotRoom room;
  final List<Bot> bots;
  final ScrollController scrollCtrl;

  const _RoomTranscript({
    required this.room,
    required this.bots,
    required this.scrollCtrl,
  });

  String _botName(String id) =>
      bots.where((b) => b.id == id).firstOrNull?.title ?? id;

  Future<void> _refresh(WidgetRef ref) async {
    ref.invalidate(_roomSaidProvider(room.id));
    try {
      await ref.read(_roomSaidProvider(room.id).future);
    } on Object {
      // Error state renders via data.when(error:).
    }
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final theme = Theme.of(context);
    return ref
        .watch(_roomSaidProvider(room.id))
        .when(
          loading: () => const SkeletonList(itemCount: 5),
          error: (error, _) => RefreshIndicator(
            onRefresh: () => _refresh(ref),
            child: ListView(
              physics: const AlwaysScrollableScrollPhysics(),
              children: [
                const SizedBox(height: 140),
                EmptyState(
                  icon: Icons.cloud_off_rounded,
                  title: failureMessage(error),
                ),
              ],
            ),
          ),
          data: (notes) {
            if (notes.isEmpty) {
              return RefreshIndicator(
                onRefresh: () => _refresh(ref),
                child: ListView(
                  physics: const AlwaysScrollableScrollPhysics(),
                  children: [
                    const SizedBox(height: 160),
                    EmptyState(
                      icon: Icons.forum_outlined,
                      title: context.S.roomEmptyTranscript,
                    ),
                  ],
                ),
              );
            }
            return RefreshIndicator(
              onRefresh: () => _refresh(ref),
              child: SelectionArea(
                child: ListView.builder(
                  controller: scrollCtrl,
                  keyboardDismissBehavior:
                      ScrollViewKeyboardDismissBehavior.onDrag,
                  padding: const EdgeInsets.all(AppSpacing.lg),
                  itemCount: notes.length,
                  itemBuilder: (context, index) {
                    final note = notes[index];
                    final mine = note.isMine;
                    final isDark = theme.brightness == Brightness.dark;
                    final isZh = Localizations.localeOf(context)
                        .languageCode
                        .startsWith('zh');

                    void copyNote() {
                      if (note.text.trim().isEmpty) return;
                      HapticFeedback.selectionClick();
                      Clipboard.setData(ClipboardData(text: note.text));
                      ScaffoldMessenger.of(context).showSnackBar(
                        SnackBar(
                          content: Text(isZh ? '已复制消息内容' : 'Copied message'),
                          duration: const Duration(seconds: 1),
                        ),
                      );
                    }

                    return Align(
                      alignment: mine
                          ? Alignment.centerRight
                          : Alignment.centerLeft,
                      child: GestureDetector(
                        onLongPress: copyNote,
                        child: Container(
                          constraints: BoxConstraints(
                            maxWidth: MediaQuery.of(context).size.width * 0.84,
                          ),
                          margin: const EdgeInsets.only(bottom: AppSpacing.md),
                          padding: const EdgeInsets.symmetric(
                            horizontal: 15,
                            vertical: 11,
                          ),
                          decoration: BoxDecoration(
                            color: mine
                                ? (isDark
                                      ? const Color(0xFF0A84FF)
                                      : theme.colorScheme.primary)
                                : (isDark
                                      ? const Color(0xFF171A21)
                                      : theme.colorScheme.surfaceContainerHigh),
                            border: mine
                                ? null
                                : Border.all(
                                    color: isDark
                                        ? Colors.white.withValues(alpha: 0.08)
                                        : theme.colorScheme.outlineVariant
                                              .withValues(alpha: 0.45),
                                  ),
                            borderRadius: BorderRadius.only(
                              topLeft: const Radius.circular(18),
                              topRight: const Radius.circular(18),
                              bottomLeft: Radius.circular(mine ? 18 : 6),
                              bottomRight: Radius.circular(mine ? 6 : 18),
                            ),
                          ),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              if (!mine)
                                Padding(
                                  padding: const EdgeInsets.only(bottom: 4),
                                  child: Text(
                                    _botName(note.from),
                                    style: theme.textTheme.labelSmall?.copyWith(
                                      color: isDark
                                          ? const Color(0xFF38BDF8)
                                          : theme.colorScheme.primary,
                                      fontWeight: FontWeight.w600,
                                    ),
                                  ),
                                ),
                              LinkifiedText(
                                note.text,
                                style: TextStyle(
                                  color: mine
                                      ? Colors.white
                                      : theme.colorScheme.onSurface,
                                  height: 1.45,
                                ),
                                linkStyle: mine
                                    ? const TextStyle(
                                        color: Colors.white,
                                        height: 1.45,
                                        fontWeight: FontWeight.w600,
                                        decoration: TextDecoration.underline,
                                        decorationColor: Colors.white,
                                      )
                                    : null,
                              ),
                              if (note.files.isNotEmpty)
                                Padding(
                                  padding: const EdgeInsets.only(top: 6),
                                  child: Wrap(
                                    spacing: 6,
                                    children: [
                                      for (final name in note.files)
                                        ActionChip(
                                          avatar: const Icon(
                                            Icons.attach_file,
                                            size: 14,
                                          ),
                                          label: Text(
                                            name,
                                            maxLines: 1,
                                            overflow: TextOverflow.ellipsis,
                                          ),
                                          onPressed: () => shareInboxFile(
                                            context,
                                            ref,
                                            note.from,
                                            note.id,
                                            name,
                                          ),
                                        ),
                                    ],
                                  ),
                                ),
                              Padding(
                                padding: const EdgeInsets.only(top: 6),
                                child: Row(
                                  mainAxisSize: MainAxisSize.min,
                                  children: [
                                    if (note.createdAt != null)
                                      Text(
                                        DateFormat(
                                          'MM-dd HH:mm',
                                        ).format(note.createdAt!.toLocal()),
                                        style: TextStyle(
                                          fontSize: 10.5,
                                          color: mine
                                              ? Colors.white.withValues(
                                                  alpha: 0.72,
                                                )
                                              : theme
                                                    .colorScheme
                                                    .onSurfaceVariant,
                                        ),
                                      ),
                                    if (note.text.trim().isNotEmpty) ...[
                                      const SizedBox(width: 8),
                                      InkWell(
                                        onTap: copyNote,
                                        borderRadius: BorderRadius.circular(6),
                                        child: Padding(
                                          padding: const EdgeInsets.all(2),
                                          child: Icon(
                                            Icons.copy_rounded,
                                            size: 13,
                                            color: mine
                                                ? Colors.white.withValues(
                                                    alpha: 0.78,
                                                  )
                                                : theme
                                                      .colorScheme
                                                      .onSurfaceVariant,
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
                      ),
                    );
                  },
                ),
              ),
            );
          },
        );
  }
}
