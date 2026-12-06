import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/app_links.dart';
import 'package:mobilebot/features/cloud/cloud_models.dart';
import 'package:mobilebot/features/remote/remote_models.dart';

/// A link from outside the app has to become a route the app can open.
///
/// The link carries ids, never objects: the screen behind the route fetches
/// its subject by id (see core/deep_link.dart).
void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  group('外部链接 → 路由', () {
    test('房间：链接后面就是 App 自己的路', () {
      expect(
        routeForExternalLink(Uri.parse('maclaw://app/rooms/42')),
        '/rooms/42',
      );
    });

    test('手写的链接常漏掉 host，两种写法都认', () {
      expect(
        routeForExternalLink(Uri.parse('maclaw:///rooms/42')),
        '/rooms/42',
      );
    });

    test('云端任务：实例与任务两个 id 都要', () {
      expect(
        routeForExternalLink(
          Uri.parse('maclaw://app/cloud/task?i=inst-1&t=task-7'),
        ),
        '/cloud/task?i=inst-1&t=task-7',
      );
    });

    test('远控任务：授权与路径都要，名字可以没有', () {
      expect(
        routeForExternalLink(
          Uri.parse('maclaw://app/remote/task?g=grant-1&p=%2Ftmp%2Frun'),
        ),
        '/remote/task?g=grant-1&p=%2Ftmp%2Frun&n=',
      );
      expect(
        routeForExternalLink(
          Uri.parse('maclaw://app/remote/task?g=grant-1&p=%2Ftmp%2Frun&n=Build'),
        ),
        '/remote/task?g=grant-1&p=%2Ftmp%2Frun&n=Build',
      );
    });

    test('助手页：一个不需要 id 的落点', () {
      expect(
        routeForExternalLink(Uri.parse('maclaw://app/assistant')),
        '/assistant',
      );
    });

    test('别人的链接不认：scheme 不对', () {
      expect(routeForExternalLink(Uri.parse('https://app/rooms/42')), isNull);
    });

    test('别人的链接不认：host 不对', () {
      expect(routeForExternalLink(Uri.parse('maclaw://other/rooms/42')), isNull);
    });

    test('缺 id 的链接不认', () {
      expect(routeForExternalLink(Uri.parse('maclaw://app/rooms')), isNull);
      expect(routeForExternalLink(Uri.parse('maclaw://app/rooms/')), isNull);
      expect(
        routeForExternalLink(Uri.parse('maclaw://app/cloud/task?i=inst-1')),
        isNull,
      );
      expect(
        routeForExternalLink(Uri.parse('maclaw://app/remote/task?g=grant-1')),
        isNull,
      );
    });

    test('不认识的路不认', () {
      expect(routeForExternalLink(Uri.parse('maclaw://app/nonsense')), isNull);
      expect(routeForExternalLink(Uri.parse('maclaw://app/')), isNull);
      expect(routeForExternalLink(Uri.parse('maclaw://app')), isNull);
    });

    test('链接里的查询键和路由用的是同一批', () {
      // They must agree: a link that names the instance under a different
      // key would reach the screen with nothing to fetch.
      expect(linkInstanceKey, cloudTaskInstanceKey);
      expect(linkTaskKey, cloudTaskIdKey);
      expect(linkGrantKey, remoteTaskGrantKey);
      expect(linkPathKey, remoteTaskPathKey);
      expect(linkNameKey, remoteTaskNameKey);
    });
  });

  group('平台通道', () {
    const method = MethodChannel('test/deeplink');
    const events = EventChannel('test/deeplink/events');
    // An event channel listens over a method channel of the same name.
    const eventMethod = MethodChannel('test/deeplink/events');
    final messenger =
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;

    tearDown(() {
      messenger.setMockMethodCallHandler(method, null);
      messenger.setMockMethodCallHandler(eventMethod, null);
    });

    test('冷启动：原生侧交来启动链接', () async {
      messenger.setMockMethodCallHandler(method, (call) async {
        if (call.method == 'getInitialLink') return 'maclaw://app/rooms/42';
        return null;
      });
      final service = ExternalLinkService(channel: method, events: events);

      expect(
        await service.initialLink(),
        Uri.parse('maclaw://app/rooms/42'),
      );
    });

    test('运行中：原生侧推来的链接', () async {
      messenger.setMockMethodCallHandler(eventMethod, (call) async => null);
      final service = ExternalLinkService(channel: method, events: events);
      final seen = <Uri>[];
      final subscription = service.links().listen(seen.add);

      await messenger.handlePlatformMessage(
        'test/deeplink/events',
        const StandardMethodCodec()
            .encodeSuccessEnvelope('maclaw://app/assistant'),
        (_) {},
      );
      await Future<void>.delayed(Duration.zero);

      expect(seen, [Uri.parse('maclaw://app/assistant')]);
      await subscription.cancel();
    });

    test('没有原生侧不算错', () async {
      final service = ExternalLinkService(
        channel: const MethodChannel('test/absent'),
        events: const EventChannel('test/absent/events'),
      );

      expect(await service.initialLink(), isNull);
    });
  });
}
