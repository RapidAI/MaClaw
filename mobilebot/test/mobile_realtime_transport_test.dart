import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/account_store.dart';
import 'package:mobilebot/core/api_client.dart';
import 'package:mobilebot/core/mobile_realtime.dart';

/// The wire path, against a real socket.
///
/// The screen tests inject a fake channel, so the WebSocket half — the
/// handshake, the credential header, the frame reader — had no coverage.
/// This runs a local server that speaks the Hub's realtime format.
void main() {
  late HttpServer server;
  final seenAuth = <String?>[];
  final seenPaths = <String>[];

  setUp(() async {
    seenAuth.clear();
    seenPaths.clear();
    server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    server.listen((request) async {
      seenAuth.add(request.headers.value('Authorization'));
      seenPaths.add(request.uri.path);
      final socket = await WebSocketTransformer.upgrade(request);
      socket.add(
        jsonEncode({
          'type': 'assistant_job',
          'task_id': 'job1',
          'status': 'running',
          'task': {'job_id': 'job1', 'status': 'running'},
        }),
      );
      await socket.close();
    });
  });

  tearDown(() async {
    await server.close(force: true);
  });

  ApiClient clientFor() => ApiClient(
    Account(
      key: 'phone:1',
      label: 'test',
      hubUrl: 'http://127.0.0.1:${server.port}',
      token: 'tok',
      addedAt: DateTime(2026),
    ),
  );

  test('the credential travels with the handshake', () async {
    final realtime = MobileRealtimeClient(
      clientFor(),
      // The server hangs up after the first frame: the client must not
      // keep trying to come back while the test runs.
      reconnectSeconds: const [600],
    );

    realtime.start();
    await Future<void>.delayed(const Duration(milliseconds: 400));

    expect(seenAuth, isNotEmpty);
    expect(seenAuth.first, 'Bearer tok');
    expect(seenPaths.first, '/api/mobile/realtime');
    realtime.dispose();
  });

  test('a frame of the Hub becomes an event', () async {
    final realtime = MobileRealtimeClient(
      clientFor(),
      reconnectSeconds: const [600],
    );
    final events = <RealtimeEvent>[];
    final subscription = realtime.events.listen(events.add);

    realtime.start();
    await Future<void>.delayed(const Duration(milliseconds: 400));

    expect(events, hasLength(1));
    expect(events.single.type, 'assistant_job');
    expect(events.single.taskId, 'job1');
    expect(events.single.task['status'], 'running');
    await subscription.cancel();
    realtime.dispose();
  });

  test('a socket the Hub drops comes back', () async {
    final realtime = MobileRealtimeClient(
      clientFor(),
      // The server hangs up after every frame, so the client has to come
      // back on its own.
      reconnectSeconds: const [1],
    );

    realtime.start();
    await Future<void>.delayed(const Duration(milliseconds: 300));
    expect(seenAuth, hasLength(1));

    // The phone opens the channel again, with the same credential.
    await Future<void>.delayed(const Duration(milliseconds: 1200));
    expect(seenAuth.length, greaterThanOrEqualTo(2));
    expect(seenAuth.last, 'Bearer tok');
    realtime.dispose();
  });
}
