import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../core/api/mobile_bootstrap.dart';
import '../core/api/mobile_credits.dart';
import '../core/settings/app_preferences_model.dart';
import '../core/shared_intents/mobile_shared_intent.dart';
import '../core/shared_intents/shared_intent_bootstrap.dart';
import '../features/account/account_mcp_screen.dart';
import '../features/account/account_skills_screen.dart';
import '../features/account/system_doctor_screen.dart';
import '../features/assistant/assistant_controller.dart';
import '../features/auth/session_controller.dart';
import '../features/bots/bots_controller.dart';
import '../features/memory/local_memory_sheet.dart';
import '../features/tasks/mobile_jobs_provider.dart';
import '../l10n/app_strings.dart';
import 'theme.dart';

class AppShell extends ConsumerStatefulWidget {
  final Widget child;

  const AppShell({super.key, required this.child});

  @override
  ConsumerState<AppShell> createState() => _AppShellState();
}

class _AppShellState extends ConsumerState<AppShell> {
  @override
  void initState() {
    super.initState();
    ref.listenManual<MobileSharedIntent?>(
      mobileSharedIntentProvider,
      (previous, next) {
        if (next == null) return;
        _routeSharedIntent(next);
      },
      fireImmediately: true,
    );
  }

  void _routeSharedIntent(MobileSharedIntent intent) {
    final session = ref.read(sessionControllerProvider).valueOrNull;
    final features = session?.bootstrap?.features ?? defaultMobileFeatures;
    final strings = ref.read(appStringsProvider);
    final target = sharedIntentTargetPath(intent, features);
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      context.go(target);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text(
            intent.opensDocuments
                ? strings.sharedFileReceived
                : strings.sharedContentReceived,
          ),
        ),
      );
      if (!sharedIntentCanBeConsumedAtTarget(intent, target)) {
        ref.read(mobileSharedIntentProvider.notifier).clear(intent.id);
      }
    });
  }

  Widget _buildTabIcon(
    MobileAppTab tab, {
    required bool selected,
    required int activeJobsCount,
    required bool hasBotActivity,
  }) {
    final iconWidget = Icon(
      selected ? (tab.selectedIcon ?? tab.icon) : tab.icon,
      fill: selected ? 1 : 0,
    );
    if (tab.feature == 'tasks' && activeJobsCount > 0) {
      return Badge(
        label: Text(activeJobsCount > 99 ? '99+' : '$activeJobsCount'),
        child: iconWidget,
      );
    }
    if (tab.feature == 'bots' && hasBotActivity) {
      return Badge(
        smallSize: 8,
        child: iconWidget,
      );
    }
    return iconWidget;
  }

  @override
  Widget build(BuildContext context) {
    final session = ref.watch(sessionControllerProvider).valueOrNull;
    final features = session?.bootstrap?.features ?? defaultMobileFeatures;
    final bootstrap = session?.bootstrap;
    final strings = ref.watch(appStringsProvider);
    final tabs = mobileAppTabsForFeatures(
      features,
      bootstrap: bootstrap,
      strings: strings,
    );

    final activeJobsCount =
        ref.watch(mobileJobsProvider).valueOrNull?.activeCount ?? 0;
    final botActivity = ref.watch(botActivityProvider);
    final hasBotActivity =
        botActivity.running.isNotEmpty || botActivity.awaitingUser.isNotEmpty;

    final location = GoRouterState.of(context).uri.path;
    final index = tabs.indexWhere((tab) => location.startsWith(tab.path));
    final selectedIndex = index < 0 ? 0 : index;

    final scheme = Theme.of(context).colorScheme;
    final dark = Theme.of(context).brightness == Brightness.dark;
    final navColor = Theme.of(context).navigationBarTheme.backgroundColor ??
        (dark ? MaClawColors.darkCard : scheme.surface);
    return Scaffold(
      resizeToAvoidBottomInset: true,
      drawer: _WorkspaceDrawer(
        currentPath: location,
        tabs: tabs,
        features: features,
        activeJobsCount: activeJobsCount,
        hasBotActivity: hasBotActivity,
      ),
      body: SafeArea(
        bottom: false,
        child: widget.child,
      ),
      bottomNavigationBar: Material(
        color: navColor,
        elevation: 0,
        child: DecoratedBox(
          decoration: BoxDecoration(
            color: navColor,
            border: Border(
              top: BorderSide(
                color: scheme.outlineVariant.withValues(alpha: 0.75),
                width: 0.8,
              ),
            ),
          ),
          child: SafeArea(
            top: false,
            child: NavigationBar(
              selectedIndex: selectedIndex,
              onDestinationSelected: (next) => context.go(tabs[next].path),
              destinations: [
                for (final tab in tabs)
                  NavigationDestination(
                    icon: _buildTabIcon(
                      tab,
                      selected: false,
                      activeJobsCount: activeJobsCount,
                      hasBotActivity: hasBotActivity,
                    ),
                    selectedIcon: _buildTabIcon(
                      tab,
                      selected: true,
                      activeJobsCount: activeJobsCount,
                      hasBotActivity: hasBotActivity,
                    ),
                    label: tab.label,
                  ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// WorkBuddy & MacLaw-GUI aligned slide-out workspace navigation drawer.
///
/// Groups multi-tab AI conversations, core workspace tabs, and desktop-aligned
/// extensions (Servers, MCP, Skills, Memory) in one clean lateral rail.
class _WorkspaceDrawer extends ConsumerWidget {
  final String currentPath;
  final List<MobileAppTab> tabs;
  final MobileFeatures features;
  final int activeJobsCount;
  final bool hasBotActivity;

  const _WorkspaceDrawer({
    required this.currentPath,
    required this.tabs,
    required this.features,
    required this.activeJobsCount,
    required this.hasBotActivity,
  });

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final scheme = Theme.of(context).colorScheme;
    final text = Theme.of(context).textTheme;
    final session = ref.watch(sessionControllerProvider).valueOrNull;
    final assistantTabs = ref.watch(assistantTabsProvider);
    final user = session?.bootstrap?.user;
    final userLabel = (user?.email.trim().isNotEmpty ?? false)
        ? user!.email.trim()
        : (user?.phoneNumber.trim() ?? '');
    final planName = session?.bootstrap?.entitlements.plan.trim() ?? '';

    void goRoute(String path) {
      Navigator.of(context).pop();
      context.go(path);
    }

    void pushSubpage(Widget page) {
      Navigator.of(context).pop();
      Navigator.of(context).push(
        MaterialPageRoute<void>(
          builder: (_) => Scaffold(
            appBar: AppBar(toolbarHeight: 48),
            body: SafeArea(top: false, child: page),
          ),
        ),
      );
    }

    return Drawer(
      width: 304,
      child: SafeArea(
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(18, 16, 16, 12),
              child: Row(
                children: [
                  Container(
                    width: 40,
                    height: 40,
                    decoration: BoxDecoration(
                      color: scheme.primaryContainer,
                      borderRadius: BorderRadius.circular(12),
                    ),
                    padding: const EdgeInsets.all(6),
                    child: Image.asset(
                      'assets/images/maclaw_logo.png',
                      fit: BoxFit.contain,
                      errorBuilder: (_, __, ___) => Icon(
                        Icons.auto_awesome_rounded,
                        color: scheme.primary,
                        size: 22,
                      ),
                    ),
                  ),
                  const SizedBox(width: 12),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Row(
                          children: [
                            Text(
                              'MaClaw GO',
                              style: text.titleMedium?.copyWith(
                                fontWeight: FontWeight.w700,
                              ),
                            ),
                            if (planName.isNotEmpty) ...[
                              const SizedBox(width: 6),
                              Container(
                                padding: const EdgeInsets.symmetric(
                                  horizontal: 6,
                                  vertical: 2,
                                ),
                                decoration: BoxDecoration(
                                  color: scheme.primaryContainer,
                                  borderRadius: BorderRadius.circular(6),
                                ),
                                child: Text(
                                  planName,
                                  style: text.labelSmall?.copyWith(
                                    color: scheme.onPrimaryContainer,
                                    fontWeight: FontWeight.w600,
                                    fontSize: 10,
                                  ),
                                ),
                              ),
                            ],
                          ],
                        ),
                        if (userLabel.isNotEmpty)
                          Text(
                            userLabel,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: text.bodySmall?.copyWith(
                              color: scheme.onSurfaceVariant,
                            ),
                          ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 10),
              child: FilledButton.tonalIcon(
                onPressed: () {
                  ref.read(assistantTabsProvider.notifier).addTab();
                  goRoute('/assistant');
                },
                icon: const Icon(Icons.add_comment_outlined, size: 18),
                label: const Text('新建 AI 对话'),
              ),
            ),
            const Divider(),
            Expanded(
              child: ListView(
                padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
                children: [
                  _DrawerSectionLabel(label: '当前对话'),
                  for (final tab in assistantTabs.tabs)
                    _DrawerNavItem(
                      icon: tab.primary
                          ? Icons.chat_bubble_outline_rounded
                          : Icons.forum_outlined,
                      label: tab.title,
                      selected: currentPath.startsWith('/assistant') &&
                          assistantTabs.activeTabId == tab.id,
                      onTap: () {
                        ref.read(assistantTabsProvider.notifier).activate(tab.id);
                        goRoute('/assistant');
                      },
                    ),
                  const SizedBox(height: 10),
                  _DrawerSectionLabel(label: '工作台'),
                  for (final tab in tabs)
                    _DrawerNavItem(
                      icon: tab.icon,
                      label: tab.label,
                      selected: currentPath.startsWith(tab.path),
                      badgeText: tab.feature == 'tasks' && activeJobsCount > 0
                          ? '$activeJobsCount'
                          : null,
                      showDot: tab.feature == 'bots' && hasBotActivity,
                      onTap: () => goRoute(tab.path),
                    ),
                  const SizedBox(height: 10),
                  _DrawerSectionLabel(label: '扩展与工具'),
                  if (features.backendSshSessions)
                    _DrawerNavItem(
                      icon: Icons.terminal_rounded,
                      label: '远程服务器',
                      selected: currentPath.startsWith('/servers'),
                      onTap: () => goRoute('/servers'),
                    ),
                  _DrawerNavItem(
                    icon: Icons.extension_outlined,
                    label: 'MCP 连接器',
                    onTap: () => pushSubpage(const AccountMcpScreen()),
                  ),
                  _DrawerNavItem(
                    icon: Icons.auto_awesome_outlined,
                    label: 'Agent 技能',
                    onTap: () => pushSubpage(const AccountSkillsScreen()),
                  ),
                  _DrawerNavItem(
                    icon: Icons.bookmarks_outlined,
                    label: '我的记忆',
                    onTap: () {
                      Navigator.of(context).pop();
                      showLocalMemoryListSheet(context, ref);
                    },
                  ),
                  _DrawerNavItem(
                    icon: Icons.health_and_safety_outlined,
                    label: '系统诊断',
                    onTap: () => pushSubpage(const SystemDoctorScreen()),
                  ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _DrawerSectionLabel extends StatelessWidget {
  final String label;

  const _DrawerSectionLabel({required this.label});

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 6, 12, 4),
      child: Text(
        label,
        style: Theme.of(context).textTheme.labelSmall?.copyWith(
              color: scheme.onSurfaceVariant,
              fontWeight: FontWeight.w600,
              letterSpacing: 0.3,
            ),
      ),
    );
  }
}

class _DrawerNavItem extends StatelessWidget {
  final IconData icon;
  final String label;
  final bool selected;
  final String? badgeText;
  final bool showDot;
  final VoidCallback onTap;

  const _DrawerNavItem({
    required this.icon,
    required this.label,
    required this.onTap,
    this.selected = false,
    this.badgeText,
    this.showDot = false,
  });

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final text = Theme.of(context).textTheme;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 1.5),
      child: Material(
        color: selected ? scheme.primaryContainer : Colors.transparent,
        borderRadius: BorderRadius.circular(10),
        child: InkWell(
          borderRadius: BorderRadius.circular(10),
          onTap: onTap,
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
            child: Row(
              children: [
                Icon(
                  icon,
                  size: 19,
                  color: selected ? scheme.primary : scheme.onSurfaceVariant,
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: Text(
                    label,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: text.bodyMedium?.copyWith(
                      fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
                      color: selected
                          ? scheme.onPrimaryContainer
                          : scheme.onSurface,
                    ),
                  ),
                ),
                if (badgeText != null)
                  Container(
                    padding: const EdgeInsets.symmetric(
                      horizontal: 7,
                      vertical: 2,
                    ),
                    decoration: BoxDecoration(
                      color: scheme.primary,
                      borderRadius: BorderRadius.circular(10),
                    ),
                    child: Text(
                      badgeText!,
                      style: text.labelSmall?.copyWith(
                        color: scheme.onPrimary,
                        fontWeight: FontWeight.w600,
                        fontSize: 11,
                      ),
                    ),
                  )
                else if (showDot)
                  Container(
                    width: 8,
                    height: 8,
                    decoration: BoxDecoration(
                      color: scheme.secondary,
                      shape: BoxShape.circle,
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

const defaultMobileFeatures = MobileFeatures(
  search: true,
  documents: true,
  tasks: true,
  backendSshSessions: true,
  digitalEmployees: true,
  pushNotifications: false,
  bots: true,
);

List<MobileAppTab> mobileAppTabsForFeatures(
  MobileFeatures features, {
  MobileBootstrap? bootstrap,
  AppStrings? strings,
}) {
  // Unit tests omit strings; default Chinese keeps existing expectations stable.
  final s = strings ?? AppStrings.forLanguage(appLanguageChinese);
  final twin = usesDigitalTwinAssistant(bootstrap);
  final assistantLabel = twin ? s.tabTwin : s.tabAssistant;
  // Bottom IA: assistant | documents | tasks | employees | bots | account
  final all = <MobileAppTab>[
    MobileAppTab(
      '/assistant',
      assistantLabel,
      Icons.chat_bubble_outline,
      'assistant',
      selectedIcon: Icons.chat_bubble,
    ),
    MobileAppTab(
      '/documents',
      s.tabDocuments,
      Icons.description_outlined,
      'documents',
      selectedIcon: Icons.description,
    ),
    MobileAppTab(
      '/tasks',
      s.tabTasks,
      Icons.task_alt_outlined,
      'tasks',
      selectedIcon: Icons.task_alt,
    ),
    MobileAppTab(
      '/employees',
      s.tabEmployees,
      Icons.smart_toy_outlined,
      'employees',
      selectedIcon: Icons.smart_toy,
    ),
    MobileAppTab(
      '/bots',
      s.tabBots,
      Icons.forum_outlined,
      'bots',
      selectedIcon: Icons.forum,
    ),
    MobileAppTab(
      '/account',
      s.tabAccount,
      Icons.person_outline,
      'account',
      selectedIcon: Icons.person,
    ),
  ];
  final tabs = all.where((tab) => tab.enabledBy(features)).toList();
  if (tabs.isEmpty) {
    return [
      MobileAppTab(
        '/account',
        s.tabAccount,
        Icons.person_outline,
        'account',
        selectedIcon: Icons.person,
      ),
    ];
  }
  return tabs;
}

String mobileInitialPathForFeatures(MobileFeatures features) {
  return mobileAppTabsForFeatures(features).first.path;
}

bool mobilePathEnabledForFeatures(String path, MobileFeatures features) {
  if (path.startsWith('/llm-setup')) return true;
  if (path.startsWith('/servers')) return features.backendSshSessions;
  return mobileAppTabsForFeatures(features)
      .any((tab) => path.startsWith(tab.path));
}

String sharedIntentTargetPath(
  MobileSharedIntent intent,
  MobileFeatures features,
) {
  if (intent.opensDocuments) {
    // Prefer the primary documents tab when available.
    if (features.documents) {
      return '/documents';
    }
    if (features.tasks) {
      return '/tasks';
    }
    return _firstEnabledPathExcept(features, {'/assistant', '/documents', '/tasks'});
  }
  if (intent.opensAssistant && features.assistant) {
    return '/assistant';
  }
  return mobileInitialPathForFeatures(features);
}

bool sharedIntentCanBeConsumedAtTarget(
  MobileSharedIntent intent,
  String targetPath,
) {
  if (intent.opensDocuments) {
    return targetPath.startsWith('/documents') ||
        targetPath.startsWith('/tasks');
  }
  if (intent.opensAssistant) {
    return targetPath.startsWith('/assistant');
  }
  return false;
}

String _firstEnabledPathExcept(MobileFeatures features, Set<String> excluded) {
  final tabs = mobileAppTabsForFeatures(features);
  for (final tab in tabs) {
    if (!excluded.contains(tab.path)) {
      return tab.path;
    }
  }
  return mobileInitialPathForFeatures(features);
}

class MobileAppTab {
  final String path;
  final String label;
  final IconData icon;
  final String feature;
  final IconData? selectedIcon;

  const MobileAppTab(
    this.path,
    this.label,
    this.icon,
    this.feature, {
    this.selectedIcon,
  });

  bool enabledBy(MobileFeatures features) {
    return switch (feature) {
      'assistant' => true,
      'search' => features.search,
      'tasks' => features.tasks,
      'documents' => features.documents,
      'employees' => features.digitalEmployees,
      'bots' => features.bots,
      _ => true,
    };
  }
}

// Labels exported for tests (Chinese canonical; effective UI uses AppStrings).
String get mobileAssistantTabLabelOfficial =>
    AppStrings.forLanguage(appLanguageChinese).tabAssistant;
String get mobileTwinTabLabel =>
    AppStrings.forLanguage(appLanguageChinese).tabTwin;
String get mobileDocumentsTabLabel =>
    AppStrings.forLanguage(appLanguageChinese).tabDocuments;
String get mobileTasksTabLabel =>
    AppStrings.forLanguage(appLanguageChinese).tabTasks;
String get mobileEmployeesTabLabel =>
    AppStrings.forLanguage(appLanguageChinese).tabEmployees;
String get mobileBotsTabLabel =>
    AppStrings.forLanguage(appLanguageChinese).tabBots;
String get mobileAccountTabLabel =>
    AppStrings.forLanguage(appLanguageChinese).tabAccount;
