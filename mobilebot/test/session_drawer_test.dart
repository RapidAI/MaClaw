import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/locale.dart';
import 'package:mobilebot/features/assistant/session_drawer.dart';

import 'l10n_test_helper.dart';

const _main = SessionRow(
  id: 'main',
  title: '主线程',
  isMain: true,
  messageCount: 12,
  activeTasks: 0,
);

const _second = SessionRow(
  id: 's2',
  title: '天气调研',
  isMain: false,
  messageCount: 3,
  activeTasks: 1,
);

const _third = SessionRow(
  id: 's3',
  title: '代码审查',
  isMain: false,
  messageCount: 0,
  activeTasks: 0,
);

const _flagged = SessionRow(
  id: 's4',
  title: '标记的会话',
  isMain: false,
  messageCount: 1,
  activeTasks: 0,
  isCurrent: true,
);

const _pinned = SessionRow(
  id: 's5',
  title: '置顶的会话',
  isMain: false,
  messageCount: 2,
  activeTasks: 0,
  pinned: true,
);

/// Pumps the drawer inside a drawer-sized box: the list needs a bounded
/// height, and the rows need a narrow column to ellipsis in.
Future<void> _pump(
  WidgetTester tester, {
  List<SessionRow> sessions = const [_main, _second, _third],
  String currentId = 's2',
  void Function(String id)? onSelect,
  void Function()? onCreate,
  void Function(String id, String title)? onRename,
  void Function(String id)? onDelete,
  void Function(String id, bool pinned)? onPin,
}) async {
  await tester.pumpWidget(
    l10nApp(
      child: Scaffold(
        body: Center(
          child: SizedBox(
            width: 320,
            height: 600,
            child: SessionDrawer(
              sessions: sessions,
              currentId: currentId,
              onSelect: onSelect ?? (_) {},
              onCreate: onCreate ?? () {},
              onRename: onRename,
              onDelete: onDelete,
              onPin: onPin,
            ),
          ),
        ),
      ),
    ),
  );
}

/// The drawer's own context — the localized strings come from it.
BuildContext _drawerContext(WidgetTester tester) =>
    tester.element(find.byType(SessionDrawer));

