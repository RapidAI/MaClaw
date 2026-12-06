import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/features/account/voice_live_transcript_switch.dart';

import 'l10n_test_helper.dart';

void main() {
  testWidgets('the switch says what it turns on', (tester) async {
    await tester.pumpWidget(
      l10nApp(
        child: const Scaffold(body: VoiceLiveTranscriptSwitch(value: true)),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.byKey(const ValueKey('vs-live-transcript')), findsOneWidget);
    expect(find.text('实时转写'), findsOneWidget);
    // The hint names the scope: the assistant, and the system recognizer
    // (the local engine has no partials to show).
    expect(find.textContaining('助手页'), findsOneWidget);
    expect(find.textContaining('系统识别可用'), findsOneWidget);
  });

  testWidgets('toggling reports the new choice', (tester) async {
    bool? seen;
    await tester.pumpWidget(
      l10nApp(
        child: Scaffold(
          body: VoiceLiveTranscriptSwitch(
            value: true,
            onChanged: (v) => seen = v,
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const ValueKey('vs-live-transcript')));
    await tester.pump();

    expect(seen, isFalse);
  });

  testWidgets('a busy sheet cannot change it', (tester) async {
    await tester.pumpWidget(
      l10nApp(
        child: const Scaffold(body: VoiceLiveTranscriptSwitch(value: false)),
      ),
    );
    await tester.pumpAndSettle();

    final tile = tester.widget<SwitchListTile>(
      find.byKey(const ValueKey('vs-live-transcript')),
    );
    expect(tile.value, isFalse);
    expect(tile.onChanged, isNull);
  });
}
