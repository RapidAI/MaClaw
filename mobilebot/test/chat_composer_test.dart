import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/chat_ui.dart';
import 'package:mobilebot/core/theme.dart';
import 'package:mobilebot/l10n/gen/app_localizations.dart';

/// The composer with its own theme and the Chinese strings.
Widget _composer({
  required TextEditingController controller,
  required bool busy,
  required VoidCallback onTalkStart,
  required VoidCallback onTalkEnd,
}) =>
    MaterialApp(
      theme: AppTheme.light(),
      locale: const Locale('zh'),
      localizationsDelegates: AppLocalizations.localizationsDelegates,
      supportedLocales: AppLocalizations.supportedLocales,
      debugShowCheckedModeBanner: false,
      home: Scaffold(
        body: ChatComposer(
          controller: controller,
          hint: '说点什么',
          sending: false,
          busy: busy,
          onSend: () {},
          onTalkStart: onTalkStart,
          onTalkMove: (_) {},
          onTalkEnd: onTalkEnd,
          onTalkCancel: () {},
        ),
      ),
    );

void main() {
  testWidgets('the talk ends even when the button is disabled mid-press', (
    tester,
  ) async {
    final controller = TextEditingController();
    addTearDown(controller.dispose);
    var started = 0;
    var ended = 0;

    await tester.pumpWidget(
      _composer(
        controller: controller,
        busy: false,
        onTalkStart: () => started++,
        onTalkEnd: () => ended++,
      ),
    );

    final gesture = await tester.startGesture(
      tester.getCenter(find.byIcon(Icons.mic_none)),
    );
    await tester.pump();
    expect(started, 1);

    // The button is disabled while the finger is still down (an upload
    // is running, say). The press belongs to this button, so the release
    // has to end the talk: swallowing it would leave the page talking.
    await tester.pumpWidget(
      _composer(
        controller: controller,
        busy: true,
        onTalkStart: () => started++,
        onTalkEnd: () => ended++,
      ),
    );
    await tester.pump();

    await gesture.up();
    await tester.pump();
    expect(ended, 1);
  });

  testWidgets('a press that never started does not end a turn', (
    tester,
  ) async {
    final controller = TextEditingController();
    addTearDown(controller.dispose);
    var started = 0;
    var ended = 0;

    await tester.pumpWidget(
      _composer(
        controller: controller,
        busy: false,
        onTalkStart: () => started++,
        onTalkEnd: () => ended++,
      ),
    );

    // A press on a disabled button never starts a talk, so its release
    // must not end one either.
    await tester.pumpWidget(
      _composer(
        controller: controller,
        busy: true,
        onTalkStart: () => started++,
        onTalkEnd: () => ended++,
      ),
    );
    await tester.pump();

    final gesture = await tester.startGesture(
      tester.getCenter(find.byIcon(Icons.mic_none)),
    );
    await tester.pump();
    await gesture.up();
    await tester.pump();

    expect(started, 0);
    expect(ended, 0);
  });
}