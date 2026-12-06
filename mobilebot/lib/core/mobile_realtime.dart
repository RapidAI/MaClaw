import 'dart:async';
import 'dart:convert';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:web_socket_channel/io.dart';

import 'api_client.dart';
import 'providers.dart';

/// One event from the Hub's realtime channel.
///
/// The channel is a WebSocket that writes one JSON object per message.
/// Every event carries a `type`; the thing it is about sits under `task`
/// (an upload task, an assistant job, …).
class RealtimeEvent {
  const RealtimeEvent({required this.type, required this.data});

  /// What happened: `assistant_job`, `document_task`, …
  final String type;

  /// The whole message, as the Hub wrote it.
  final Map<String, dynamic> data;

  /// The id of the thing this event is about.
  String get taskId {
    final task = data['task'];
    if (task is Map) {
      final id = task['task_id'];
      if (id is String && id.isNotEmpty) return id;
    }
    final id = data['task_id'];
    return id is String ? id : '';
  }

  /// The payload of the thing this event is about.
  ///
  /// The Hub sends the same shape the status endpoint answers with, so a
  /// client can reuse its parser.
  Map<String, dynamic> get task {
    final value = data['task'];
    if (value is Map) return Map<String, dynamic>.from(value);
    return const {};
  }

  /// Reads one message. A message that is not JSON is not ours.
  static RealtimeEvent? tryParse(String message) {
    try {
      final decoded = jsonDecode(message);
      if (decoded is! Map) return null;
      final map = Map<String, dynamic>.from(decoded);
      final type = (map['type'] ?? '').toString().trim();
      if (type.isEmpty) return null;
      return RealtimeEvent(type: type, data: map);
    } on Object {
      return null;
    }
  }
}

/// The Hub's push channel for one account.
///
/// `GET /api/mobile/realtime` upgrades to a WebSocket and writes one JSON
/// object per message when something happens for this account: an upload
/// was parsed, a background job finished, … The phone uses it so it does
/// not have to ask every second whether the Hub is done.
///
/// The channel reconnects on its own: a phone loses the network all the
/// time, and a dropped push channel must not stay dropped.
class MobileRealtimeClient {
  MobileRealtimeClient(
    this._client, {
    RealtimeConnector? connect,
    List<int>? reconnectSeconds,
  })  : _connect = connect ?? _openChannel,
        _reconnectSeconds = List<int>.unmodifiable(
          reconnectSeconds ?? defaultReconnectSeconds,
        );

  final ApiClient _client;

  /// Opens the channel. A test replaces it with a fake.
  final RealtimeConnector _connect;

  /// How long to wait before the next attempt, after each failure.
  ///
  /// A phone loses the network all the time: the channel comes back
  /// quickly at first and then stops trying so hard.
  static const defaultReconnectSeconds = [1, 2, 5, 10, 30];

  /// The backoff of this client. A test shortens it.
  final List<int> _reconnectSeconds;

  final _events = StreamController<RealtimeEvent>.broadcast();

  /// The last event per task, kept until somebody asks for it.
  ///
  /// A push that arrives before the phone starts waiting for it would
  /// otherwise be lost: the Hub does not repeat it.
  final Map<String, RealtimeEvent> _pending = {};

  RealtimeSession? _session;
  Timer? _reconnect;
  var _attempts = 0;
  var _running = false;
  var _disposed = false;

  /// The events of this account.
  Stream<RealtimeEvent> get events => _events.stream;

  /// Whether the channel is up right now.
  bool get isConnected => _session != null;

  /// Opens the channel. Calling it twice does nothing.
  void start() {
    if (_disposed || _running) return;
    _running = true;
    unawaited(_open());
  }

  /// Closes the channel. A later [start] opens it again.
  void stop() {
    _running = false;
    _reconnect?.cancel();
    _reconnect = null;
    _teardown();
  }

  /// Closes the channel for good.
  void dispose() {
    _disposed = true;
    stop();
    unawaited(_events.close());
  }

  Future<void> _open() async {
    if (_disposed || !_running) return;
    final token = _client.account.token;
    final headers = token.isEmpty
        ? null
        : <String, dynamic>{'Authorization': 'Bearer $token'};
    final uri = _wsUri();
    try {
      final session = await _connect(uri, headers);
      if (_disposed || !_running) {
        await session.close();
        return;
      }
      _session = session;
      _attempts = 0;
      session.messages.listen(
        _onMessage,
        onError: (Object error) => _lost(),
        onDone: _lost,
        cancelOnError: true,
      );
    } on Object {
      _lost();
    }
  }

  /// The Hub speaks WebSocket: the scheme has to say so.
  Uri _wsUri() {
    final uri = Uri.parse(_client.absoluteUrl('/api/mobile/realtime'));
    return uri.replace(scheme: uri.scheme == 'https' ? 'wss' : 'ws');
  }

  /// The event about this task that arrived before the waiter asked.
  ///
  /// Taking it removes it: an event is handed out once, so a waiter that
  /// loops cannot spin on the same frame.
  RealtimeEvent? takePending(String type, String taskId) {
    if (taskId.isEmpty) return null;
    return _pending.remove('$type|$taskId');
  }

  void _onMessage(Object? message) {
    if (message is! String) return;
    final event = RealtimeEvent.tryParse(message);
    if (event == null || _events.isClosed) return;
    _remember(event);
    _events.add(event);
  }

  /// Keeps the last event of every task.
  void _remember(RealtimeEvent event) {
    final id = event.taskId;
    if (id.isEmpty) return;
    _pending['${event.type}|$id'] = event;
    // The buffer is a safety net, not a log: the oldest entries go.
    while (_pending.length > _pendingLimit) {
      _pending.remove(_pending.keys.first);
    }
  }

  /// How many events the buffer keeps.
  static const _pendingLimit = 64;

  /// The channel is gone: come back a little later.
  void _lost() {
    _teardown();
    if (_disposed || !_running) return;
    _attempts = (_attempts + 1).clamp(1, _reconnectSeconds.length);
    final delay = Duration(seconds: _reconnectSeconds[_attempts - 1]);
    _reconnect?.cancel();
    _reconnect = Timer(delay, () { unawaited(_open()); });
  }

  void _teardown() {
    final session = _session;
    _session = null;
    if (session != null) unawaited(session.close());
  }

  /// Opens the Hub's channel over a WebSocket.
  static Future<RealtimeSession> _openChannel(
    Uri uri,
    Map<String, dynamic>? headers,
  ) async {
    final channel = IOWebSocketChannel.connect(
      uri,
      headers: headers,
      // A dead network must not hang the connect: the channel gives up
      // and comes back a little later.
      connectTimeout: const Duration(seconds: 10),
    );
    await channel.ready;
    return RealtimeSession(
      messages: channel.stream,
      close: () => channel.sink.close().catchError((Object _) {}),
    );
  }
}

/// An open realtime channel.
class RealtimeSession {
  const RealtimeSession({required this.messages, required this.close});

  /// The messages the Hub writes.
  final Stream<Object?> messages;

  /// Closes the channel.
  final Future<void> Function() close;
}

/// Opens a realtime channel.
typedef RealtimeConnector = Future<RealtimeSession> Function(
  Uri uri,
  Map<String, dynamic>? headers,
);

/// The realtime channel of the active account.
///
/// One channel per account: it is opened when a page asks for it and
/// closed when the account is replaced.
final mobileRealtimeProvider = Provider<MobileRealtimeClient?>((ref) {
  final client = ref.watch(apiClientProvider);
  if (client == null) return null;
  final realtime = MobileRealtimeClient(client);
  ref.onDispose(realtime.dispose);
  return realtime;
});