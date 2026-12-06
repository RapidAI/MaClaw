import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:go_router/go_router.dart';
import 'package:mobilebot/core/deep_link.dart';
import 'package:mobilebot/features/bots/bot_models.dart';
import 'package:mobilebot/features/cloud/cloud_models.dart';
import 'package:mobilebot/features/cloud/cloud_screen.dart';
import 'package:mobilebot/features/remote/remote_models.dart';
import 'package:mobilebot/features/remote/remote_screen.dart';
import 'package:mobilebot/l10n/gen/app_localizations.dart';

import 'l10n_test_helper.dart';

/// The resolver under test: it fetches the subject the route could not
/// carry, and shows one of the three outcomes.
Widget _host({
  required Future<String?> Function() resolve,
  Key? key,
  Widget Function(BuildContext, String)? builder,
}) => l10nApp(
  child: DeepLinkScreen<String>(
    key: key,
    resolve: resolve,
    builder: builder ?? (_, subject) => Scaffold(body: Text(subject)),
    notFound: (_) => const Scaffold(body: Text('not found')),
  ),
);

void main() {
  testWidgets('the subject is fetched and the screen opens', (tester) async {
    await tester.pumpWidget(_host(resolve: () async => 'the room'));
    await tester.pumpAndSettle();
    expect(find.text('the room'), findsOneWidget);
    expect(find.text('not found'), findsNothing);
  });

  testWidgets('a subject that is gone lands on the not-found page', (
    tester,
  ) async {
    await tester.pumpWidget(_host(resolve: () async => null));
    await tester.pumpAndSettle();
    expect(find.text('not found'), findsOneWidget);
  });

  testWidgets('a failed fetch says so and can be tried again', (
    tester,
  ) async {
    var calls = 0;
    await tester.pumpWidget(
      _host(
        resolve: () async {
          calls++;
          if (calls == 1) throw StateError('network down');
          return 'the room';
        },
      ),
    );
    await tester.pumpAndSettle();
    // A network failure is not a "not found": the reason is shown.
    expect(find.text('not found'), findsNothing);
    expect(find.textContaining('打不开'), findsOneWidget);
    expect(calls, 1);

    await tester.tap(find.text('重试'));
    await tester.pumpAndSettle();
    expect(find.text('the room'), findsOneWidget);
    expect(calls, 2);
  });

  testWidgets('the loading state is shown while the subject is on its way', (
    tester,
  ) async {
    await tester.pumpWidget(
      _host(
        resolve: () async {
          await Future<void>.delayed(const Duration(seconds: 1));
          return 'the room';
        },
      ),
    );
    await tester.pump();
    expect(find.byType(CircularProgressIndicator), findsOneWidget);
    await tester.pumpAndSettle();
    expect(find.text('the room'), findsOneWidget);
  });

  testWidgets('a different key resolves again', (tester) async {
    // The route hands a different id to the same screen: without a key the
    // old answer would stay on screen while the new one is still loading.
    var calls = 0;
    await tester.pumpWidget(
      _host(
        key: const ValueKey('room-a'),
        resolve: () async {
          calls++;
          return 'first';
        },
      ),
    );
    await tester.pumpAndSettle();
    expect(find.text('first'), findsOneWidget);

    await tester.pumpWidget(
      _host(
        key: const ValueKey('room-b'),
        resolve: () async {
          calls++;
          return 'second';
        },
      ),
    );
    await tester.pumpAndSettle();
    expect(find.text('second'), findsOneWidget);
    expect(calls, 2);
  });

  test('the cloud link carries the ids the route reads', () {
    // The writer of the link and the reader of the route share the key
    // names: a rename on one side must not break the link silently.
    final uri = Uri.parse(cloudTaskLocation('i 1', 't/2'));
    expect(uri.queryParameters[cloudTaskInstanceKey], 'i 1');
    expect(uri.queryParameters[cloudTaskIdKey], 't/2');
  });

  test('the remote link carries the grant and the task path', () {
    final uri = Uri.parse(
      remoteTaskLocation('g 1', '/home/me/proj', 'my task'),
    );
    expect(uri.queryParameters[remoteTaskGrantKey], 'g 1');
    expect(uri.queryParameters[remoteTaskPathKey], '/home/me/proj');
    expect(uri.queryParameters[remoteTaskNameKey], 'my task');
  });

  test('a room that is gone is not found', () {
    expect(pickRoom([const BotRoom(id: 'a')], 'a')?.id, 'a');
    expect(pickRoom([const BotRoom(id: 'a')], 'b'), isNull);
    // An empty id names nothing.
    expect(pickRoom([const BotRoom(id: 'a')], ''), isNull);
  });

  test('a cloud task link names both the instance and the task', () {
    final found = pickCloudTaskLink(
      instances: const [CloudInstance(id: 'i1')],
      tasks: const [CloudTask(id: 't1')],
      instanceId: 'i1',
      taskId: 't1',
    );
    expect(found?.instance.id, 'i1');
    expect(found?.task.id, 't1');
    // The instance is gone: the link names nothing.
    expect(
      pickCloudTaskLink(
        instances: const [],
        tasks: const [CloudTask(id: 't1')],
        instanceId: 'i1',
        taskId: 't1',
      ),
      isNull,
    );
    // The task is gone.
    expect(
      pickCloudTaskLink(
        instances: const [CloudInstance(id: 'i1')],
        tasks: const [],
        instanceId: 'i1',
        taskId: 't1',
      ),
      isNull,
    );
  });

  test('a remote task link needs both a grant and a task path', () {
    const grant = RcGrant(id: 'g1');
    const task = RemoteTask(
      id: '/home/me/proj',
      projectPath: '/home/me/proj',
      name: 'my task',
    );
    final found = pickRemoteTaskLink(
      grants: const [grant],
      tasks: const [task],
      grantId: 'g1',
      taskPath: '/home/me/proj',
      taskName: 'fallback',
    );
    expect(found?.grant.id, 'g1');
    expect(found?.taskName, 'my task');
    // A link without a task path names no task: the screen must not open
    // with an empty path.
    expect(
      pickRemoteTaskLink(
        grants: const [grant],
        tasks: const [task],
        grantId: 'g1',
        taskPath: '',
        taskName: 'fallback',
      ),
      isNull,
    );
    // The grant is gone.
    expect(
      pickRemoteTaskLink(
        grants: const [],
        tasks: const [task],
        grantId: 'g1',
        taskPath: '/home/me/proj',
        taskName: 'fallback',
      ),
      isNull,
    );
  });

  testWidgets('a route with a new query resolves again', (tester) async {
    // In situ: the route builder runs again for the new location, the key
    // makes it a new screen, and the second subject is fetched instead of
    // the first one staying on screen.
    final seen = <String>[];
    final router = GoRouter(
      initialLocation: '/x?i=one',
      routes: [
        GoRoute(
          path: '/x',
          builder: (context, state) {
            final id = state.uri.queryParameters['i'] ?? '';
            return DeepLinkScreen<String>(
              key: ValueKey('x-$id'),
              resolve: () async {
                seen.add(id);
                return 'subject $id';
              },
              builder: (_, subject) => Scaffold(body: Text(subject)),
              notFound: (_) => const Scaffold(body: Text('not found')),
            );
          },
        ),
      ],
    );
    await tester.pumpWidget(
      MaterialApp.router(
        locale: const Locale('zh'),
        localizationsDelegates: AppLocalizations.localizationsDelegates,
        supportedLocales: AppLocalizations.supportedLocales,
        routerConfig: router,
      ),
    );
    await tester.pumpAndSettle();
    expect(find.text('subject one'), findsOneWidget);

    router.go('/x?i=two');
    await tester.pumpAndSettle();
    expect(find.text('subject two'), findsOneWidget);
    expect(seen, ['one', 'two']);
  });
}
