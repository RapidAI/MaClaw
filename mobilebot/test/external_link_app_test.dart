import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/app.dart';
import 'package:mobilebot/core/account_store.dart';
import 'package:mobilebot/core/app_links.dart';
import 'package:mobilebot/core/deep_link.dart';
import 'package:mobilebot/core/providers.dart';
import 'package:mobilebot/features/assistant/assistant_screen.dart';
import 'package:shared_preferences/shared_preferences.dart';

final _account = Account(
  key: 'phone:13800000000',
  label: '测试账号',
  hubUrl: 'http://127.0.0.1:9',
  token: 'test-token',
  addedAt: DateTime.fromMillisecondsSinceEpoch(0),
);

/// A session the test drives by hand.
///
/// The real one loads from secure storage; here the test says when the
/// accounts arrive — that moment is exactly what a deep link has to
/// survive.
class _FakeSession extends SessionController {
  _FakeSession();

  /// The state the app sees once the store "loaded".
  SessionState ready = const SessionState(loaded: true);

  @override
  SessionState build() {
    Future.microtask(() => state = ready);
    return const SessionState();
  }

  /// The person signs in.
  void signIn() {
    state = SessionState(loaded: true, accounts: [_account], active: _account);
  }

  /// The credentials are renewed after the Hub rejected them.
  void renew() {
    state = SessionState(loaded: true, accounts: [_account], active: _account);
  }
}

/// The links from outside the app, handed over by hand.
class _FakeLinks extends ExternalLinkService {
  _FakeLinks(this.launch);

  final Uri? launch;
  final _controller = StreamController<Uri>.broadcast();

  @override
  Future<Uri?> initialLink() async => launch;

  @override
  Stream<Uri> links() => _controller.stream;

  /// A link that arrives while the app runs.
  void push(Uri uri) => _controller.add(uri);

  void close() => _controller.close();
}

/// A link from outside the app has to survive the way into the app: the
/// splash while the accounts load, and the sign-in when nobody is signed
/// in yet. Both bounce the router; a link applied there is lost.
///
/// The assertions name widgets, not words: the app follows the system
/// language, so the text on screen differs from one machine to another.
void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late _FakeLinks links;

  setUp(() {
    SharedPreferences.setMockInitialValues({});
  });

  tearDown(() => links.close());

  /// Lets the navigation and its transition finish.
  ///
  /// The pages slide in over ~300ms: asserting right after the navigation
  /// would still find the page that is on its way out.
  Future<void> settle(WidgetTester tester) async {
    for (var i = 0; i < 6; i++) {
      await tester.pump(const Duration(milliseconds: 120));
    }
  }

  Future<void> pumpApp(
    WidgetTester tester, {
    required _FakeSession session,
    required Uri? launch,
  }) async {
    links = _FakeLinks(launch);
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          sessionProvider.overrideWith(() => session),
          externalLinkServiceProvider.overrideWithValue(links),
        ],
        child: const MaclawGoApp(),
      ),
    );
    await tester.pump();
  }

  _FakeSession signedIn() => _FakeSession()
    ..ready = SessionState(
      loaded: true,
      accounts: [_account],
      active: _account,
    );

  testWidgets('冷启动的链接：等账号加载完才打开', (tester) async {
    await pumpApp(
      tester,
      session: signedIn(),
      launch: Uri.parse('maclaw://app/assistant'),
    );
    await tester.pump();
    await settle(tester);

    // The splash is gone and the linked page is up: the link did not get
    // lost on the way through it.
    expect(find.text('MaclawGo'), findsNothing);
    expect(find.byType(AssistantScreen), findsOneWidget);
  });

  testWidgets('没登录时来的链接：等登录完才打开', (tester) async {
    final session = _FakeSession();

    await pumpApp(
      tester,
      session: session,
      launch: Uri.parse('maclaw://app/assistant'),
    );
    await tester.pump();
    await settle(tester);

    // Nobody is signed in yet: the link waits instead of being dropped.
    expect(find.byType(AssistantScreen), findsNothing);

    session.signIn();
    await tester.pump();
    await settle(tester);

    expect(find.byType(AssistantScreen), findsOneWidget);
  });

  testWidgets('运行中来的链接：直接打开', (tester) async {
    await pumpApp(tester, session: signedIn(), launch: null);
    await tester.pump();
    await settle(tester);

    links.push(Uri.parse('maclaw://app/assistant'));
    await tester.pump();
    await settle(tester);

    expect(find.byType(AssistantScreen), findsOneWidget);
  });

  testWidgets('凭据过期时的链接：先重新验证，链接等着', (tester) async {
    final session = _FakeSession()
      ..ready = SessionState(
        loaded: true,
        accounts: [_account],
        active: _account,
        expired: true,
      );

    await pumpApp(
      tester,
      session: session,
      launch: Uri.parse('maclaw://app/assistant'),
    );
    await tester.pump();
    await settle(tester);

    // The credentials were rejected: the page behind the link would fail
    // with a 401, so the link waits for the re-verification.
    expect(find.byType(AssistantScreen), findsNothing);

    session.renew();
    await tester.pump();
    await settle(tester);

    expect(find.byType(AssistantScreen), findsOneWidget);
  });

  testWidgets('打不开的链接：说清楚，而不是什么都不发生', (tester) async {
    await pumpApp(
      tester,
      session: signedIn(),
      launch: Uri.parse('maclaw://app/nonsense'),
    );
    await tester.pump();
    await settle(tester);

    expect(find.byType(UnsupportedLinkScreen), findsOneWidget);
    // There is a way out of the page, not just an explanation.
    expect(find.byType(FilledButton), findsOneWidget);
  });
}