void main() {
  testWidgets('the header shows the session title and creates a session', (
    tester,
  ) async {
    var created = 0;
    await _pump(tester, onCreate: () => created++);

    final ctx = _drawerContext(tester);
    expect(find.text(ctx.S.asstSessions), findsOneWidget);
    expect(find.byTooltip(ctx.S.asstSessionNew), findsOneWidget);

    await tester.tap(find.byTooltip(ctx.S.asstSessionNew));
    await tester.pump();

    expect(created, 1);
  });

  testWidgets('the list shows every session title and its message count', (
    tester,
  ) async {
    await _pump(tester);

    expect(find.text('主线程'), findsOneWidget);
    expect(find.text('天气调研'), findsOneWidget);
    expect(find.text('代码审查'), findsOneWidget);

    final ctx = _drawerContext(tester);
    expect(find.text(ctx.S.asstSessionMessages(12)), findsOneWidget);
    expect(find.text(ctx.S.asstSessionMessages(3)), findsOneWidget);
    expect(find.text(ctx.S.asstSessionMessages(0)), findsOneWidget);
    // The busy line only shows while tasks are running.
    expect(find.text(ctx.S.asstSessionBusy(1)), findsOneWidget);
    expect(find.text(ctx.S.asstSessionBusy(0)), findsNothing);
  });

  testWidgets('tapping a row selects that session', (tester) async {
    final selected = <String>[];
    await _pump(tester, onSelect: selected.add);

    await tester.tap(find.text('天气调研'));
    await tester.pump();

    expect(selected, ['s2']);
  });

  testWidgets('the search field filters the list by title', (tester) async {
    await _pump(tester);

    await tester.enterText(
      find.byKey(const ValueKey('session-search')),
      '代码',
    );
    await tester.pump();

    expect(find.text('代码审查'), findsOneWidget);
    expect(find.text('天气调研'), findsNothing);
    expect(find.text('主线程'), findsNothing);

    // An empty query brings them all back.
    await tester.enterText(find.byKey(const ValueKey('session-search')), '');
    await tester.pump();

    expect(find.text('天气调研'), findsOneWidget);
    expect(find.text('代码审查'), findsOneWidget);
    expect(find.text('主线程'), findsOneWidget);
  });

  testWidgets('the main session offers rename but never delete', (
    tester,
  ) async {
    await _pump(
      tester,
      onRename: (id, title) {},
      onDelete: (id) {},
    );

    await tester.tap(find.byKey(const ValueKey('session-menu-main')));
    await tester.pumpAndSettle();

    expect(find.byKey(const ValueKey('session-menu-rename')), findsOneWidget);
    expect(find.byKey(const ValueKey('session-menu-delete')), findsNothing);
  });

  testWidgets('deleting a session asks first and then reports the id', (
    tester,
  ) async {
    final deleted = <String>[];
    await _pump(tester, onDelete: deleted.add);

    await tester.tap(find.byKey(const ValueKey('session-menu-s2')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('session-menu-delete')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('session-menu-delete')));
    await tester.pumpAndSettle();

    final ctx = _drawerContext(tester);
    expect(find.text(ctx.S.asstSessionDeleteConfirm), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('session-delete-confirm')));
    await tester.pumpAndSettle();

    expect(deleted, ['s2']);
  });

  testWidgets('renaming prefills the title and reports the new one', (
    tester,
  ) async {
    final renamed = <String, String>{};
    await _pump(tester, onRename: (id, title) => renamed[id] = title);

    await tester.tap(find.byKey(const ValueKey('session-menu-s2')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('session-menu-rename')));
    await tester.pumpAndSettle();

    // The field starts with the current name.
    final field = tester.widget<TextField>(
      find.byKey(const ValueKey('session-rename-field')),
    );
    expect(field.controller?.text, '天气调研');

    await tester.enterText(
      find.byKey(const ValueKey('session-rename-field')),
      '新的名字',
    );
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('session-rename-confirm')));
    await tester.pumpAndSettle();

    expect(renamed['s2'], '新的名字');
  });

  testWidgets('an empty name cannot be confirmed', (tester) async {
    final renamed = <String, String>{};
    await _pump(tester, onRename: (id, title) => renamed[id] = title);

    await tester.tap(find.byKey(const ValueKey('session-menu-s2')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('session-menu-rename')));
    await tester.pumpAndSettle();

    await tester.enterText(
      find.byKey(const ValueKey('session-rename-field')),
      '',
    );
    await tester.pump();

    final confirm = tester.widget<FilledButton>(
      find.byKey(const ValueKey('session-rename-confirm')),
    );
    expect(confirm.onPressed, isNull);

    await tester.tap(find.byKey(const ValueKey('session-rename-cancel')));
    await tester.pumpAndSettle();

    expect(renamed, isEmpty);
  });

  testWidgets('the current session carries the rail and the wash', (
    tester,
  ) async {
    await _pump(tester, currentId: 's2');

    final scheme = Theme.of(_drawerContext(tester)).colorScheme;

    // The rail of the current session is 3px and painted in the primary.
    final currentRail = find.byKey(const ValueKey('session-rail-s2'));
    expect(currentRail, findsOneWidget);
    expect(tester.getSize(currentRail).width, 3);
    expect(tester.widget<ColoredBox>(currentRail).color, scheme.primary);

    // The others keep the slot but paint nothing.
    final otherRail = find.byKey(const ValueKey('session-rail-s3'));
    expect(otherRail, findsOneWidget);
    expect(tester.widget<ColoredBox>(otherRail).color, isNot(scheme.primary));

    // The wash differs too: a low-alpha primary, not a saturated fill.
    final currentRow = tester.widget<Material>(
      find.byKey(const ValueKey('session-row-s2')),
    );
    expect(currentRow.color, isNot(Colors.transparent));
    final otherRow = tester.widget<Material>(
      find.byKey(const ValueKey('session-row-s3')),
    );
    expect(otherRow.color, Colors.transparent);
  });

  testWidgets('opens inside a real drawer without overflow', (
    tester,
  ) async {
    await tester.pumpWidget(
      l10nApp(
        child: Scaffold(
          drawer: SessionDrawer(
            sessions: const [_main, _second, _third],
            currentId: 's2',
            onSelect: (_) {},
            onCreate: () {},
          ),
          body: const SizedBox.shrink(),
        ),
      ),
    );

    final scaffold = tester.state<ScaffoldState>(find.byType(Scaffold));
    scaffold.openDrawer();
    await tester.pumpAndSettle();

    expect(find.text('天气调研'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('a row flagged isCurrent is marked too', (tester) async {
    await _pump(
      tester,
      sessions: const [_main, _flagged, _third],
      currentId: 's3',
    );

    final scheme = Theme.of(_drawerContext(tester)).colorScheme;

    expect(
      tester.widget<ColoredBox>(
        find.byKey(const ValueKey('session-rail-s4')),
      ).color,
      scheme.primary,
    );
    expect(
      tester.widget<ColoredBox>(
        find.byKey(const ValueKey('session-rail-s3')),
      ).color,
      scheme.primary,
    );
    expect(
      tester.widget<ColoredBox>(
        find.byKey(const ValueKey('session-rail-main')),
      ).color,
      isNot(scheme.primary),
    );
  });

  testWidgets('a pinned session says so', (tester) async {
    await _pump(
      tester,
      sessions: const [_main, _second, _pinned, _third],
      currentId: 's2',
    );

    // The mark sits in front of the title of the pinned session only.
    expect(find.byKey(const ValueKey('session-pin-s5')), findsOneWidget);
    expect(find.byKey(const ValueKey('session-pin-main')), findsNothing);
    expect(find.byKey(const ValueKey('session-pin-s3')), findsNothing);

    final ctx = _drawerContext(tester);
    final mark = tester.widget<Icon>(
      find.byKey(const ValueKey('session-pin-s5')),
    );
    expect(mark.semanticLabel, ctx.S.asstSessionPinned);
  });

  testWidgets('the menu offers to pin and to unpin', (tester) async {
    final pinned = <String, bool>{};
    await _pump(
      tester,
      sessions: const [_main, _second, _pinned, _third],
      currentId: 's2',
      onPin: (id, value) => pinned[id] = value,
    );

    final ctx = _drawerContext(tester);

    // An ordinary session offers to be pinned.
    await tester.tap(find.byKey(const ValueKey('session-menu-s2')));
    await tester.pumpAndSettle();
    expect(find.text(ctx.S.asstSessionPin), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('session-menu-pin')));
    await tester.pumpAndSettle();
    expect(pinned['s2'], isTrue);

    // A pinned one offers to be unpinned.
    await tester.tap(find.byKey(const ValueKey('session-menu-s5')));
    await tester.pumpAndSettle();
    expect(find.text(ctx.S.asstSessionUnpin), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('session-menu-pin')));
    await tester.pumpAndSettle();
    expect(pinned['s5'], isFalse);
  });

  testWidgets('without a pin callback there is no pin entry', (tester) async {
    // The menu is there for the other actions — only the pin entry is
    // missing.
    await _pump(
      tester,
      sessions: const [_main, _second, _pinned, _third],
      onRename: (id, title) {},
    );

    await tester.tap(find.byKey(const ValueKey('session-menu-s2')));
    await tester.pumpAndSettle();

    expect(find.byKey(const ValueKey('session-menu-rename')), findsOneWidget);
    expect(find.byKey(const ValueKey('session-menu-pin')), findsNothing);
  });
}
