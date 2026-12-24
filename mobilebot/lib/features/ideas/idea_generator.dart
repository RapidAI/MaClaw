import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../assistant/assistant_api.dart';

/// Category bucket for Muse-style Ideas.
enum IdeaCategory { personalized, automation, daily }

/// One actionable suggestion row in the Muse-style "点子" (Ideas) feed.
class ProfileIdea {
  final String id;
  final String title;
  final String description;
  final String prompt;
  final IconData icon;
  final Color accentColor;
  final IdeaCategory category;

  /// Human-readable label of the user-profile dimension that inspired this
  /// idea (empty for curated evergreen ideas).
  final String sourceDimensionLabel;

  const ProfileIdea({
    required this.id,
    required this.title,
    required this.description,
    required this.prompt,
    required this.icon,
    required this.accentColor,
    required this.category,
    this.sourceDimensionLabel = '',
  });

  bool get isPersonalized => sourceDimensionLabel.isNotEmpty;
}

/// Result of synthesizing ideas from the Hub-synced desktop user profile.
class ProfileIdeasBundle {
  final List<ProfileIdea> ideas;
  final int activeDimensionCount;
  final List<String> profileTags;
  final int tabooCount;

  const ProfileIdeasBundle({
    required this.ideas,
    required this.activeDimensionCount,
    required this.profileTags,
    required this.tabooCount,
  });

  bool get hasProfile => activeDimensionCount > 0;
}

/// Optional handoff prompt when a user taps an idea from the standalone Ideas
/// screen to launch it in Assistant.
final pendingIdeaPromptProvider = StateProvider<String?>((ref) => null);

/// Loads the Hub-synced desktop user profile and synthesizes personalized
/// Muse-style ideas. Re-runs automatically whenever [profileHintsEpochProvider]
/// increments (for example after clearing the profile).
final profileIdeasProvider =
    FutureProvider.autoDispose<ProfileIdeasBundle>((ref) async {
      ref.watch(profileHintsEpochProvider);
      final api = ref.watch(assistantApiProvider);
      Map<String, dynamic> doc = const {};
      if (api != null) {
        try {
          doc = await api.fetchDesktopUserProfile();
        } on Object {
          doc = const {};
        }
      }
      return generateIdeasFromProfile(doc, isZh: true);
    });

