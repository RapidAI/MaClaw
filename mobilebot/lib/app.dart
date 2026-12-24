import 'dart:async';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_animate/flutter_animate.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:package_info_plus/package_info_plus.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'core/app_links.dart';
import 'core/app_update.dart';
import 'core/deep_link.dart';
import 'core/platform.dart' show supportsSideloadUpdate;
import 'core/locale.dart';
import 'core/native_voice.dart';
import 'core/voice_engine.dart';
import 'core/providers.dart';
import 'core/theme.dart';
import 'core/ui_kit.dart';
import 'l10n/gen/app_localizations.dart';
import 'features/account/account_screen.dart';
import 'features/account/friends_screen.dart';
import 'features/account/update_dialog.dart';
import 'features/assistant/assistant_screen.dart';
import 'features/auth/login_screen.dart';
import 'features/bots/bot_chat_controller.dart';
import 'features/bots/bot_chat_screen.dart';
import 'features/bots/bot_demo_screen.dart';
import 'features/bots/bot_desktop_screen.dart';
import 'features/bots/bot_llm_screen.dart';
import 'features/bots/bot_models.dart';
import 'features/bots/bot_settings_screen.dart';
import 'features/bots/bots_controller.dart';
import 'features/bots/bots_screen.dart';
import 'features/cloud/cloud_models.dart';
import 'features/cloud/cloud_screen.dart';
import 'features/bubao/bubao_status_screen.dart';
import 'features/goals/goals_screen.dart';
import 'features/ideas/ideas_screen.dart';
import 'features/remote/remote_models.dart';
import 'features/remote/remote_screen.dart';
import 'features/remote/remote_task_screen.dart';
import 'features/rooms/rooms_screen.dart';
import 'features/status/status_screen.dart';

