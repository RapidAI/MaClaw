import 'dart:async';
import 'package:flutter/material.dart';
import 'package:flutter_animate/flutter_animate.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:package_info_plus/package_info_plus.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'core/app_update.dart';
import 'core/platform.dart' show supportsSideloadUpdate;
import 'core/locale.dart';
import 'core/native_voice.dart';
import 'core/voice_engine.dart';
import 'core/providers.dart';
import 'core/theme.dart';
import 'core/ui_kit.dart';
import 'l10n/gen/app_localizations.dart';
import 'features/account/account_screen.dart';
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
    return MaterialApp.router(
      title: 'MaclawGo',
      debugShowCheckedModeBanner: false,
      theme: AppTheme.light(),
      darkTheme: AppTheme.dark(),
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
  return GoRouter(
    initialLocation: '/',
    refreshListenable: refresher,
    redirect: (context, state) {
      final session = ref.read(sessionProvider);
      if (!session.loaded) {
        return state.matchedLocation == '/splash' ? null : '/splash';
      }
      if (state.matchedLocation == '/splash') {
        return session.active != null ? '/' : '/login';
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
          GoRoute(
            path: '/assistant',
            builder: (_, _) => const AssistantScreen(),
          ),
          GoRoute(path: '/remote', builder: (_, _) => const RemoteScreen()),
          GoRoute(path: '/status', builder: (_, _) => const StatusScreen()),
          GoRoute(path: '/account', builder: (_, _) => const AccountScreen()),
        ],
      ),
      // Cloud tasks are the account-level agent list, not a machine's tasks.
      // It opens from the remote page's scope switch and from Me, so it is
      // pushed as a full screen (with a back button) instead of taking its own
      // bottom-navigation slot.
      GoRoute(path: '/cloud', builder: (_, _) => const CloudScreen()),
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
      GoRoute(path: '/rooms', builder: (_, _) => const RoomsScreen()),
      GoRoute(
        path: '/rooms/:rid',
        builder: (context, state) {
          // extra carries the room object on a tap-through; a restored
          // route (process death, deep link) arrives with none.
          final room = state.extra;
          if (room is BotRoom) return RoomChatScreen(room: room);
          return Scaffold(
            appBar: AppBar(),
            body: Center(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Text(context.S.errorRoomNotFound),
                  const SizedBox(height: 12),
                  FilledButton.tonal(
                    onPressed: () => context.go('/rooms'),
                    child: Text(context.S.backToRooms),
                  ),
                ],
              ),
            ),
          );
        },
      ),
      GoRoute(
        path: '/cloud/task',
        builder: (context, state) {
          final extra = state.extra;
          if (extra is ({CloudInstance instance, CloudTask task})) {
            return CloudTaskScreen(instance: extra.instance, task: extra.task);
          }
          return Scaffold(
            appBar: AppBar(),
            body: Center(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Text(context.S.errorTaskNotFound),
                  const SizedBox(height: 12),
                  FilledButton.tonal(
                    onPressed: () => context.pushReplacement('/cloud'),
                    child: Text(context.S.backToCloud),
                  ),
                ],
              ),
            ),
          );
        },
      ),
      GoRoute(
        path: '/remote/task',
        builder: (context, state) {
          final extra = state.extra;
          if (extra is ({RcGrant grant, String taskPath, String taskName})) {
            return RemoteTaskScreen(
              grant: extra.grant,
              taskPath: extra.taskPath,
              taskName: extra.taskName,
            );
          }
          return Scaffold(
            appBar: AppBar(),
            body: Center(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Text(context.S.errorTaskNotFound),
                  const SizedBox(height: 12),
                  FilledButton.tonal(
                    onPressed: () => context.go('/remote'),
                    child: Text(context.S.backToRemote),
                  ),
                ],
              ),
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
});

enum _BotTab { chat, desktop, status, settings, style, demo }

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
        return const Scaffold(body: Center(child: CircularProgressIndicator()));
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
    final scheme = Theme.of(context).colorScheme;
    return Container(
      width: 44,
      height: 44,
      decoration: BoxDecoration(
        shape: BoxShape.circle,
        color: filled ? scheme.primary : scheme.primaryContainer,
      ),
      child: Icon(
        icon,
        size: 26,
        color: filled ? scheme.onPrimary : scheme.onPrimaryContainer,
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
    '/assistant',
    '/status',
    '/account',
  ];

  static const _tabs = tabs;
  Timer? _updateTimer;

  int _indexOf(String location) {
    if (location.startsWith('/remote')) return 1;
    if (location.startsWith('/assistant')) return 2;
    if (location.startsWith('/status')) return 3;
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
    final scheme = Theme.of(context).colorScheme;
    return Scaffold(
      body: widget.child,
      bottomNavigationBar: Container(
        decoration: BoxDecoration(
          border: Border(
            top: BorderSide(
              color: scheme.outlineVariant.withValues(alpha: 0.5),
            ),
          ),
        ),
        child: NavigationBar(
          selectedIndex: index,
          onDestinationSelected: (i) {
            if (i != index) context.go(_tabs[i]);
          },
          destinations: [
            NavigationDestination(
              icon: Icon(Icons.smart_toy_outlined),
              selectedIcon: Icon(Icons.smart_toy),
              label: context.S.tabBots,
            ),
            NavigationDestination(
              icon: Icon(Icons.connected_tv_outlined),
              selectedIcon: Icon(Icons.connected_tv),
              label: context.S.tabRemote,
            ),
            NavigationDestination(
              icon: _CenterTabIcon(icon: Icons.auto_awesome_outlined),
              selectedIcon: _CenterTabIcon(
                icon: Icons.auto_awesome,
                filled: true,
              ),
              label: context.S.tabAssistant,
            ),
            NavigationDestination(
              icon: Icon(Icons.fact_check_outlined),
              selectedIcon: Icon(Icons.fact_check),
              label: context.S.tabStatus,
            ),
            NavigationDestination(
              icon: Icon(Icons.person_outline),
              selectedIcon: Icon(Icons.person),
              label: context.S.tabMe,
            ),
          ],
        ),
      ),
    );
  }
}
