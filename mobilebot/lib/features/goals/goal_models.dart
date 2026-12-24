import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../assistant/assistant_api.dart';

/// SharedPreferences key storing the user's tracked goals.
const String trackedGoalsPrefsKey = 'maclawgo.tracked_goals.v1';

/// SharedPreferences key storing profile-sourced goal titles explicitly deleted
/// by the user so they are not re-imported on subsequent Hub syncs.
const String dismissedProfileGoalsPrefsKey =
    'maclawgo.dismissed_profile_goals.v1';

/// Life & work categories shown under Muse's "创建目标" section.
enum GoalCategory {
  health,
  relationships,
  finance,
  career,
  custom;

  String label({bool isZh = true}) => switch (this) {
    GoalCategory.health => isZh ? '健康' : 'Health',
    GoalCategory.relationships => isZh ? '人际关系' : 'Relationships',
    GoalCategory.finance => isZh ? '金融' : 'Finance',
    GoalCategory.career => isZh ? '事业' : 'Career',
    GoalCategory.custom => isZh ? '自定义' : 'Custom',
  };

  IconData get icon => switch (this) {
    GoalCategory.health => Icons.favorite_border_rounded,
    GoalCategory.relationships => Icons.people_outline_rounded,
    GoalCategory.finance => Icons.attach_money_rounded,
    GoalCategory.career => Icons.apartment_rounded,
    GoalCategory.custom => Icons.flag_outlined,
  };

  /// The exact Muse-style starter utterance when creating a goal in this category.
  String starterPrompt({bool isZh = true}) => switch (this) {
    GoalCategory.health =>
      isZh ? '我想设定一个健康目标' : 'I want to set a health goal',
    GoalCategory.relationships =>
      isZh ? '我想设定一个人际关系目标' : 'I want to set a relationships goal',
    GoalCategory.finance =>
      isZh ? '我想设定一个金融目标' : 'I want to set a finance goal',
    GoalCategory.career =>
      isZh ? '我想设定一个事业目标' : 'I want to set a career goal',
    GoalCategory.custom =>
      isZh ? '我想设定一个新的长期目标' : 'I want to set a new personal goal',
  };

  /// Guided follow-up question shown in the Muse-style dashed choice sheet.
  String guidedQuestion({bool isZh = true}) => switch (this) {
    GoalCategory.health =>
      isZh ? '好啊，你最想先往哪方面努力？' : 'Sure, which area do you want to focus on first?',
    GoalCategory.relationships =>
      isZh ? '好啊，你最想改善哪方面的关系？' : 'Which relationship area would you like to strengthen?',
    GoalCategory.finance =>
      isZh ? '好啊，你最想优先推进哪项财务目标？' : 'Which financial priority should we tackle first?',
    GoalCategory.career =>
      isZh ? '好啊，你目前最想在事业上突破什么？' : 'What career milestone do you want to focus on?',
    GoalCategory.custom =>
      isZh ? '你想追踪什么目标？' : 'What goal would you like to track?',
  };

  /// Curated Muse-style dashed options for quick 1-tap goal setup.
  List<String> guidedOptions({bool isZh = true}) => switch (this) {
    GoalCategory.health => isZh
        ? const ['改善睡眠和精力', '增加运动和体力', '管理体重']
        : const [
            'Improve sleep and energy',
            'Increase exercise and stamina',
            'Manage weight',
          ],
    GoalCategory.relationships => isZh
        ? const ['定期联系家人和重要朋友', '提升沟通与共情能力', '拓展高质量社交圈']
        : const [
            'Stay in regular touch with family & close friends',
            'Improve communication and empathy',
            'Build a stronger social circle',
          ],
    GoalCategory.finance => isZh
        ? const ['建立月度预算与储蓄习惯', '梳理投资组合与风险配置', '规划大额目标存钱计划']
        : const [
            'Build a monthly budget and savings habit',
            'Review investments and risk allocation',
            'Save toward a major milestone',
          ],
    GoalCategory.career => isZh
        ? const ['推进核心项目与关键里程碑', '系统提升专业技能与影响力', '梳理职业发展与下一阶段规划']
        : const [
            'Ship a core project milestone',
            'Level up key skills and visibility',
            'Plan my next career step',
          ],
    GoalCategory.custom => const [],
  };

  static GoalCategory fromName(String? raw) {
    for (final v in GoalCategory.values) {
      if (v.name == raw) return v;
    }
    return GoalCategory.custom;
  }
}

/// Core 4 categories displayed in the "创建目标" section, matching Muse.
const List<GoalCategory> kCreateGoalCategories = [
  GoalCategory.health,
  GoalCategory.relationships,
  GoalCategory.finance,
  GoalCategory.career,
];

/// A single tracked goal with its current execution status / next step.
class TrackedGoal {
  final String id;
  final String title;
  final String nextStep;
  final GoalCategory category;
  final bool completed;
  final bool fromProfile;
  final DateTime updatedAt;

  const TrackedGoal({
    required this.id,
    required this.title,
    this.nextStep = '',
    this.category = GoalCategory.custom,
    this.completed = false,
    this.fromProfile = false,
    required this.updatedAt,
  });