class MaclawGoApp extends ConsumerWidget {
  const MaclawGoApp({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final router = ref.watch(_routerProvider);
    final language = ref.watch(appLanguageProvider);
    final themeMode = ref.watch(appThemeModeProvider);
    return MaterialApp.router(
      title: 'MaclawGo',
      debugShowCheckedModeBanner: false,
      theme: AppTheme.light(),
      darkTheme: AppTheme.dark(),
      themeMode: themeMode,
      // 手动选择优先；否则按系统语言在 zh/zh_Hant/en/mn 间解析。
      locale: localeFor(language),
      localeResolutionCallback: (deviceLocale, _) {
        final resolved = resolveAppLocale(deviceLocale, manual: language);
        // Keep the context-free snapshot (sharedL10n) in sync with the UI.
        updateSharedL10nLocale(resolved);
        return resolved;
      },
      localizationsDelegates: AppLocalizations.localizationsDelegates,
      supportedLocales: AppLocalizations.supportedLocales,
      routerConfig: router,
      // Without a scope the navigation stack is gone after the process was
      // killed: Android restores the activity, the app comes back on the
      // home page, and the person has to find their way again.
      restorationScopeId: 'maclawgo',
    );
  }
}

final _routerProvider = Provider<GoRouter>((ref) {
  // Recreating the GoRouter on every session change would drop the whole
  // navigation stack (deep pages bounce back to '/'). Keep one router and
  // re-run the redirect via refreshListenable instead.
  final refresher = ValueNotifier<int>(0);
  ref.onDispose(refresher.dispose);
  ref.listen(sessionProvider, (_, _) => refresher.value++);

  // A route that came from outside the app, waiting for the app to be able
  // to open it. The redirect hands it out once the app can: the person
  // tapped that link on purpose, so it must not be dropped on the way
  // through the splash or the sign-in.
  String? pendingRoute;

  final router = GoRouter(
    initialLocation: '/',
    refreshListenable: refresher,
    redirect: (context, state) {
      final session = ref.read(sessionProvider);
      if (!session.loaded) {
        return state.matchedLocation == '/splash' ? null : '/splash';
      }
      final signedIn = session.active != null;
      final onLogin = state.matchedLocation.startsWith('/login');
      final mode = state.uri.queryParameters['mode'];
      // Expired credentials force re-verification — but leave escape
      // hatches: the account screen (switch to a healthy account) and
      // mode=add (enroll a new one).
      if (session.expired &&
          mode != 'relogin' &&
          mode != 'add' &&
          state.matchedLocation != '/account') {
        return '/login?mode=relogin';
      }
      // A link from outside the app waits until the app can open it: the
      // person tapped it on purpose, so it must not be dropped on the way
      // through the splash or the sign-in. The redirect is the one place
      // that decides where the app goes — a second navigation racing with
      // it would leave the link behind.
      //
      // It is handed out only with good credentials: an expired one has
      // to be renewed first (the link waits for that), and enrolling a
      // new account is something the person asked for on purpose.
      final route = pendingRoute;
      if (route != null &&
          signedIn &&
          !session.expired &&
          mode != 'add') {
        pendingRoute = null;
        return route;
      }
      if (state.matchedLocation == '/splash') {
        return signedIn ? '/' : '/login';
      }
      if (!signedIn && !onLogin) return '/login';
      if (signedIn && onLogin && mode != 'add' && mode != 'relogin') {
        return '/';
      }
      return null;
    },
    routes: [
      GoRoute(path: '/splash', builder: (_, _) => const _SplashScreen()),
      GoRoute(
        path: '/login',
        builder: (context, state) => LoginScreen(
          addingAccount: state.uri.queryParameters['mode'] == 'add',
          relogin: state.uri.queryParameters['mode'] == 'relogin',
        ),
      ),
      ShellRoute(
        builder: (context, state, child) => HomeShell(child: child),
        routes: [
          GoRoute(path: '/', builder: (_, _) => const BotsScreen()),
          GoRoute(path: '/remote', builder: (_, _) => const RemoteScreen()),
          GoRoute(path: '/ideas', builder: (_, _) => const IdeasScreen()),
          GoRoute(path: '/goals', builder: (_, _) => const GoalsScreen()),
          GoRoute(path: '/account', builder: (_, _) => const AccountScreen()),
        ],
      ),
      // Assistant & Status are pushed full-screen workspaces reachable in 1 tap
      // from the Bot header, Ideas/Goals, and Account so the bottom bar stays
      // focused on 5 spacious Muse-style tabs.
      GoRoute(
        path: '/assistant',
        builder: (_, _) => const AssistantScreen(),
      ),
      GoRoute(path: '/status', builder: (_, _) => const StatusScreen()),
      // Cloud tasks are the account-level agent list, not a machine's tasks.
      // It opens from the remote page's scope switch and from Me, so it is
      // pushed as a full screen (with a back button) instead of taking its own
      // bottom-navigation slot.
      GoRoute(path: '/cloud', builder: (_, _) => const CloudScreen()),
      // Bubao's board: a read-only view of what the desktop is running.
      // It is pushed as a full screen, like the cloud task list.
      GoRoute(path: '/bubao', builder: (_, _) => const BubaoStatusScreen()),
      // A link that names nothing the app knows lands here: the person
      // tapped it on purpose, so saying nothing is the wrong answer.
      GoRoute(
        path: unsupportedLinkRoute,
        builder: (_, _) => const UnsupportedLinkScreen(),
      ),
      GoRoute(
        path: '/bot/:id',
        builder: (context, state) =>
            _BotRoute(botId: state.pathParameters['id']!, tab: _BotTab.chat),
      ),
      GoRoute(
        path: '/bot/:id/desktop',
        builder: (context, state) => _BotRoute(
          botId: state.pathParameters['id']!,
          tab: _BotTab.desktop,
          desktopTakeover: state.uri.queryParameters['takeover'] == '1',
        ),
      ),
      GoRoute(
        path: '/bot/:id/status',
        builder: (context, state) =>
            _BotRoute(botId: state.pathParameters['id']!, tab: _BotTab.status),
      ),
      GoRoute(
        path: '/bot/:id/settings',
        builder: (context, state) => _BotRoute(
          botId: state.pathParameters['id']!,
          tab: _BotTab.settings,
        ),
      ),
      GoRoute(path: '/llm-settings', builder: (_, _) => const BotLLMScreen()),
      GoRoute(path: '/friends', builder: (_, _) => const FriendsScreen()),
      GoRoute(path: '/rooms', builder: (_, _) => const RoomsScreen()),
      GoRoute(
        path: '/rooms/:rid',
        builder: (context, state) {
          // extra carries the room object on a tap-through; a restored
          // route (process death, deep link) arrives with none — then the
          // room is fetched again by the id in the path.
          final room = state.extra;
          if (room is BotRoom) return RoomChatScreen(room: room);
          final rid = state.pathParameters['rid'] ?? '';
          return DeepLinkScreen<BotRoom>(
            // The key makes a different room a different screen: without it
            // the old one would stay on screen while the new one loads.
            key: ValueKey('room-$rid'),
            resolve: () async {
              final api = ref.read(botApiProvider);
              if (api == null) return null;
              return pickRoom(await api.rooms(), rid);
            },
            builder: (_, found) => RoomChatScreen(room: found),
            notFound: (_) => _DeepLinkMissing(
              message: context.S.errorRoomNotFound,
              backLabel: context.S.backToRooms,
              onBack: () => context.go('/rooms'),
            ),
          );
        },
      ),
      GoRoute(
        path: '/cloud/task',
        builder: (context, state) {
          // extra carries the instance and the task on a tap-through; a
          // restored route arrives with none, and the ids in the query are
          // what the task is rebuilt from.
          final extra = state.extra;
          if (extra is ({CloudInstance instance, CloudTask task})) {
            return CloudTaskScreen(instance: extra.instance, task: extra.task);
          }
          final instanceId =
              state.uri.queryParameters[cloudTaskInstanceKey] ?? '';
          final taskId = state.uri.queryParameters[cloudTaskIdKey] ?? '';
          return DeepLinkScreen<({CloudInstance instance, CloudTask task})>(
            // The key makes a different task a different screen: without it
            // the old one would stay on screen while the new one loads.
            key: ValueKey('cloud-$instanceId/$taskId'),
            resolve: () async {
              final api = ref.read(cloudApiProvider);
              if (api == null) return null;
              final data = await ref.read(cloudInstancesProvider.future);
              // The instance is gone: stop here. Asking for the task list of
              // an instance that does not exist is a call that cannot
              // succeed, and its failure would read as "cannot open" rather
              // than "not found".
              final instance = pickCloudInstance(data.instances, instanceId);
              if (instance == null) return null;
              final tasks = await ref.read(cloudTasksProvider(instanceId).future);
              return pickCloudTaskLink(
                instances: data.instances,
                tasks: tasks,
                instanceId: instanceId,
                taskId: taskId,
              );
            },
            builder: (_, found) =>
                CloudTaskScreen(instance: found.instance, task: found.task),
            notFound: (_) => _DeepLinkMissing(
              message: context.S.errorTaskNotFound,
              backLabel: context.S.backToCloud,
              onBack: () => context.pushReplacement('/cloud'),
            ),
          );
        },
      ),
      GoRoute(
        path: '/remote/task',
        builder: (context, state) {
          // extra carries the grant and the task on a tap-through; a
          // restored route arrives with none, and the query is what the
          // screen is rebuilt from.
          final extra = state.extra;
          if (extra is ({RcGrant grant, String taskPath, String taskName})) {
            return RemoteTaskScreen(
              grant: extra.grant,
              taskPath: extra.taskPath,
              taskName: extra.taskName,
            );
          }
          final grantId = state.uri.queryParameters[remoteTaskGrantKey] ?? '';
          final taskPath = state.uri.queryParameters[remoteTaskPathKey] ?? '';
          final taskName = state.uri.queryParameters[remoteTaskNameKey] ?? '';
          return DeepLinkScreen<
            ({RcGrant grant, String taskPath, String taskName})
          >(
            // The key makes a different task a different screen: without it
            // the old one would stay on screen while the new one loads.
            key: ValueKey('remote-$grantId/$taskPath'),
            resolve: () async {
              final api = ref.read(remoteApiProvider);
              if (api == null) return null;
              final remoteState = await api.state();
              // The grant is gone: stop here, for the same reason as the
              // cloud task.
              final grant = pickRemoteGrant(remoteState.grants, grantId);
              if (grant == null) return null;
              final tasks = await ref.read(remoteTasksProvider(grantId).future);
              return pickRemoteTaskLink(
                grants: remoteState.grants,
                tasks: tasks,
                grantId: grantId,
                taskPath: taskPath,
                taskName: taskName,
              );
            },
            builder: (_, found) => RemoteTaskScreen(
              grant: found.grant,
              taskPath: found.taskPath,
              taskName: found.taskName,
            ),
            notFound: (_) => _DeepLinkMissing(
              message: context.S.errorTaskNotFound,
              backLabel: context.S.backToRemote,
              onBack: () => context.go('/remote'),
            ),
          );
        },
      ),
      GoRoute(
        path: '/bot/:id/style',
        builder: (context, state) =>
            _BotRoute(botId: state.pathParameters['id']!, tab: _BotTab.style),
      ),
      GoRoute(
        path: '/bot/:id/demo',
        builder: (context, state) =>
            _BotRoute(botId: state.pathParameters['id']!, tab: _BotTab.demo),
      ),
    ],
  );

  // ── links from outside the app ──────────────────────────────────────
  // A link (maclaw://app/rooms/42) names a route. The cold start hands
  // over the link the app was launched with; a running app gets a new one.
  //
  // The route is opened only when the app can open it: until the accounts
  // are loaded every route is bounced to the splash, and a link applied
  // there is lost. So a link that arrives early waits in `pendingRoute`
  // and the redirect hands it out once the app is ready.
  final links = ref.watch(externalLinkServiceProvider);

  void applyRoute(Uri uri) {
    pendingRoute = routeForExternalLink(uri) ?? unsupportedLinkRoute;
    // Ask the router to look again: the redirect hands the link out when
    // the app can open it.
    refresher.value++;
  }

  unawaited(
    links.initialLink().then((uri) {
      if (uri != null) applyRoute(uri);
    }),
  );
  final subscription = links.links().listen(applyRoute);
  ref.onDispose(subscription.cancel);

  return router;
});

/// Where the links from outside the app come from.
///
/// A test replaces it; the app itself talks to the platform channel.
final externalLinkServiceProvider = Provider<ExternalLinkService>((ref) {
  return ExternalLinkService();
});

enum _BotTab { chat, desktop, status, settings, style, demo }

/// The page a deep link lands on when its subject is gone.
///
/// One shape for the three deep-linked screens: the person has to be told
/// what happened and given a way back to the list they came from.
class _DeepLinkMissing extends StatelessWidget {
  const _DeepLinkMissing({
    required this.message,
    required this.backLabel,
    required this.onBack,
  });

