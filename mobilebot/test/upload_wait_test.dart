import 'dart:async';
import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/account_store.dart';
import 'package:mobilebot/core/api_client.dart';
import 'package:mobilebot/core/mobile_realtime.dart';
import 'package:mobilebot/features/assistant/assistant_api.dart';
import 'package:mobilebot/features/assistant/upload_wait.dart';

/// One open channel the test writes into.
class _FakeChannel {
  final controller = StreamController<Object?>();

  Future<void> close() async {
    if (!controller.isClosed) await controller.close();
  }

  void push(Map<String, dynamic> frame) {
    controller.add(jsonEncode(frame));
  }
}

/// A connector that hands out fake channels.
class _FakeConnector {
  final channels = <_FakeChannel>[];

  Future<RealtimeSession> connect(
    Uri uri,
    Map<String, dynamic>? headers,
  ) async {
    final channel = _FakeChannel();
    channels.add(channel);
    return RealtimeSession(
      messages: channel.controller.stream,
      close: channel.close,
    );
  }
}

/// A Hub client that never talks to a Hub.
ApiClient _client() => ApiClient(
  Account(
    key: 'phone:1',
    label: 'test',
    hubUrl: 'https://hub.example.com',
    token: 'tok',
    addedAt: DateTime(2026),
  ),
);

void main() {
  test('a push finishes the upload without a poll', () async {
    final connector = _FakeConnector();
    final realtime = MobileRealtimeClient(
      _client(),
      connect: connector.connect,
    );
    var polls = 0;

    final upload = waitForDocumentUpload(
      const DocUpload(taskId: 'up1', status: 'processing'),
      poll: (taskId) async {
        polls++;
        return const DocUpload(taskId: 'up1', status: 'ready', draftId: 'd1');
      },
      realtime: realtime,
      wait: const Duration(milliseconds: 300),
    );

    await Future<void>.delayed(const Duration(milliseconds: 30));
    connector.channels.first.push({
      'type': 'document_task',
      'task_id': 'up1',
      'task': {'task_id': 'up1', 'status': 'ready', 'draft_id': 'd1'},
    });

    final result = await upload;
    expect(result.draftId, 'd1');
    expect(result.isReady, isTrue);
    // The push was enough: the status endpoint was never asked.
    expect(polls, 0);
    realtime.dispose();
  });

  test('the poll takes over when the channel stays quiet', () async {
    var polls = 0;
    final result = await waitForDocumentUpload(
      const DocUpload(taskId: 'up1', status: 'processing'),
      poll: (taskId) async {
        polls++;
        return const DocUpload(taskId: 'up1', status: 'ready', draftId: 'd1');
      },
      realtime: null,
    );

    expect(result.draftId, 'd1');
    expect(polls, 1);
  });

  test('a push about another task does not finish this one', () async {
    final connector = _FakeConnector();
    final realtime = MobileRealtimeClient(
      _client(),
      connect: connector.connect,
    );
    var polls = 0;

    final upload = waitForDocumentUpload(
      const DocUpload(taskId: 'up1', status: 'processing'),
      poll: (taskId) async {
        polls++;
        return const DocUpload(taskId: 'up1', status: 'ready', draftId: 'd1');
      },
      realtime: realtime,
      wait: const Duration(milliseconds: 200),
    );

    await Future<void>.delayed(const Duration(milliseconds: 30));
    connector.channels.first.push({
      'type': 'document_task',
      'task_id': 'other',
      'task': {'task_id': 'other', 'status': 'ready', 'draft_id': 'other'},
    });

    final result = await upload;
    // The push was about somebody else's upload: this one had to wait.
    expect(polls, 1);
    expect(result.draftId, 'd1');
    realtime.dispose();
  });

  test('a push that arrived before the wait is not lost', () async {
    final connector = _FakeConnector();
    final realtime = MobileRealtimeClient(
      _client(),
      connect: connector.connect,
    );

    realtime.start();
    await Future<void>.delayed(const Duration(milliseconds: 30));
    connector.channels.first.push({
      'type': 'document_task',
      'task_id': 'up1',
      'task': {'task_id': 'up1', 'status': 'ready', 'draft_id': 'd1'},
    });
    await Future<void>.delayed(const Duration(milliseconds: 30));

    final result = await waitForDocumentUpload(
      const DocUpload(taskId: 'up1', status: 'processing'),
      poll: (taskId) async =>
          const DocUpload(taskId: 'up1', status: 'ready', draftId: 'fromPoll'),
      realtime: realtime,
      wait: const Duration(milliseconds: 200),
    );

    // The push that came in first is the one that counts.
    expect(result.draftId, 'd1');
    realtime.dispose();
  });
}
