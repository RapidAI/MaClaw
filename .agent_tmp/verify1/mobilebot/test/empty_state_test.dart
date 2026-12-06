import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/account_store.dart';
import 'package:mobilebot/core/api_client.dart';
import 'package:mobilebot/core/providers.dart';
import 'package:mobilebot/core/ui_kit.dart';
import 'package:mobilebot/features/bots/bot_api.dart';
import 'package:mobilebot/features/bots/bot_chat_controller.dart';
import 'package:mobilebot/features/bots/bot_chat_screen.dart';
import 'package:mobilebot/features/bots/bot_models.dart';
import 'package:mobilebot/features/bots/bots_controller.dart';
import 'package:mobilebot/features/bots/widgets.dart';

import 'l10n_test_helper.dart';

final _account = Account(
  key: 'test@example.com',
  label: 'test',
  hubUrl: 'https://hub.example.com',
  token: 'tok',
  clientId: 'c1',
  addedAt: DateTime(2026),
);

const _bot = Bot(id: 'b1', name: '小助', description: '帮我干活');

class _FakeApi extends BotApi {
  _FakeApi() : super(ApiClient(_account));

  @override
  Future<ConversationPage> conversation({
    String botId = '',
    int after = 0,
    int limit = 200,
    int waitSeconds = 0,
  }) async => const ConversationPage();

  @override
  Future<SendResult> sendMessage(
    String botId, {
    required String content,
    BotPhase? phase,
    String? clientMessageId,
    String? continueSession,
    String? askRun,
  }) async =>
      SendResult.settled(const BotReply(text: '好的'));

  @override
  Future<List<PendingDelivery>> pendingDeliveries() async => const [];

  @override
  Future<List<ActiveRun>> activeRuns(String botId) async => const [];

  @override
  Future<QueueView> queueStatus(String botId, String clientMessageId) async =>
      const QueueView(state: 'queued', position: 1);

  @override
  Future<void> writeConversation(
    String clientId,
    List<Map<String, dynamic>> entries,
  ) async {}

  @override
  Future<void> ackRun(String botId, String runId) async {}
}

class _FakeSession extends SessionController {
  @override
  SessionState build() =>
      SessionState(loaded: true, accounts: [_account], active: _account);
}

Widget _app(_FakeApi api) => ProviderScope(
  overrides: [
    botApiProvider.overrideWithValue(api),
    sessionProvider.overrideWith(_FakeSession.new),
    botChatBotIdProvider.overrideWithValue('b1'),
  ],
  child: l10nApp(child: const BotChatScreen(bot: _bot)),
);

void main() {
  testWidgets('the bot page uses the shared empty state', (tester) async {
    final api = _FakeApi();
    await tester.pumpWidget(_app(api));
    await tester.pumpAndSettle();

    // The placeholder is the shared one, not a page of its own.
    expect(find.byType(EmptyState), findsOneWidget);
    // The bot still has a face: the shared empty state takes a leading
    // widget so the page keeps its own avatar.
    expect(find.byType(BotAvatar), findsWidgets);
    expect(find.text('和 小助 说点什么开始吧'), findsOneWidget);
  });

  testWidgets('the chat skeleton draws bubbles', (tester) async {
    await tester.pumpWidget(l10nApp(child: const SkeletonMessages()));
    // The shimmer schedules its first frame through a timer: a pump with
    // no duration does not move the clock, so the timer would still be
    // pending when the test ends.
    await tester.pump(const Duration(milliseconds: 16));

    expect(find.byType(SkeletonBox), findsNWidgets(4));
    expect(find.byType(SkeletonList), findsNothing);
  });

  testWidgets('the shared loading block draws one spinner', (tester) async {
    await tester.pumpWidget(l10nApp(child: const AppLoading()));
    await tester.pump();

    expect(find.byType(CircularProgressIndicator), findsOneWidget);
  });
}