  final String message;
  final String backLabel;
  final VoidCallback onBack;

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(),
      body: Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(message),
            const SizedBox(height: 12),
            FilledButton.tonal(
              onPressed: onBack,
              child: Text(backLabel),
            ),
          ],
        ),
      ),
    );
  }
}

/// Branded session-loading screen — the first thing a launch shows, so it
/// carries the mark and name while the session store warms up.
class _SplashScreen extends StatelessWidget {
  const _SplashScreen();

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Scaffold(
      body: Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const BrandMark(
              size: 84,
            ).animate().fadeIn(duration: const Duration(milliseconds: 350)),
            const SizedBox(height: AppSpacing.lg),
            Text(
              'MaclawGo',
              style: theme.textTheme.headlineSmall,
            ).animate().fadeIn(
              delay: const Duration(milliseconds: 120),
              duration: const Duration(milliseconds: 350),
            ),
            const SizedBox(height: AppSpacing.xl + 4),
            const SizedBox(
              width: 22,
              height: 22,
              child: CircularProgressIndicator(strokeWidth: 2.4),
            ),
          ],
        ),
      ),
    );
  }
}

/// Resolves the route's bot against the loaded list, then mounts the right
/// screen inside a ProviderScope that binds the chat controller to it.
class _BotRoute extends ConsumerWidget {
  final String botId;
  final _BotTab tab;

