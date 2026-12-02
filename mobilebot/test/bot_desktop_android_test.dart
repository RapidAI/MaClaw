import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/account_store.dart';
import 'package:mobilebot/core/api_client.dart';
import 'package:mobilebot/features/bots/bot_api.dart';
import 'package:mobilebot/features/bots/bot_desktop_android.dart';

import 'l10n_test_helper.dart';

class _FakeDesktopApi extends BotApi {
  _FakeDesktopApi() : super(ApiClient(_account));

  Map<String, dynamic> frame = const {};
  Object? frameError;
  final List<Map<String, dynamic>> inputs = [];

  @override
  Future<Map<String, dynamic>> desktopFrame(String botId) async {
    if (frameError != null) throw frameError!;
    return frame;
  }

  @override
  Future<Map<String, dynamic>> desktopInput(
    String botId,
    Map<String, dynamic> input,
  ) async {
    inputs.add(input);
    return {'ok': true};
  }
}

// The hub answers `image_base64`; the widget decodes bytes directly. One
// opaque 1×1 PNG is enough for Image.memory to decode in tests.
const _png1x1 =
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';

final _account = Account(
  key: 'test@example.com',
  label: 'test',
  hubUrl: 'https://hub.example.com',
  token: 'tok',
  clientId: 'c1',
  addedAt: DateTime(2026),
);

AndroidDesktopBody _body(_FakeDesktopApi api, {bool controlling = false}) =>
    AndroidDesktopBody(api: api, botId: 'b1', controlling: controlling);

void main() {
  testWidgets('renders the polled frame and stays quiet when it is fresh', (
    tester,
  ) async {
    final api = _FakeDesktopApi()
      ..frame = {
        'desktop_state': 'running',
        'desktop_type': 'android_phone',
        'width': 1080,
        'height': 2400,
        'mime': 'image/png',
        'image_base64': _png1x1,
      };
    await tester.pumpWidget(l10nApp(child: _body(api)));
    await tester.pumpAndSettle();
    expect(find.byType(Image), findsOneWidget);
    expect(find.byKey(const ValueKey('android-status')), findsNothing);
  });

  testWidgets('an asleep screen says so instead of pretending to fetch', (
    tester,
  ) async {
    final api = _FakeDesktopApi()
      ..frame = {'desktop_state': 'asleep', 'desktop_type': 'android_phone'};
    await tester.pumpWidget(l10nApp(child: _body(api)));
    await tester.pump();
    final status = tester.widget<Text>(
      find.byKey(const ValueKey('android-status')),
    );
    expect(status.data, '画面暂时刷新不了，稍候重试');
    expect(find.byType(Image), findsNothing);
  });

  testWidgets('controlling taps land on device pixels', (tester) async {
    final api = _FakeDesktopApi()
      ..frame = {
        'desktop_state': 'running',
        'desktop_type': 'android_phone',
        'width': 1080,
        'height': 2400,
        'mime': 'image/png',
        'image_base64': _png1x1,
      };
    tester.view.physicalSize = const Size(540, 1200);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(l10nApp(child: _body(api, controlling: true)));
    await tester.pumpAndSettle();
    // The 1080×2400 frame fits a 540×1200 box at half scale exactly.
    await tester.tap(find.byType(GestureDetector));
    await tester.pump();
    expect(api.inputs, hasLength(1));
    final tap = api.inputs.single;
    expect(tap['action'], 'tap');
    expect(tap['x'], 540);
    expect(tap['y'], 1200);
  });

  testWidgets('a height-limited landscape box maps through the letterbox', (
    tester,
  ) async {
    final api = _FakeDesktopApi()
      ..frame = {
        'desktop_state': 'running',
        'desktop_type': 'android_phone',
        'width': 1080,
        'height': 2400,
        'mime': 'image/png',
        'image_base64': _png1x1,
      };
    // The desktop page locks landscape: an 800×360 box shows the portrait
    // frame height-limited (scale 0.15, drawn 162×360, left margin 319).
    // (400, 90) is inside the drawn strip; the width-only scale this
    // replaces would have mapped it to the wrong device pixel.
    tester.view.physicalSize = const Size(800, 360);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(l10nApp(child: _body(api, controlling: true)));
    await tester.pumpAndSettle();
    await tester.tapAt(const Offset(400, 90));
    await tester.pump();
    expect(api.inputs, hasLength(1));
    final tap = api.inputs.single;
    expect(tap['action'], 'tap');
    expect(tap['x'], 540);
    expect(tap['y'], 600);
  });
}
