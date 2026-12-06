import 'package:audioplayers_platform_interface/audioplayers_platform_interface.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/voice_engine.dart';
import 'package:mobilebot/features/assistant/assistant_voice_progress.dart';
import 'package:path_provider_platform_interface/path_provider_platform_interface.dart';

import 'l10n_test_helper.dart';
import 'voice_engine_isolate_test.dart'
    show FakeGlobal, FakePathProvider, FakePlayers;

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late VoiceEngine engine;

  setUp(() {
    PathProviderPlatform.instance = FakePathProvider();
    AudioplayersPlatformInterface.instance = FakePlayers();
    GlobalAudioplayersPlatformInterface.instance = FakeGlobal();
    engine = VoiceEngine();
  });

  tearDown(() => engine.dispose());

  Widget app() =>
      l10nApp(child: Scaffold(body: AssistantVoiceProgress(engine: engine)));

  testWidgets('the download bar names the stage and the progress', (
    tester,
  ) async {
    engine.downloadProgress.value = (stage: '下载 Kokoro 模型', progress: 0.42);

    await tester.pumpWidget(app());
    await tester.pump();

    expect(find.byKey(const ValueKey('assistant-voice-progress')), findsOneWidget);
    expect(find.text('下载 Kokoro 模型'), findsOneWidget);
    expect(find.text('42%'), findsOneWidget);
    expect(find.byType(LinearProgressIndicator), findsOneWidget);
  });

  testWidgets('no download, no bar', (tester) async {
    await tester.pumpWidget(app());
    await tester.pump();

    expect(find.byKey(const ValueKey('assistant-voice-progress')), findsNothing);
  });

  testWidgets('a failed download says why and draws no bar', (tester) async {
    engine.downloadProgress.value = (
      stage: '下载失败：boom',
      progress: -1,
    );

    await tester.pumpWidget(app());
    await tester.pump();

    expect(find.textContaining('下载失败'), findsOneWidget);
    expect(find.byType(LinearProgressIndicator), findsNothing);
  });

  testWidgets('a failed download leaves a retry button', (tester) async {
    var retried = 0;
    engine.downloadProgress.value = (stage: '下载失败：boom', progress: -1);

    await tester.pumpWidget(
      l10nApp(
        child: Scaffold(
          body: AssistantVoiceProgress(
            engine: engine,
            onRetry: () => retried++,
          ),
        ),
      ),
    );
    await tester.pump();

    // Without a way to try again, the red line is a dead end on the page.
    expect(
      find.byKey(const ValueKey('assistant-voice-progress-retry')),
      findsOneWidget,
    );
    expect(find.text('重试'), findsOneWidget);
    expect(find.byType(LinearProgressIndicator), findsNothing);

    await tester.tap(find.byKey(const ValueKey('assistant-voice-progress-retry')));
    await tester.pump();
    expect(retried, 1);

    // The line goes away once the download starts again.
    engine.downloadProgress.value = null;
    await tester.pump();
    expect(
      find.byKey(const ValueKey('assistant-voice-progress')),
      findsNothing,
    );
  });

  testWidgets('a failed download can be opened up', (tester) async {
    engine.downloadProgress.value = (
      stage:
          '下载失败：HttpException: Connection closed before full header was received (https://hub.example.com/models/kokoro.zip)',
      progress: -1,
    );

    await tester.pumpWidget(app());
    await tester.pump();

    // Two lines to start with: the reason carries the URL that failed, and
    // a line that ends in "…" tells the reader nothing.
    expect(tester.widget<Text>(find.textContaining('下载失败')).maxLines, 2);

    await tester.tap(
      find.byKey(const ValueKey('assistant-voice-progress-expand')),
    );
    await tester.pump();

    expect(tester.widget<Text>(find.textContaining('下载失败')).maxLines, isNull);
  });

  testWidgets('a failure that cannot be retried offers no button', (
    tester,
  ) async {
    engine.downloadProgress.value = (stage: '下载失败：boom', progress: -1);

    await tester.pumpWidget(app());
    await tester.pump();

    expect(
      find.byKey(const ValueKey('assistant-voice-progress-retry')),
      findsNothing,
    );
  });

  test('a retry takes the failed download away', () async {
    engine.downloadProgress.value = (stage: '下载失败：boom', progress: -1);

    await engine.autoEnsure();

    expect(engine.downloadProgress.value, isNull);
  });

  test('a download in flight keeps its bar', () async {
    engine.downloadProgress.value = (stage: '下载 Kokoro 模型', progress: 0.4);

    await engine.autoEnsure();

    // Only a failed download is cleared away. A running one keeps its bar:
    // the second caller joins that download instead of starting another
    // one, and the progress it reports belongs to the first caller.
    expect(engine.downloadProgress.value, isNotNull);
    expect(engine.downloadProgress.value!.progress, 0.4);
  });
}