  /// 进入电脑画面即申请键盘 — 聊天里「接管」按钮的跳转。
  final bool desktopTakeover;

  const _BotRoute({
    required this.botId,
    required this.tab,
    this.desktopTakeover = false,
  });

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final bots = ref.watch(botsProvider).bots;
    final loading = ref.watch(botsProvider).loading;
    Bot? bot;
    for (final item in bots) {
      if (item.id == botId) {
        bot = item;
        break;
      }
    }
    if (bot == null) {
      if (loading) {
        return const Scaffold(body: AppLoading());
      }
      return Scaffold(
        appBar: AppBar(),
        body: Center(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(context.S.errorBotNotFound),
              const SizedBox(height: 12),
              FilledButton.tonal(
                onPressed: () => context.go('/'),
                child: Text(context.S.backToBots),
              ),
            ],
          ),
        ),
      );
    }
    return ProviderScope(
      overrides: [botChatBotIdProvider.overrideWithValue(botId)],
      child: switch (tab) {
        _BotTab.chat => BotChatScreen(bot: bot),
        _BotTab.desktop => BotDesktopScreen(
          bot: bot,
          takeover: desktopTakeover,
        ),
        _BotTab.status => BotStatusScreen(bot: bot),
        _BotTab.settings => BotSettingsScreen(bot: bot),
        _BotTab.style => BotStyleScreen(bot: bot),
        _BotTab.demo => BotDemoScreen(bot: bot),
      },
    );
  }
}

