import 'dart:async';

import 'package:audioplayers_platform_interface/audioplayers_platform_interface.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/locale.dart';
import 'package:mobilebot/features/assistant/assistant_api.dart';
import 'package:mobilebot/features/assistant/assistant_screen.dart';
import 'package:mobilebot/features/assistant/session_store.dart';
import 'package:path_provider_platform_interface/path_provider_platform_interface.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'l10n_test_helper.dart';
import 'voice_engine_isolate_test.dart'
    show FakePlayers, FakeGlobal, FakePathProvider;

/// One stored turn of the fake history.
///
/// The text carries the session id, so a test can tell two sessions apart
/// on screen.
SessionMessage _turn(String sessionId, int index) => SessionMessage(
      id: '$sessionId-$index',
      sessionId: sessionId,
      role: 'user',
      text: '$sessionId-$index',
      sources: const [],
      createdAt:
          DateTime.utc(2026, 1, 1).add(Duration(milliseconds: index)),
    );

/// A session source that pages like the Hub does.
///
/// The Hub answers with the newest page (oldest first inside the page) and
/// says whether older turns remain behind it. The cursor is exclusive: only
/// strictly older turns come back.
class _PagingSource implements AssistantSessionSource {
  _PagingSource({
    required this.sessions,
    required this.turns,
    this.gate,
  });

  /// The sessions the Hub would answer with.
  List<AssistantSession> sessions;

  /// The stored turns per session id, oldest first.
  final Map<String, List<SessionMessage>> turns;

  /// Holds an older page back, so a test can switch sessions while it is
  /// on its way.
  final Completer<void>? gate;

  /// Every page the client asked for: the limit and the cursor.
  final List<({int limit, DateTime? before})> calls = [];

  /// The pins the client asked for.
  final List<({String id, bool pinned})> pins = [];

  /// Whether an older page fails instead of answering.
  bool failOlder = false;

  @override
  Future<SessionList> listSessions() async =>
      SessionList(sessions: [...sessions], activeSessionId: 'main');

  @override
  Future<AssistantSession> createSession({String title = ''}) async {
    final session = AssistantSession(
      id: 's${sessions.length}',
      title: title.isEmpty ? '新对话' : title,
      isMain: false,
      pinned: false,
      messageCount: 0,
      activeTasks: 0,
      updatedAt: DateTime.fromMillisecondsSinceEpoch(0),
    );
    sessions = [...sessions, session];
    return session;
  }

  @override
  Future<AssistantSession> updateSession(
    String id, {
    String? title,
    bool? pinned,
  }) async {
    final index = sessions.indexWhere((s) => s.id == id);
    if (index < 0) throw StateError('no such session: $id');
    final old = sessions[index];
    final next = AssistantSession(
      id: old.id,
      title: title ?? old.title,
      isMain: old.isMain,
      pinned: pinned ?? old.pinned,
      messageCount: old.messageCount,
      activeTasks: old.activeTasks,
      updatedAt: old.updatedAt,
    );
    sessions = [...sessions]..[index] = next;
    // The Hub keeps the pinned sessions on top of the list.
    sessions.sort((a, b) {
      if (a.pinned != b.pinned) return a.pinned ? -1 : 1;
      return b.updatedAt.compareTo(a.updatedAt);
    });
    if (pinned != null) pins.add((id: id, pinned: pinned));
    return next;
  }

  @override
  Future<void> deleteSession(String id) async {
    sessions = sessions.where((s) => s.id != id).toList();
  }

  @override
  Future<SessionMessagePage> listMessages(
    String sessionId, {
    int limit = 50,
    DateTime? before,
  }) async {
    calls.add((limit: limit, before: before));
    if (gate != null && before != null) await gate!.future;
    if (failOlder && before != null) {
      throw StateError('the hub is out of reach');
    }
    final all = turns[sessionId] ?? const <SessionMessage>[];
    final older = [
      for (final turn in all)
        if (before == null || turn.createdAt.isBefore(before)) turn,
    ];
    final hasMore = older.length > limit;
    return SessionMessagePage(
      messages: hasMore ? older.sublist(older.length - limit) : older,
      hasMore: hasMore,
    );
  }

  @override
  Future<List<SessionTask>> listTasks(String sessionId) async => const [];
}

/// The main session of the fake Hub.
AssistantSession _mainSession({int turns = 150, bool pinned = false}) =>
    AssistantSession(
      id: 'main',
      title: '主会话',
      isMain: true,
      pinned: pinned,
      messageCount: turns,
      activeTasks: 0,
      updatedAt: DateTime.utc(2026, 1, 2),
    );

/// The second session of the fake Hub.
AssistantSession _secondSession({int turns = 150}) => AssistantSession(
      id: 'second',
      title: '第二个会话',
      isMain: false,
      pinned: false,
      messageCount: turns,
      activeTasks: 0,
      updatedAt: DateTime.utc(2026, 1, 1),
    );

