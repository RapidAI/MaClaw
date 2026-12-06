import 'dart:math' as math;

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/chat_ui.dart';
import 'package:mobilebot/core/theme.dart';

import 'package:mobilebot/l10n/gen/app_localizations.dart';

/// The ball on a page of its own.
///
/// The app's own theme, so the colors here are the colors the phone
/// shows.
Widget _orb({
  ValueListenable<double?>? level,
  bool cancelArmed = false,
  Locale locale = const Locale('zh'),
}) =>
    MaterialApp(
      theme: AppTheme.light(),
      locale: locale,
      localizationsDelegates: AppLocalizations.localizationsDelegates,
      supportedLocales: AppLocalizations.supportedLocales,
      debugShowCheckedModeBanner: false,
      home: Scaffold(
        body: Center(child: VoiceOrb(level: level, cancelArmed: cancelArmed)),
      ),
    );

/// Takes the ball off the screen.
///
/// Its ring breathes forever, and a test that ends with a live ticker
/// fails — so every test that raises the ball puts it away again.
Future<void> _unmount(WidgetTester tester) async {
  await tester.pumpWidget(const SizedBox.shrink());
}

void main() {
  testWidgets('the ball shows the mic and what releasing will do', (
    tester,
  ) async {
    await tester.pumpWidget(_orb());

    expect(find.byKey(const ValueKey('voice-orb')), findsOneWidget);
    expect(find.byIcon(Icons.mic), findsOneWidget);
    expect(find.text('松开发送'), findsOneWidget);

    // The ball is a 96px disc with the release line under it.
    final ball = tester.getSize(find.byKey(const ValueKey('voice-orb')));
    expect(ball.height, closeTo(96 + 34, 0.01));

    await _unmount(tester);
  });

  testWidgets('the armed cancel says so and turns the mic red', (
    tester,
  ) async {
    await tester.pumpWidget(_orb(cancelArmed: true));

    expect(find.text('松开取消'), findsOneWidget);
    expect(find.text('松开发送'), findsNothing);
    final icon = tester.widget<Icon>(find.byIcon(Icons.mic));
    expect(icon.color, AppTheme.light().colorScheme.error);

    await _unmount(tester);
  });

  testWidgets('the ring follows the level', (tester) async {
    final level = ValueNotifier<double?>(null);
    await tester.pumpWidget(_orb(level: level));

    final quiet = tester.widget<CustomPaint>(
      find.byKey(const ValueKey('voice-orb-ring')),
    );
    level.value = 0.9;
    await tester.pump();
    final loud = tester.widget<CustomPaint>(
      find.byKey(const ValueKey('voice-orb-ring')),
    );

    // The level reaches the painter, and a changed level repaints.
    expect(loud.painter, isNot(same(quiet.painter)));
    expect(quiet.painter!.shouldRepaint(loud.painter!), isTrue);

    await _unmount(tester);
    level.dispose();
  });

  testWidgets('the longest shipped hint fits the ball', (tester) async {
    tester.view.physicalSize = const Size(780, 1688);
    tester.view.devicePixelRatio = 2;
    addTearDown(tester.view.reset);

    // Mongolian has the longest release line in the bundle.
    await tester.pumpWidget(_orb(locale: const Locale('mn')));

    expect(tester.takeException(), isNull);
    // The hint never widens the ball past its cap.
    expect(
      tester.getSize(find.byKey(const ValueKey('voice-orb-hint'))).width,
      lessThanOrEqualTo(96 * 3),
    );

    await _unmount(tester);
  });

  test('the waveform grows with the voice', () {
    const diameter = 96.0;
    final quiet = waveformBarLength(
      diameter: diameter,
      level: 0,
      theta: math.pi / 6,
    );
    final loud = waveformBarLength(
      diameter: diameter,
      level: 1,
      theta: math.pi / 6,
    );
    expect(loud, greaterThan(quiet));
    // The bar never leaves the ring.
    expect(loud, lessThanOrEqualTo(diameter / 2 * (1 - 0.52)));
  });

  test('the ring has three soft lobes', () {
    // A lobe sits at pi/6, the valley between two lobes at 0.
    final lobe = waveformBarLength(diameter: 96, level: 1, theta: math.pi / 6);
    final valley = waveformBarLength(diameter: 96, level: 1, theta: 0);
    expect(lobe, greaterThan(valley));
    // The ring closes on itself: the same angle one turn later paints the
    // same bar.
    final again = waveformBarLength(
      diameter: 96,
      level: 1,
      theta: math.pi / 6 + 2 * math.pi,
    );
    expect(again, closeTo(lobe, 0.0001));
  });
}