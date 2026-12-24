import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/account_store.dart';
import 'package:mobilebot/core/api_client.dart';
import 'package:mobilebot/core/chat_ui.dart';
import 'package:mobilebot/core/providers.dart';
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

class _FakeSession extends SessionController {
  @override
  SessionState build() =>
      SessionState(loaded: true, accounts: [_account], active: _account);
}

class _CapturingApi extends BotApi {
  _CapturingApi() : super(ApiClient(_account));

  final List<(String content, BotPhase? phase)> sent = [];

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
  }) async {
    sent.add((content, phase));
    return SendResult.settled(const BotReply(text: '收到'));
  }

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

void main() {
  testWidgets('ChatComposer switches between keyboard and hold-to-talk bar', (
    tester,
  ) async {
    final ctrl = TextEditingController();
    addTearDown(ctrl.dispose);

    var started = 0;
    var ended = 0;
    double maxUpward = 0;

    await tester.pumpWidget(
      l10nApp(
        child: Scaffold(
          body: Align(
            alignment: Alignment.bottomCenter,
            child: ChatComposer(
              controller: ctrl,
              hint: '输入消息',
              sending: false,
              onSend: () {},
              onTalkStart: () => started++,
              onTalkMove: (up) {
                if (up > maxUpward) maxUpward = up;
              },
              onTalkEnd: () => ended++,
              enableVoiceBarToggle: true,
            ),
          ),
        ),
      ),
    );

    // Default mode is keyboard typing.
    expect(find.byType(TextField), findsOneWidget);
    expect(find.byKey(const ValueKey('composer-hold-to-talk-bar')), findsNothing);

    // Tap the voice-bar toggle -> switches to full-width hold-to-talk bar.
    await tester.tap(find.byKey(const ValueKey('composer-voice-mode-toggle')));
    await tester.pumpAndSettle();

    expect(find.byType(TextField), findsNothing);
    final bar = find.byKey(const ValueKey('composer-hold-to-talk-bar'));
    expect(bar, findsOneWidget);
    expect(find.text('按住 说话'), findsOneWidget);

    final center = tester.getCenter(bar);
    final gesture = await tester.startGesture(center);
    await tester.pump();
    expect(started, 1);

    await gesture.moveBy(const Offset(0, -60));
    await tester.pump();
    expect(maxUpward, greaterThanOrEqualTo(55));

    await gesture.up();
    await tester.pump();
    expect(ended, 1);

    // Tap again -> back to keyboard typing.
    await tester.tap(find.byKey(const ValueKey('composer-voice-mode-toggle')));
    await tester.pumpAndSettle();
    expect(find.byType(TextField), findsOneWidget);
  });

  testWidgets('ChatComposer blocks mode switch while actively listening', (
    tester,
  ) async {
    final ctrl = TextEditingController();
    addTearDown(ctrl.dispose);

    await tester.pumpWidget(
      l10nApp(
        child: Scaffold(
          body: Align(
            alignment: Alignment.bottomCenter,
            child: ChatComposer(
              controller: ctrl,
              hint: '输入消息',
              sending: false,
              listening: true,
              onSend: () {},
              onTalkStart: () {},
              enableVoiceBarToggle: true,
            ),
          ),
        ),
      ),
    );

    final toggle = tester.widget<IconButton>(
      find.byKey(const ValueKey('composer-voice-mode-toggle')),
    );
    expect(toggle.onPressed, isNull);
  });

  testWidgets('DoubaoVoicePanel displays timer, transcript, and cancel state', (
    tester,
  ) async {
    await tester.pumpWidget(
      l10nApp(
        child: const Scaffold(
          body: Center(
            child: DoubaoVoicePanel(
              level: null,
              cancelArmed: false,
              transcript: '帮我整理今天的会议纪要',
              elapsed: Duration(seconds: 5),
            ),
          ),
        ),
      ),
    );

    expect(find.byKey(const ValueKey('doubao-voice-panel')), findsOneWidget);
    expect(find.byType(VoiceOrb), findsOneWidget);
    expect(find.text('聆听中 · 00:05'), findsOneWidget);
    expect(find.text('帮我整理今天的会议纪要'), findsOneWidget);

    await tester.pumpWidget(
      l10nApp(
        child: const Scaffold(
          body: Center(
            child: DoubaoVoicePanel(
              level: null,
              cancelArmed: true,
              transcript: '',
              elapsed: Duration(seconds: 6),
            ),
          ),
        ),
      ),
    );

    expect(find.text('准备取消'), findsOneWidget);
    expect(find.text('松开取消'), findsOneWidget);

    // Recognizing state with engine badge stays visible after release.
    await tester.pumpWidget(
      l10nApp(
        child: const Scaffold(
          body: Center(
            child: DoubaoVoicePanel(
              level: null,
              cancelArmed: false,
              transcript: '',
              recognizing: true,
              engineLabel: '本地识别',
            ),
          ),
        ),
      ),
    );

    expect(find.text('正在识别语音…'), findsOneWidget);
    expect(find.byKey(const ValueKey('doubao-voice-engine')), findsOneWidget);
    expect(find.text('本地识别'), findsOneWidget);
    expect(find.byKey(const ValueKey('doubao-voice-recognizing')), findsOneWidget);

    // Unmount so tickers stop cleanly.
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('ChatComposer keeps hold-to-talk mic mounted while talkActive and shows recognizing spinner', (
    tester,
  ) async {
    final ctrl = TextEditingController();
    addTearDown(ctrl.dispose);

    await tester.pumpWidget(
      l10nApp(
        child: Scaffold(
          body: Align(
            alignment: Alignment.bottomCenter,
            child: ChatComposer(
              controller: ctrl,
              hint: '输入消息',
              sending: false,
              onSend: () {},
              onTalkStart: () {},
              onTalkEnd: () {},
              listening: true,
              talkActive: true,
              recognizing: true,
              listenStatus: '本地识别中…',
            ),
          ),
        ),
      ),
    );

    // Must NOT swap to composer-muse-voice-strip while finger is down (talkActive).
    expect(find.byKey(const ValueKey('composer-muse-voice-strip')), findsNothing);
    expect(find.byKey(const ValueKey('listen-status-spinner')), findsOneWidget);
    expect(find.text('本地识别中…'), findsOneWidget);

    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('ChatComposer voice strip discard, stop, and send dispatch to onMic during dictation', (
    tester,
  ) async {
    final ctrl = TextEditingController(text: '听写草稿');
    addTearDown(ctrl.dispose);
    var micTaps = 0;
    var sends = 0;
    var talkEnds = 0;
    var talkCancels = 0;

    await tester.pumpWidget(
      l10nApp(
        child: Scaffold(
          body: Align(
            alignment: Alignment.bottomCenter,
            child: ChatComposer(
              controller: ctrl,
              hint: '输入消息',
              sending: false,
              onSend: () => sends++,
              onMic: () => micTaps++,
              onTalkStart: () {},
              onTalkEnd: () => talkEnds++,
              onTalkCancel: () => talkCancels++,
              listening: true,
              talkActive: false,
            ),
          ),
        ),
      ),
    );

    expect(find.byKey(const ValueKey('composer-muse-voice-strip')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('composer-voice-stop')));
    await tester.pump();
    expect(micTaps, 1);
    expect(talkEnds, 0);

    await tester.tap(find.byIcon(Icons.arrow_upward_rounded));
    await tester.pump();
    expect(micTaps, 2);
    expect(sends, 1);
    expect(talkEnds, 0);

    await tester.tap(find.byKey(const ValueKey('composer-voice-discard')));
    await tester.pump();
    expect(micTaps, 3);
    expect(talkCancels, 0);
    expect(ctrl.text, isEmpty);

    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('VoiceCallOverlayBar triggers interrupt and exit callbacks', (
    tester,
  ) async {
    var interrupted = false;
    var exited = false;

    await tester.pumpWidget(
      l10nApp(
        child: Scaffold(
          body: VoiceCallOverlayBar(
            statusText: '正在播报',
            speaking: true,
            listening: false,
            onInterrupt: () => interrupted = true,
            onExit: () => exited = true,
          ),
        ),
      ),
    );

    expect(find.text('正在播报'), findsOneWidget);
    await tester.tap(find.text('打断'));
    await tester.pump();
    expect(interrupted, isTrue);

    await tester.tap(find.text('退出'));
    await tester.pump();
    expect(exited, isTrue);
  });

  testWidgets('BotAvatar renders all six desktop shapes cleanly', (
    tester,
  ) async {
    await tester.pumpWidget(
      l10nApp(
        child: Scaffold(
          body: Wrap(
            spacing: 8,
            children: [
              for (final shape in botShapes)
                BotAvatar(
                  bot: Bot(
                    id: 'b-$shape',
                    name: shape,
                    shape: shape,
                    color: '#2563eb',
                  ),
                  running: shape == 'cloud',
                ),
            ],
          ),
        ),
      ),
    );

    expect(find.byType(BotAvatar), findsNWidgets(botShapes.length));
    expect(tester.takeException(), isNull);
  });

  testWidgets('BotChatScreen plan mode pill sends BotPhase.plan', (
    tester,
  ) async {
    final api = _CapturingApi();
    const bot = Bot(id: 'b1', name: '小助', description: '帮我干活');

    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          botApiProvider.overrideWithValue(api),
          sessionProvider.overrideWith(_FakeSession.new),
          botChatBotIdProvider.overrideWithValue('b1'),
        ],
        child: l10nApp(child: const BotChatScreen(bot: bot)),
      ),
    );
    await tester.pumpAndSettle();

    // Toggle "先规划再执行" mode.
    await tester.tap(find.byKey(const ValueKey('composer-plan-mode-pill')));
    await tester.pumpAndSettle();

    await tester.enterText(find.byType(TextField), '重构登录模块');
    await tester.tap(find.byIcon(Icons.arrow_upward_rounded));
    await tester.pumpAndSettle();

    expect(api.sent, isNotEmpty);
    expect(api.sent.last.$1, '重构登录模块');
    expect(api.sent.last.$2, BotPhase.plan);
  });
}