/// Pure, testable idea generator grounded in the Hub user-profile document.
///
/// Reads live (non-tombstoned, non-cleared) values via
/// [AssistantApi.profileDimLiveValues], enforces `taboos` filtering via
/// [AssistantApi.profileTabooKeyword], and weaves `delivery_preferences` /
/// `communication_style` into every generated prompt.
ProfileIdeasBundle generateIdeasFromProfile(
  Map<String, dynamic> doc, {
  bool isZh = true,
}) {
  final rawDims = doc['dimensions'];
  final dims = rawDims is Map ? rawDims : const <String, dynamic>{};

  List<String> live(String key) {
    final dim = dims[key];
    if (dim is! Map) return const [];
    return AssistantApi.profileDimLiveValues(dim, dimName: key);
  }

  // 1. Collect taboos first so neither personalized nor fallback ideas violate them.
  final tabooKeywords = <String>{};
  for (final phrase in live('taboos')) {
    final kw = AssistantApi.profileTabooKeyword(phrase);
    final folded = (kw.isNotEmpty ? kw : phrase).trim().toLowerCase();
    if (folded.isNotEmpty) tabooKeywords.add(folded);
  }

  bool isBlocked(String text) {
    if (tabooKeywords.isEmpty) return false;
    final lower = text.toLowerCase();
    for (final taboo in tabooKeywords) {
      if (taboo.isNotEmpty && lower.contains(taboo)) return true;
    }
    return false;
  }

  final goals = live('current_goals');
  final domains = live('domain_expertise');
  final tools = live('tool_preferences');
  final workPatterns = live('work_patterns');
  final rhythms = live('collaboration_rhythm');
  final deliveryPrefs = live('delivery_preferences');
  final commStyles = live('communication_style');

  // Count how many non-empty profile dimensions exist.
  var activeDimensions = 0;
  for (final key in const [
    'current_goals',
    'domain_expertise',
    'tool_preferences',
    'work_patterns',
    'collaboration_rhythm',
    'delivery_preferences',
    'communication_style',
    'technical_level',
    'preferred_languages',
    'taboos',
  ]) {
    if (live(key).isNotEmpty) activeDimensions++;
  }

  final profileTags = <String>[
    ...goals.take(2),
    ...domains.take(2),
    ...tools.take(2),
  ];

  // Build style instruction suffix from delivery_preferences / communication_style.
  final styleParts = <String>[
    ...deliveryPrefs.take(2),
    ...commStyles.take(1),
  ];
  final styleSuffix = styleParts.isEmpty
      ? ''
      : (isZh
          ? '\n（请按我的偏好输出：${styleParts.join('、')}）'
          : '\n(Please match my preference: ${styleParts.join(', ')})');

  final ideas = <ProfileIdea>[];
  void addIfAllowed(ProfileIdea idea) {
    if (isBlocked('${idea.title}\n${idea.description}\n${idea.prompt}')) {
      return;
    }
    if (ideas.any((e) => e.id == idea.id)) return;
    ideas.add(idea);
  }

  // 2. Personalized ideas from current_goals
  for (var i = 0; i < goals.length && i < 2; i++) {
    final goal = goals[i];
    addIfAllowed(
      ProfileIdea(
        id: 'goal-plan-$i',
        title: isZh
            ? '我可以围绕「$goal」帮你拆解本周里程碑与行动清单'
            : 'I can break down "$goal" into this week\'s milestones and action items',
        description: isZh
            ? '结合你当前的主线目标，梳理优先级、关键阻塞点与可委派给定时任务的步骤。'
            : 'Prioritize next steps, spot blockers, and identify tasks to automate for this goal.',
        prompt: isZh
            ? '请围绕我当前的主线目标「$goal」，帮我拆解本周的 3 个关键里程碑、每日可执行清单以及需要注意的风险点。$styleSuffix'
            : 'Help me break down my current goal "$goal" into 3 key milestones, a daily action checklist, and top risks.$styleSuffix',
        icon: Icons.flag_rounded,
        accentColor: const Color(0xFF3B82F6),
        category: IdeaCategory.personalized,
        sourceDimensionLabel: isZh ? '当前主线与目标' : 'Current Goals',
      ),
    );
  }

  // 3. Personalized ideas from domain_expertise
  if (domains.isNotEmpty) {
    final primaryDomain = domains.first;
    final domainSummary = domains.take(2).join(' / ');
    addIfAllowed(
      ProfileIdea(
        id: 'domain-brief',
        title: isZh
            ? '我可以为你整理「$primaryDomain」本周前沿动态与关键洞察'
            : 'I can compile a weekly frontier digest for $primaryDomain',
        description: isZh
            ? '自动联网检索 $domainSummary 方向的最新趋势、工具更新与实战案例，并提炼可直接落地的建议。'
            : 'Search the latest updates, tools, and practical takeaways across $domainSummary.',
        prompt: isZh
            ? '请联网检索「$domainSummary」领域的最新动态、关键技术/行业进展与值得关注的案例，帮我整理一份结构化简报。$styleSuffix'
            : 'Research the latest developments and practical insights in $domainSummary and compile a structured brief.$styleSuffix',
        icon: Icons.auto_awesome_rounded,
        accentColor: const Color(0xFF8B5CF6),
        category: IdeaCategory.personalized,
        sourceDimensionLabel: isZh ? '领域与专长' : 'Domain Expertise',
      ),
    );
  }

  // 4. Personalized ideas from tool_preferences
  if (tools.isNotEmpty) {
    final toolText = tools.take(2).join('、');
    addIfAllowed(
      ProfileIdea(
        id: 'tool-workflow',
        title: isZh
            ? '我可以结合 $toolText 为你设计一套高频自动化工作流'
            : 'I can design a repeatable automation workflow around $toolText',
        description: isZh
            ? '针对你常用的工具链，生成可复用的检查清单、快捷指令或定时执行方案，减少重复操作。'
            : 'Build reusable checklists, commands, or scheduled automations tailored to your stack.',
        prompt: isZh
            ? '我平时常用 $toolText。请结合这些工具帮我设计一套能显著提效的日常自动化工作流与可直接复用的模板。$styleSuffix'
            : 'I frequently use $toolText. Design a high-leverage daily automation workflow and reusable templates for them.$styleSuffix',
        icon: Icons.handyman_rounded,
        accentColor: const Color(0xFF0EA5E9),
        category: IdeaCategory.automation,
        sourceDimensionLabel: isZh ? '工具偏好' : 'Tool Preferences',
      ),
    );
  }

  // 5. Personalized ideas from work_patterns / collaboration_rhythm
  final rhythmSource = workPatterns.isNotEmpty ? workPatterns : rhythms;
  if (rhythmSource.isNotEmpty) {
    final pattern = rhythmSource.first;
    addIfAllowed(
      ProfileIdea(
        id: 'rhythm-checkin',
        title: isZh
            ? '我可以按你习惯的「$pattern」节奏，定时帮你做每日复盘与提醒'
            : 'I can run a daily review & reminder matching your "$pattern" rhythm',
        description: isZh
            ? '每天在固定时间汇总待办进度、风险项与次日安排，并可同步写入你的日程或待办清单。'
            : 'Summarize progress, risks, and tomorrow\'s priorities on a schedule that fits how you work.',
        prompt: isZh
            ? '请结合我偏好的协作/办事节奏「$pattern」，为我设计一套每日早间启动与晚间复盘模板，并说明如何设为定时提醒。$styleSuffix'
            : 'Based on my work rhythm "$pattern", create a morning kickoff and evening review template I can schedule daily.$styleSuffix',
        icon: Icons.schedule_rounded,
        accentColor: const Color(0xFF10B981),
        category: IdeaCategory.automation,
        sourceDimensionLabel:
            isZh ? (workPatterns.isNotEmpty ? '办事偏好' : '协作节奏') : 'Work Rhythm',
      ),
    );
  }

  // 6. Curated Muse-style evergreen ideas (filtered by taboos)
  addIfAllowed(
    ProfileIdea(
      id: 'evergreen-tour',
      title: isZh
          ? '初次使用 MBot？来看看我能替你完成哪些自动化任务'
          : 'New to MBot? See what automated workflows I can run for you',
      description: isZh
          ? '浏览网页、整理资料、连接你的桌面环境或按排期自动运行任务，一句话就能开始。'
          : 'Browse the web, organize files, connect to your desktop, or schedule recurring tasks.',
      prompt: isZh
          ? '请用简洁清晰的方式介绍一下你当前最擅长的 5 类能力，并针对每类给我一个马上可以试的示例指令。$styleSuffix'
          : 'Introduce your top 5 capabilities concisely and give me one ready-to-try prompt for each.$styleSuffix',
      icon: Icons.auto_fix_high_rounded,
      accentColor: const Color(0xFFF59E0B),
      category: IdeaCategory.daily,
    ),
  );

  addIfAllowed(
    ProfileIdea(
      id: 'evergreen-travel',
      title: isZh
          ? '我可以查找、对比并规划你的行程：航班、酒店与日程提醒'
          : 'I can research, compare, and organize your trip: flights, hotels, and calendar',
      description: isZh
          ? '告诉我目的地和时间。我会对比核心选项，整理成清晰行程表并帮你设好关键节点提醒。'
          : 'Tell me where and when. I will compare options and build a day-by-day itinerary with reminders.',
      prompt: isZh
          ? '请帮我规划一次出行行程：先问清楚我的目的地、出行日期、预算与偏好，然后对比航班/交通与住宿选项。$styleSuffix'
          : 'Help me plan a trip: ask for my destination, dates, budget, and preferences, then compare key options.$styleSuffix',
      icon: Icons.luggage_rounded,
      accentColor: const Color(0xFF14B8A6),
      category: IdeaCategory.daily,
    ),
  );

  addIfAllowed(
    ProfileIdea(
      id: 'evergreen-calendar-holidays',
      title: isZh
          ? '我可以帮你将重要假期、调休日与项目节点一键整理进日程'
          : 'I can organize holidays, workdays, and key milestones into your calendar',
      description: isZh
          ? '自动核对法定节假日与调休安排，为关键上班日或截止日期设置提前一天弹窗提醒。'
          : 'Verify holiday schedules and set one-day-ahead reminders for important workdays or deadlines.',
      prompt: isZh
          ? '请帮我整理接下来的重要法定节假日、调休上班日安排，并给出一份可直接导入日历的提醒计划。$styleSuffix'
          : 'Compile upcoming public holidays and key dates into a calendar-ready reminder schedule.$styleSuffix',
      icon: Icons.event_available_rounded,
      accentColor: const Color(0xFFEC4899),
      category: IdeaCategory.daily,
    ),
  );

  addIfAllowed(
    ProfileIdea(
      id: 'evergreen-digest',
      title: isZh
          ? '我可以每天定时为你生成行业资讯与待办晨报'
          : 'I can generate a scheduled morning briefing of news and priorities',
      description: isZh
          ? '聚合你关注的主题、未完成事项与今日重点，早上 3 分钟快速掌握全天节奏。'
          : 'Combine your focus topics, open items, and today\'s top priorities in a 3-minute brief.',
      prompt: isZh
          ? '请帮我定制一份每日 3 分钟晨报模板，包含我关注的重点领域动态、今日核心 3 件事与风险预警。$styleSuffix'
          : 'Create a 3-minute daily morning briefing template covering my focus topics, top 3 priorities, and alerts.$styleSuffix',
      icon: Icons.wb_sunny_rounded,
      accentColor: const Color(0xFF6366F1),
      category: IdeaCategory.automation,
    ),
  );

  return ProfileIdeasBundle(
    ideas: ideas,
    activeDimensionCount: activeDimensions,
    profileTags: profileTags,
    tabooCount: tabooKeywords.length,
  );
}