  TrackedGoal copyWith({
    String? title,
    String? nextStep,
    GoalCategory? category,
    bool? completed,
    bool? fromProfile,
    DateTime? updatedAt,
  }) => TrackedGoal(
    id: id,
    title: title ?? this.title,
    nextStep: nextStep ?? this.nextStep,
    category: category ?? this.category,
    completed: completed ?? this.completed,
    fromProfile: fromProfile ?? this.fromProfile,
    updatedAt: updatedAt ?? this.updatedAt,
  );

  Map<String, dynamic> toJson() => {
    'id': id,
    'title': title,
    'nextStep': nextStep,
    'category': category.name,
    'completed': completed,
    'fromProfile': fromProfile,
    'updatedAt': updatedAt.toIso8601String(),
  };

  factory TrackedGoal.fromJson(Map<String, dynamic> json) => TrackedGoal(
    id: (json['id'] as String?) ?? '',
    title: (json['title'] as String?) ?? '',
    nextStep: (json['nextStep'] as String?) ?? '',
    category: GoalCategory.fromName(json['category'] as String?),
    completed: json['completed'] == true,
    fromProfile: json['fromProfile'] == true,
    updatedAt:
        DateTime.tryParse((json['updatedAt'] as String?) ?? '') ??
        DateTime.now(),
  );

  /// Builds a concise prompt to continue executing this goal in chat.
  String buildAdvancePrompt({bool isZh = true}) {
    final trimmedStep = nextStep.trim();
    if (isZh) {
      if (trimmedStep.isNotEmpty) {
        return '继续推进目标「$title」：当前状态是「$trimmedStep」。请帮我给出下一步具体行动并带我推进。';
      }
      return '继续推进目标「$title」，请帮我拆解接下来的具体步骤并给出一份可执行的检查清单。';
    }
    if (trimmedStep.isNotEmpty) {
      return 'Let\'s advance my goal "$title" (current status: "$trimmedStep"). Give me the next concrete actions and walk me through them.';
    }
    return 'Let\'s advance my goal "$title". Break down the next concrete steps and give me an actionable checklist.';
  }
}

class GoalsState {
  final List<TrackedGoal> goals;
  final Set<String> dismissedProfileTitles;
  final bool loading;
  final bool syncedProfile;

  const GoalsState({
    this.goals = const [],
    this.dismissedProfileTitles = const {},
    this.loading = false,
    this.syncedProfile = false,
  });

  List<TrackedGoal> get activeGoals =>
      goals.where((g) => !g.completed).toList();

  List<TrackedGoal> get completedGoals =>
      goals.where((g) => g.completed).toList();

  GoalsState copyWith({
    List<TrackedGoal>? goals,
    Set<String>? dismissedProfileTitles,
    bool? loading,
    bool? syncedProfile,
  }) => GoalsState(
    goals: goals ?? this.goals,
    dismissedProfileTitles:
        dismissedProfileTitles ?? this.dismissedProfileTitles,
    loading: loading ?? this.loading,
    syncedProfile: syncedProfile ?? this.syncedProfile,
  );
}

/// Pure helper that merges Hub user-profile `current_goals` into existing
/// locally persisted goals without duplicating titles or resurrecting deleted
/// profile goals.
List<TrackedGoal> mergeProfileGoals({
  required List<TrackedGoal> existing,
  required Map<String, dynamic> profileDoc,
  Set<String> dismissedTitles = const {},
  bool isZh = true,
  DateTime? now,
}) {
  final dims = profileDoc['dimensions'];
  if (dims is! Map) return existing;
  final rawGoals = dims['current_goals'];
  if (rawGoals is! Map) return existing;

  final liveValues = AssistantApi.profileDimLiveValues(
    rawGoals,
    dimName: 'current_goals',
  );
  if (liveValues.isEmpty) return existing;

  final existingLower = <String>{
    for (final g in existing) g.title.trim().toLowerCase(),
  };
  final dismissedLower = <String>{
    for (final t in dismissedTitles) t.trim().toLowerCase(),
  };
  final ts = now ?? DateTime.now();

  final added = <TrackedGoal>[];
  for (var i = 0; i < liveValues.length; i++) {
    final title = liveValues[i].trim();
    if (title.isEmpty) continue;
    final key = title.toLowerCase();
    if (existingLower.contains(key) || dismissedLower.contains(key)) continue;
    existingLower.add(key);
    added.add(
      TrackedGoal(
        id: 'profile_${title.hashCode.abs()}_$i',
        title: title,
        nextStep: isZh
            ? '来自你的用户画像主线目标，点击即可继续推进或更新当前进度。'
            : 'Synced from your profile goals. Tap to continue or update progress.',
        category: _inferCategory(title),
        fromProfile: true,
        updatedAt: ts,
      ),
    );
  }

  if (added.isEmpty) return existing;
  return [...existing, ...added];
}