/// The assistant's C-position marker: a filled disc behind the sparkle so
/// the middle destination reads as the app's primary entry at a glance.
class _CenterTabIcon extends StatelessWidget {
  final IconData icon;
  final bool filled;

  const _CenterTabIcon({required this.icon, this.filled = false});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;
    return AnimatedContainer(
      duration: const Duration(milliseconds: 200),
      curve: Curves.easeOutCubic,
      width: 42,
      height: 42,
      decoration: BoxDecoration(
        shape: BoxShape.circle,
        gradient: filled
            ? LinearGradient(
                begin: Alignment.topLeft,
                end: Alignment.bottomRight,
                colors: [
                  scheme.primary,
                  Color.lerp(scheme.primary, const Color(0xFF0A84FF), 0.35)!,
                ],
              )
            : null,
        color: filled
            ? null
            : (isDark
                  ? Colors.white.withValues(alpha: 0.08)
                  : scheme.primaryContainer.withValues(alpha: 0.72)),
        boxShadow: filled
            ? [
                BoxShadow(
                  color: scheme.primary.withValues(alpha: isDark ? 0.32 : 0.25),
                  blurRadius: 12,
                  offset: const Offset(0, 3),
                ),
              ]
            : null,
      ),
      child: Icon(
        icon,
        size: 23,
        color: filled
            ? scheme.onPrimary
            : (isDark ? scheme.primary : scheme.onPrimaryContainer),
      ),
    );
  }
}

/// Bottom navigation shell: Bot / 远控 / 云端 / 助手 / 状态 / 我的.
class HomeShell extends ConsumerStatefulWidget {
  final Widget child;

  const HomeShell({super.key, required this.child});

  @override
  ConsumerState<HomeShell> createState() => HomeShellState();
}

class HomeShellState extends ConsumerState<HomeShell> {
  /// Bottom-navigation destinations, in order. Cloud is deliberately absent:
  /// it is the account-level agent list, reached from the remote page's scope
  /// switch and from Me, and pushed as a full screen with a back button.
  @visibleForTesting
  static const tabs = [
    '/',
    '/remote',
    '/ideas',
    '/goals',
    '/account',
  ];

  static const _tabs = tabs;
  Timer? _updateTimer;

  int _indexOf(String location) {
    if (location.startsWith('/remote')) return 1;
    if (location.startsWith('/ideas')) return 2;
    if (location.startsWith('/goals')) return 3;
    if (location.startsWith('/account')) return 4;
    return 0;
  }

