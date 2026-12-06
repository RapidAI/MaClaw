import 'dart:async';
import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/account_store.dart';
import 'package:mobilebot/core/api_client.dart';
import 'package:mobilebot/core/mobile_realtime.dart';

/// A Hub client that never talks to a Hub.
ApiClient _client({
  String hub = 'https://hub.example.com',
  String token = 'tok',
}) {
  return ApiClient(
    Account(
      key: 'phone:1',
      label: 'test',
      hubUrl: hub,
      token: token,
      addedAt: DateTime(2026),
    ),
  );
}

/// One open channel the test writes into.
class _FakeChannel {
  final controller = StreamController<Object?>();
  var closes = 0;

  Future<void> close() async {
    closes++;
    if (!controller.isClosed) await controller.close();
  }

  void push(Map<String, dynamic> frame) {
    controller.add(jsonEncode(frame));
  }
}

/// A connector that hands out fake channels.
class _FakeConnector {
  final channels = <_FakeChannel>[];
  final uris = <Uri>[];
  final headers = <Map<String, dynamic>?>[];

  int get calls => channels.length;

  Future<RealtimeSession> connect(
    Uri uri,
    Map<String, dynamic>? headers,
  ) async {
    uris.add(uri);
    this.headers.add(headers);
    final channel = _FakeChannel();
    channels.add(channel);
    return RealtimeSession(
      messages: channel.controller.stream,
      close: channel.close,
    );
  }
}

/// Lets the timers and the futures of the channel run.
Future<void> _settle() => Future<void>.delayed(const Duration(milliseconds: 30));

void main() {
  group('a frame of the Hub', () {
    test('is read into an event', () {
      final event = RealtimeEvent.tryParse(
        jsonEncode({
          'type': 'assistant_job',
          'task_id': 'job1',
          'status': 'running',
          'task': {
            'job_id': 'job1',
            'status': 'running',
            'thinking': ['正在读文件'],
          },
        }),
      );
      expect(event, isNotNull);
      expect(event!.type, 'assistant_job');
      expect(event.taskId, 'job1');
      expect(event.task['status'], 'running');
      expect(event.task['thinking'], ['正在读文件']);
    });

    test('that is not ours is not an event', () {
      expect(RealtimeEvent.tryParse('not json'), isNull);
      expect(RealtimeEvent.tryParse('[1,2,3]'), isNull);
      expect(RealtimeEvent.tryParse('{"status":"running"}'), isNull);
      expect(RealtimeEvent.tryParse('{"type":"   "}'), isNull);
    });
  });

  test('the channel opens with the credential of the account', () async {
    final connector = _FakeConnector();
    final realtime = MobileRealtimeClient(
      _client(),
      connect: connector.connect,
    );

    realtime.start();
    await _settle();

    expect(connector.calls, 1);
    expect(connector.uris.single.scheme, 'wss');
    expect(connector.uris.single.path, '/api/mobile/realtime');
    expect(connector.headers.single?['Authorization'], 'Bearer tok');
    expect(realtime.isConnected, isTrue);
    realtime.dispose();
  });

  test('a frame on the channel becomes an event', () async {
    final connector = _FakeConnector();
    final realtime = MobileRealtimeClient(
      _client(),
      connect: connector.connect,
    );
    final events = <RealtimeEvent>[];
    final subscription = realtime.events.listen(events.add);

    realtime.start();
    await _settle();
    connector.channels.first.push({
      'type': 'assistant_job',
      'task_id': 'job1',
      'task': {'job_id': 'job1', 'status': 'running'},
    });
    await _settle();

    expect(events, hasLength(1));
    expect(events.single.type, 'assistant_job');
    expect(events.single.taskId, 'job1');

    await subscription.cancel();
    realtime.dispose();
  });

  test('a frame that is not JSON is ignored', () async {
    final connector = _FakeConnector();
    final realtime = MobileRealtimeClient(
      _client(),
      connect: connector.connect,
    );
    final events = <RealtimeEvent>[];
    final subscription = realtime.events.listen(events.add);

    realtime.start();
    await _settle();
    connector.channels.first.controller.add('not json');
    await _settle();

    expect(events, isEmpty);
    await subscription.cancel();
    realtime.dispose();
  });

  test('a push that arrived earlier is still there for the waiter', () async {
    final connector = _FakeConnector();
    final realtime = MobileRealtimeClient(
      _client(),
      connect: connector.connect,
    );

    realtime.start();
    await _settle();
    connector.channels.first.push({
      'type': 'document_task',
      'task_id': 'up1',
      'task': {'task_id': 'up1', 'status': 'ready', 'draft_id': 'd1'},
    });
    await _settle();

    final pending = realtime.takePending('document_task', 'up1');
    expect(pending, isNotNull);
    expect(pending!.task['draft_id'], 'd1');
    // It is handed out once: a waiter that loops cannot spin on it.
    expect(realtime.takePending('document_task', 'up1'), isNull);
    realtime.dispose();
  });

  test('a channel that dies comes back', () async {
    final connector = _FakeConnector();
    final realtime = MobileRealtimeClient(
      _client(),
      connect: connector.connect,
      reconnectSeconds: const [0, 0],
    );

    realtime.start();
    await _settle();
    expect(connector.calls, 1);

    // The Hub drops the connection: the phone has to come back.
    await connector.channels.first.close();
    await _settle();

    expect(connector.calls, 2);
    realtime.dispose();
  });

  test('a stopped channel stays stopped', () async {
    final connector = _FakeConnector();
    final realtime = MobileRealtimeClient(
      _client(),
      connect: connector.connect,
      reconnectSeconds: const [0, 0],
    );

    realtime.start();
    await _settle();
    realtime.stop();
    await _settle();

    expect(connector.calls, 1);
    expect(connector.channels.first.closes, greaterThan(0));
    expect(realtime.isConnected, isFalse);
    realtime.dispose();
  });

  test('a Hub that is not there does not take the app down', () async {
    var calls = 0;
    final realtime = MobileRealtimeClient(
      _client(),
      connect: (uri, headers) async {
        calls++;
        if (calls == 1) throw StateError('no hub');
        final channel = _FakeChannel();
        return RealtimeSession(
          messages: channel.controller.stream,
          close: channel.close,
        );
      },
      reconnectSeconds: const [0, 0],
    );

    realtime.start();
    await _settle();

    expect(calls, 2);
    expect(realtime.isConnected, isTrue);
    realtime.dispose();
  });
}
