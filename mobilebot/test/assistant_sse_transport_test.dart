import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/account_store.dart';
import 'package:mobilebot/core/api_client.dart';
import 'package:mobilebot/features/assistant/assistant_api.dart';
import 'package:mobilebot/features/assistant/assistant_sse.dart';

/// The wire path, against a real socket.
///
/// The screen tests inject a fake turn source, so the HTTP half — the
/// content-type check, the credential branch, the line reader — had no
/// coverage at all. This runs a local server that speaks the Hub's SSE
/// format, byte for byte.
void main() {
  late HttpServer server;

  Future<void> serve(
    Future<void> Function(HttpRequest request, String body) handler,
  ) async {
    server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    server.listen((request) async {
      var body = '';
      try {
        body = await utf8.decodeStream(request);
      } on Object {
        // The client may hang up before the body is read.
      }
      try {
        await handler(request, body);
      } finally {
        try {
          await request.response.close();
        } on Object {
          // The client already closed the connection.
        }
      }
    });
  }

  ApiClient clientFor(HttpServer s, {void Function()? onAuthRejected}) {
    return ApiClient(
      Account(
        key: 'phone:1',
        label: 'test',
        hubUrl: 'http://127.0.0.1:${s.port}',
        token: 'tok',
        addedAt: DateTime(2026),
      ),
      onAuthRejected: onAuthRejected,
    );
  }

  tearDown(() async {
    await server.close(force: true);
  });

  test('the frames of a real response become events', () async {
    await serve((request, body) async {
      request.response.headers.contentType = ContentType(
        'text',
        'event-stream',
      );
      request.response.write(
        'event: meta\ndata: {"agent":true,"tools":["web_search"]}\n\n',
      );
      request.response.write('event: delta\ndata: {"text":"hi"}\n\n');
      request.response.write(
        'event: done\ndata: {"answer":"hi","citations":[]}\n\n',
      );
      await request.response.flush();
    });

    final events = await AssistantApi(
      clientFor(server),
    ).streamAnswer(query: 'q').toList();

    expect(events, hasLength(3));
    expect(events.first, isA<AssistantMeta>());
    expect((events.first as AssistantMeta).tools, ['web_search']);
    expect((events[1] as AssistantDelta).text, 'hi');
    expect((events.last as AssistantDone).answer, 'hi');
  });

  test('a hub without the streaming route is reported, not swallowed', () async {
    await serve((request, body) async {
      request.response.statusCode = HttpStatus.notFound;
      request.response.write('{"code":"NOT_FOUND"}');
    });

    await expectLater(
      AssistantApi(clientFor(server)).streamAnswer(query: 'q').toList(),
      throwsA(isA<StateError>()),
    );
  });

  test('a rejected credential ends the session', () async {
    var rejected = false;
    await serve((request, body) async {
      request.response.statusCode = HttpStatus.unauthorized;
      request.response.write('{"code":"UNAUTHORIZED"}');
    });

    await expectLater(
      AssistantApi(
        clientFor(server, onAuthRejected: () => rejected = true),
      ).streamAnswer(query: 'q').toList(),
      throwsA(isA<StateError>()),
    );
    expect(rejected, isTrue);
  });

  test('a cancelled turn closes the connection at once', () async {
    // The whole point of stopping a turn: the Hub must see the request
    // go away, or it keeps working for an answer nobody will read.
    //
    // A raw socket, not an HttpServer: a half-closed connection still
    // accepts writes, so the server only notices the client leaving
    // when its read ends.
    var sawClose = false;
    final raw = await ServerSocket.bind(InternetAddress.loopbackIPv4, 0);
    raw.listen((socket) {
      unawaited(() async {
        // The socket is a single-subscription stream: one read loop has
        // to carry the request and the wait for the client to leave.
        final head = StringBuffer();
        var answered = false;
        await for (final chunk in socket) {
          if (answered) continue;
          head.write(utf8.decode(chunk));
          final text = head.toString();
          final end = text.indexOf('\r\n\r\n');
          if (end < 0) continue;
          final length = RegExp(
            r'content-length:\s*(\d+)',
            caseSensitive: false,
          ).firstMatch(text.substring(0, end));
          final want = length == null ? 0 : int.parse(length.group(1)!);
          if (text.length - end - 4 < want) continue;
          socket.write(
            'HTTP/1.1 200 OK\r\n'
            'Content-Type: text/event-stream\r\n'
            '\r\n'
            'event: delta\ndata: {"text":"x"}\n\n',
          );
          await socket.flush();
          answered = true;
        }
        // The read ended: the client hung up.
        sawClose = true;
        await socket.close();
      }());
    });
    addTearDown(() async => raw.close());

    final subscription = AssistantApi(
      ApiClient(
        Account(
          key: 'phone:1',
          label: 'test',
          hubUrl: 'http://127.0.0.1:${raw.port}',
          token: 'tok',
          addedAt: DateTime(2026),
        ),
      ),
    ).streamAnswer(query: 'q').listen((event) {}, onError: (Object error) {});
    await Future<void>.delayed(const Duration(milliseconds: 200));

    // The cancel must not wait for the stream to end.
    unawaited(subscription.cancel());

    for (var i = 0; i < 60 && !sawClose; i++) {
      await Future<void>.delayed(const Duration(milliseconds: 50));
    }
    expect(sawClose, isTrue);
  });

  test('the request carries the query and asks for a stream', () async {
    String? body;
    String? accept;
    await serve((request, requestBody) async {
      body = requestBody;
      accept = request.headers.value(HttpHeaders.acceptHeader);
      request.response.headers.contentType = ContentType(
        'text',
        'event-stream',
      );
      request.response.write('event: done\ndata: {"answer":"ok"}\n\n');
      await request.response.flush();
    });

    await AssistantApi(clientFor(server)).streamAnswer(
      query: '上海天气',
      messages: const [
        {'role': 'user', 'content': '上一个问题'},
      ],
      documentId: 'draft-1',
    ).toList();

    expect(accept, contains('text/event-stream'));
    expect(body, contains('"query":"上海天气"'));
    expect(body, contains('"stream":true'));
    expect(body, contains('"document_id":"draft-1"'));
    expect(body, contains('上一个问题'));
  });
}