GoalCategory _inferCategory(String title) {
  final lower = title.toLowerCase();
  if (lower.contains('睡眠') ||
      lower.contains('运动') ||
      lower.contains('减脂') ||
      lower.contains('体重') ||
      lower.contains('健康') ||
      lower.contains('health') ||
      lower.contains('sleep') ||
      lower.contains('fitness')) {
    return GoalCategory.health;
  }
  if (lower.contains('理财') ||
      lower.contains('投资') ||
      lower.contains('储蓄') ||
      lower.contains('预算') ||
      lower.contains('金融') ||
      lower.contains('finance') ||
      lower.contains('budget') ||
      lower.contains('invest')) {
    return GoalCategory.finance;
  }
  if (lower.contains('家人') ||
      lower.contains('朋友') ||
      lower.contains('沟通') ||
      lower.contains('社交') ||
      lower.contains('关系') ||
      lower.contains('family') ||
      lower.contains('friend') ||
      lower.contains('relationship')) {
    return GoalCategory.relationships;
  }
  return GoalCategory.career;
}

class GoalsNotifier extends StateNotifier<GoalsState> {
  final Ref _ref;
  bool _initialized = false;

  GoalsNotifier(this._ref) : super(const GoalsState(loading: true)) {
    _init();
  }

  Future<void> _init() async {
    if (_initialized) return;
    _initialized = true;
    try {
      final prefs = await SharedPreferences.getInstance();
      final raw = prefs.getString(trackedGoalsPrefsKey);
      final dismissed =
          prefs.getStringList(dismissedProfileGoalsPrefsKey)?.toSet() ??
          const <String>{};
      final loaded = <TrackedGoal>[];
      if (raw != null && raw.isNotEmpty) {
        final decoded = jsonDecode(raw);
        if (decoded is List) {
          for (final item in decoded) {
            if (item is Map) {
              final g = TrackedGoal.fromJson(
                Map<String, dynamic>.from(item),
              );
              if (g.title.trim().isNotEmpty) loaded.add(g);
            }
          }
        }
      }
      state = state.copyWith(
        goals: loaded,
        dismissedProfileTitles: dismissed,
        loading: false,
      );
      await syncFromProfile();
    } catch (_) {
      state = state.copyWith(loading: false);
    }
  }

  Future<void> syncFromProfile({bool isZh = true}) async {
    final api = _ref.read(assistantApiProvider);
    if (api == null) return;
    try {
      final doc = await api.fetchDesktopUserProfile();
      final merged = mergeProfileGoals(
        existing: state.goals,
        profileDoc: doc,
        dismissedTitles: state.dismissedProfileTitles,
        isZh: isZh,
      );
      final changed = merged.length != state.goals.length;
      state = state.copyWith(goals: merged, syncedProfile: true);
      if (changed) {
        await _persist();
      }
    } catch (_) {
      // Soft-fail: keep local goals usable even when Hub is unreachable.
    }
  }

  Future<TrackedGoal> addGoal({
    required String title,
    String nextStep = '',
    GoalCategory category = GoalCategory.custom,
  }) async {
    final trimmed = title.trim();
    final now = DateTime.now();
    final goal = TrackedGoal(
      id: 'goal_${now.microsecondsSinceEpoch}',
      title: trimmed,
      nextStep: nextStep.trim(),
      category: category,
      updatedAt: now,
    );
    state = state.copyWith(goals: [goal, ...state.goals]);
    await _persist();
    return goal;
  }

  Future<void> toggleCompleted(String id) async {
    final now = DateTime.now();
    state = state.copyWith(
      goals: [
        for (final g in state.goals)
          if (g.id == id)
            g.copyWith(completed: !g.completed, updatedAt: now)
          else
            g,
      ],
    );
    await _persist();
  }

  Future<void> updateGoal(
    String id, {
    String? title,
    String? nextStep,
  }) async {
    final now = DateTime.now();
    state = state.copyWith(
      goals: [
        for (final g in state.goals)
          if (g.id == id)
            g.copyWith(
              title: title?.trim().isNotEmpty == true ? title!.trim() : g.title,
              nextStep: nextStep != null ? nextStep.trim() : g.nextStep,
              updatedAt: now,
            )
          else
            g,
      ],
    );
    await _persist();
  }

  Future<void> removeGoal(String id) async {
    final target = state.goals.where((g) => g.id == id).firstOrNull;
    final nextDismissed = Set<String>.from(state.dismissedProfileTitles);
    if (target != null && target.fromProfile) {
      nextDismissed.add(target.title.trim());
    }
    state = state.copyWith(
      goals: state.goals.where((g) => g.id != id).toList(),
      dismissedProfileTitles: nextDismissed,
    );
    await _persist();
  }

  Future<void> _persist() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      final encoded = jsonEncode(state.goals.map((g) => g.toJson()).toList());
      await prefs.setString(trackedGoalsPrefsKey, encoded);
      await prefs.setStringList(
        dismissedProfileGoalsPrefsKey,
        state.dismissedProfileTitles.toList(),
      );
    } catch (_) {
      // Ignore storage errors in restricted test environments.
    }
  }
}

final goalsProvider = StateNotifierProvider<GoalsNotifier, GoalsState>(
  (ref) {
    // Re-sync when user profile hints are updated/cleared.
    ref.watch(profileHintsEpochProvider);
    return GoalsNotifier(ref);
  },
);