  @override
  void initState() {
    super.initState();
    // Voice models provision themselves in the background — the files live
    // in external media storage, so upgrades/reinstalls skip the download.
    // autoEnsure probes the library first: a build without it (or with a
    // partial one) falls straight back to system recognition.
    if (NativeVoice.usable) {
      unawaited(
        Future<void>.delayed(const Duration(seconds: 2), () {
          // Logout within the window disposes the shell — ref would throw.
          if (!mounted) return Future<void>.value();
          final hub = ref.read(sessionProvider).active?.hubUrl;
          return ref.read(voiceEngineProvider).autoEnsure(hubBase: hub);
        }),
      );
    }
    // One silent update check per launch where sideloading is allowed
    // (Android APK; iOS uses the App Store, HarmonyOS NEXT AppGallery).
    // Network failures stay invisible; only a real update surfaces the sheet.
    if (!supportsSideloadUpdate) return;
    _updateTimer = Timer(const Duration(seconds: 4), _autoCheck);
  }

  Future<void> _autoCheck() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      final last = prefs.getInt('mobilebot.update.lastCheck') ?? 0;
      if (DateTime.now().millisecondsSinceEpoch - last <
          const Duration(hours: 6).inMilliseconds) {
        return;
      }
      final info = await PackageInfo.fromPlatform();
      final result = await AppUpdater().check(info.version);
      await prefs.setInt(
        'mobilebot.update.lastCheck',
        DateTime.now().millisecondsSinceEpoch,
      );
      if (!mounted || !result.hasUpdate) return;
      await showUpdateSheet(context, prechecked: result.update);
    } on Object {
      // A failed background check is silent — the 我的 tab offers retry.
    }
  }

  @override
  void dispose() {
    _updateTimer?.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final location = GoRouterState.of(context).matchedLocation;
    final index = _indexOf(location);
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final isDark = theme.brightness == Brightness.dark;
    final overlayStyle = isDark
        ? SystemUiOverlayStyle.light.copyWith(
            statusBarColor: Colors.transparent,
            systemNavigationBarColor: AppTheme.navDark,
            systemNavigationBarIconBrightness: Brightness.light,
          )
        : SystemUiOverlayStyle.dark.copyWith(
            statusBarColor: Colors.transparent,
            systemNavigationBarColor: Colors.white,
            systemNavigationBarIconBrightness: Brightness.dark,
          );
    return AnnotatedRegion<SystemUiOverlayStyle>(
      value: overlayStyle,
      child: Scaffold(
        body: widget.child,
        bottomNavigationBar: Container(
          decoration: BoxDecoration(
            border: Border(
              top: BorderSide(
                color: isDark
                    ? Colors.white.withValues(alpha: 0.08)
                    : scheme.outlineVariant.withValues(alpha: 0.45),
              ),
            ),
          ),
          child: NavigationBar(
            selectedIndex: index,
            onDestinationSelected: (i) {
              if (i != index) {
                HapticFeedback.selectionClick();
                context.go(_tabs[i]);
              }
            },
          destinations: [
            NavigationDestination(
              icon: const Icon(Icons.chat_bubble_outline_rounded),
              selectedIcon: const Icon(Icons.chat_bubble_rounded),
              label: context.S.tabBots,
            ),
            NavigationDestination(
              icon: const Icon(Icons.terminal_outlined),
              selectedIcon: const Icon(Icons.terminal_rounded),
              label: context.S.tabRemote,
            ),
            NavigationDestination(
              icon: const _CenterTabIcon(icon: Icons.lightbulb_outline_rounded),
              selectedIcon: const _CenterTabIcon(
                icon: Icons.lightbulb_rounded,
                filled: true,
              ),
              label: Localizations.localeOf(context).languageCode.startsWith('zh')
                  ? '点子'
                  : 'Ideas',
            ),
            NavigationDestination(
              icon: const Icon(Icons.check_box_outlined),
              selectedIcon: const Icon(Icons.check_box_rounded),
              label: Localizations.localeOf(context).languageCode.startsWith('zh')
                  ? '目标'
                  : 'Goals',
            ),
            NavigationDestination(
              icon: const Icon(Icons.person_outline_rounded),
              selectedIcon: const Icon(Icons.person_rounded),
              label: context.S.tabMe,
            ),
          ],
        ),
      ),
    ),
    );
  }
}