/// The history list — the one list with a controller on this page.
Finder _historyList() => find.byWidgetPredicate(
      (widget) => widget is ListView && widget.controller != null,
    );

/// The scrollable of the history list.
Finder _historyScrollable() => find.descendant(
      of: _historyList(),
      matching: find.byType(Scrollable),
    );

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() {
    SharedPreferences.setMockInitialValues({});
    PathProviderPlatform.instance = FakePathProvider();
    AudioplayersPlatformInterface.instance = FakePlayers();
    GlobalAudioplayersPlatformInterface.instance = FakeGlobal();
  });

  /// Pumps the assistant page with a fake Hub behind it.
  Future<void> pumpAssistant(
    WidgetTester tester,
    _PagingSource source,
  ) async {
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          assistantTurnProvider.overrideWithValue(null),
          assistantSessionSourceProvider.overrideWithValue(source),
        ],
        child: l10nApp(child: const AssistantScreen()),
      ),
    );
    await tester.pump();
    // The session list and the first page land after the first frame.
    for (var i = 0; i < 6; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }
  }

  /// The turns on screen and where they sit.
  ///
  /// The list builds lazily, so this only covers the turns the viewport
  /// (plus its cache) holds.
  Map<String, double> onScreen(WidgetTester tester, String sessionId) {
    final out = <String, double>{};
    for (var index = 1; index <= 200; index++) {
      final finder = find.text('$sessionId-$index');
      if (finder.evaluate().isNotEmpty) {
        out['$sessionId-$index'] = tester.getTopLeft(finder).dy;
      }
    }
    return out;
  }

  /// The scroll position of the history list.
  ScrollPosition historyPosition(WidgetTester tester) => tester
      .state<ScrollableState>(_historyScrollable())
      .position;

  testWidgets('a session opens with one page and stops at the newest turn', (
    tester,
  ) async {
    final source = _PagingSource(
      sessions: [_mainSession()],
      turns: {
        'main': [for (var i = 1; i <= 150; i++) _turn('main', i)],
      },
    );
    await pumpAssistant(tester, source);

    // One page, one hundred turns, no cursor: the older ones wait for a tap.
    expect(source.calls.length, 1);
    expect(source.calls.first.limit, 100);
    expect(source.calls.first.before, isNull);

    // A chat opens at the bottom: the newest turn is the one on screen.
    final position = historyPosition(tester);
    expect(position.pixels, closeTo(position.maxScrollExtent, 1));
    expect(find.text('main-150'), findsOneWidget);

    // The older turns were not pulled: the oldest one on the page is the 51st.
    final scrollable = tester.state<ScrollableState>(_historyScrollable());
    scrollable.position.jumpTo(0);
    await tester.pump();
    expect(find.text('main-51'), findsOneWidget);
    expect(find.text('main-1'), findsNothing);
  });

  testWidgets('the older turns load when the button is tapped', (
    tester,
  ) async {
    final source = _PagingSource(
      sessions: [_mainSession()],
      turns: {
        'main': [for (var i = 1; i <= 150; i++) _turn('main', i)],
      },
    );
    await pumpAssistant(tester, source);

    final scrollable = tester.state<ScrollableState>(_historyScrollable());
    scrollable.position.jumpTo(0);
    await tester.pump();

    // The button waits at the top of the history.
    expect(find.byKey(const ValueKey('assistant-load-earlier')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('assistant-load-earlier')));
    for (var i = 0; i < 6; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }

    // The second page asks for the turns older than the oldest one loaded.
    expect(source.calls.length, 2);
    expect(source.calls.last.limit, 100);
    expect(source.calls.last.before, _turn('main', 51).createdAt);

    // The older turns are in front, in reading order.
    expect(find.text('main-1'), findsOneWidget);
    expect(
      tester.getTopLeft(find.text('main-1')).dy,
      lessThan(tester.getTopLeft(find.text('main-2')).dy),
    );
    expect(
      tester.getTopLeft(find.text('main-2')).dy,
      lessThan(tester.getTopLeft(find.text('main-3')).dy),
    );

    // Nothing older is left, so the button goes away.
    expect(find.byKey(const ValueKey('assistant-load-earlier')), findsNothing);
  });

  testWidgets('the older turns keep the place of a person reading further down', (
    tester,
  ) async {
    final source = _PagingSource(
      sessions: [_mainSession()],
      turns: {
        'main': [for (var i = 1; i <= 150; i++) _turn('main', i)],
      },
    );
    await pumpAssistant(tester, source);

    final scrollable = tester.state<ScrollableState>(_historyScrollable());
    // Read a little further down: the button is off screen but still built.
    scrollable.position.jumpTo(150);
    await tester.pump();
    final before = onScreen(tester, 'main');
    expect(before.length, greaterThan(2));

    // The turn in the middle of what the reader was looking at.
    final viewport = tester.renderObject<RenderBox>(_historyScrollable());
    final viewportTop = viewport.localToGlobal(Offset.zero).dy;
    final viewportBottom = viewportTop + viewport.size.height;
    final viewportMiddle = (viewportTop + viewportBottom) / 2;
    final middle = before.entries
        .where(
          (entry) =>
              entry.value > viewportTop && entry.value < viewportBottom,
        )
        .reduce(
          (a, b) =>
              (a.value - viewportMiddle).abs() <=
                  (b.value - viewportMiddle).abs()
              ? a
              : b,
        );

    // The row is above the viewport, so the tap goes through the widget.
    // It is built but offstage there, hence skipOffstage: false.
    final button = tester.widget<TextButton>(
      find.byKey(
        const ValueKey('assistant-load-earlier'),
        skipOffstage: false,
      ),
    );
    button.onPressed!();
    for (var i = 0; i < 8; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }

    // The list grew upwards, but the reader stays where they were: the
    // turns they were reading are still on screen, and they did not
    // travel.
    final after = onScreen(tester, 'main');
    final stillThere = <String, double>{};
    for (final entry in before.entries) {
      final moved = after[entry.key];
      if (moved == null) continue;
      if (moved < viewportTop || moved > viewportBottom) continue;
      stillThere[entry.key] = moved;
    }
    expect(stillThere.length, greaterThanOrEqualTo(3));
    for (final entry in stillThere.entries) {
      expect((entry.value - before[entry.key]!).abs(), lessThan(150));
    }
    // The turn in the middle of the viewport is still there.
    expect(stillThere.containsKey(middle.key), isTrue);
    expect(
      (stillThere[middle.key]! - middle.value).abs(),
      lessThan(150),
    );
  });

  testWidgets('a page that fails says so and keeps the button', (
    tester,
  ) async {
    final source = _PagingSource(
      sessions: [_mainSession()],
      turns: {
        'main': [for (var i = 1; i <= 150; i++) _turn('main', i)],
      },
    );
    await pumpAssistant(tester, source);

    final scrollable = tester.state<ScrollableState>(_historyScrollable());
    scrollable.position.jumpTo(0);
    await tester.pump();

    source.failOlder = true;
    await tester.tap(find.byKey(const ValueKey('assistant-load-earlier')));
    for (var i = 0; i < 6; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }

    final ctx = tester.element(find.byType(AssistantScreen));
    expect(find.text(ctx.S.asstSessionLoadEarlierFailed), findsOneWidget);

    // The button still works: a failed page is not the end of the history.
    final button = tester.widget<TextButton>(
      find.byKey(const ValueKey('assistant-load-earlier')),
    );
    expect(button.onPressed, isNotNull);
  });

  testWidgets('a page that lands after the session changed is dropped', (
    tester,
  ) async {
    final gate = Completer<void>();
    final source = _PagingSource(
      sessions: [_mainSession(), _secondSession()],
      turns: {
        'main': [for (var i = 1; i <= 150; i++) _turn('main', i)],
        'second': [for (var i = 1; i <= 150; i++) _turn('second', i)],
      },
      gate: gate,
    );
    await pumpAssistant(tester, source);

    final scrollable = tester.state<ScrollableState>(_historyScrollable());
    scrollable.position.jumpTo(0);
    await tester.pump();

    // The older page is on its way.
    await tester.tap(find.byKey(const ValueKey('assistant-load-earlier')));
    await tester.pump();
    expect(source.calls.length, 2);

    // The person switches to another session while it travels.
    final ctx = tester.element(find.byType(AssistantScreen));
    await tester.tap(find.byTooltip(ctx.S.asstSessions));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    await tester.tap(find.text('第二个会话'));
    for (var i = 0; i < 8; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }
    expect(find.text('second-150'), findsOneWidget);

    // The stale page lands: it belongs to another conversation.
    gate.complete();
    for (var i = 0; i < 8; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }

    // The other session's turns are untouched and its button still works.
    expect(find.text('second-150'), findsOneWidget);
    expect(find.text('main-150'), findsNothing);
    scrollable.position.jumpTo(0);
    await tester.pump();
    final button = tester.widget<TextButton>(
      find.byKey(const ValueKey('assistant-load-earlier')),
    );
    expect(button.onPressed, isNotNull);
  });

  testWidgets('the drawer pins a session', (tester) async {
    final source = _PagingSource(
      sessions: [_mainSession()],
      turns: {
        'main': [for (var i = 1; i <= 150; i++) _turn('main', i)],
      },
    );
    await pumpAssistant(tester, source);

    final ctx = tester.element(find.byType(AssistantScreen));
    await tester.tap(find.byTooltip(ctx.S.asstSessions));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));

    // The overflow menu of the main session.
    await tester.tap(find.byKey(const ValueKey('session-menu-main')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    await tester.tap(find.byKey(const ValueKey('session-menu-pin')));
    await tester.pump();
    for (var i = 0; i < 6; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }

    // The Hub was asked to pin it, and the drawer says so.
    expect(source.pins, [(id: 'main', pinned: true)]);
    expect(find.byKey(const ValueKey('session-pin-main')), findsOneWidget);
  });
}
