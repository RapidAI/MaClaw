import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/api_client.dart';
import '../../core/providers.dart';
import 'assistant_sse.dart';

/// Long-running official assistant job (`POST /api/mobile/agent/jobs`).
/// The Hub runs a full server-side agent (LLM + tools) — no Bot needed.
class AgentJob {
  final String jobId;
  final String status;
  final String answer;
  final String message;

  /// Live thinking trace while the job runs (tool steps), newest last. Empty
  /// once the job finishes — the answer replaces it in the UI. The wire field
  /// is `thinking`; `progress` stays the numeric 0..1 fraction other clients
  /// already parse.
  final List<String> progress;

  const AgentJob({
    this.jobId = '',
    this.status = '',
    this.answer = '',
    this.message = '',
    this.progress = const [],
  });

  bool get isActive {
    final s = status.toLowerCase();
    return s == 'queued' || s == 'running' || s == 'processing';
  }

  bool get isReady => status.toLowerCase() == 'ready';

  bool get isFailed {
    final s = status.toLowerCase();
    return s.contains('fail') || s.contains('error');
  }

  factory AgentJob.fromJson(Map<String, dynamic> json) {
    // The enqueue answer may nest the record under `job`.
    final nested = json['job'];
    if (nested is Map && (json['job_id'] == null || json['status'] == null)) {
      return AgentJob.fromJson(Map<String, dynamic>.from(nested));
    }
    return AgentJob(
      jobId: json['job_id'] as String? ?? '',
      status: json['status'] as String? ?? '',
      answer: json['answer'] as String? ?? '',
      message: json['message'] as String? ?? '',
      progress: [
        for (final line in json['thinking'] is List
            ? json['thinking'] as List
            : const [])
          if (line is String && line.trim().isNotEmpty) line,
      ],
    );
  }
}

/// Resumable document upload task (`POST /api/mobile/documents/upload`);
/// a finished upload yields `draftId`, bound to a job via `document_id`
/// so Hub-side OCR/parse results reach the agent.
class DocUpload {
  final String taskId;
  final String filename;
  final String status;
  final String draftId;
  final String message;

  const DocUpload({
    this.taskId = '',
    this.filename = '',
    this.status = '',
    this.draftId = '',
    this.message = '',
  });

  bool get isReady => status == 'ready' || draftId.isNotEmpty;

  bool get isFailed {
    final s = status.toLowerCase();
    return s.contains('fail') || s.contains('error');
  }

  factory DocUpload.fromJson(Map<String, dynamic> json) => DocUpload(
    taskId: json['task_id'] as String? ?? '',
    filename: json['filename'] as String? ?? '',
    status: json['status'] as String? ?? 'unknown',
    draftId: json['draft_id'] as String? ?? '',
    message: json['message'] as String? ?? '',
  );
}

/// What the assistant screen needs to run one turn.
///
/// An interface so a test can drive a turn without a Hub.
abstract class AssistantTurnSource {
  /// Streams one turn over server-sent events.
  ///
  /// [botId] hands the question to one of the person's own bots instead of
  /// to the assistant; the answer comes back over the same stream.
  /// [clientMessageId] is the per-turn key: the same key asks the same
  /// question again instead of starting a second run.
  Stream<AssistantEvent> streamAnswer({
    required String query,
    List<Map<String, String>> messages = const [],
    String documentId = '',
    String sessionId = '',
    String botId = '',
    String clientMessageId = '',
  });

  /// Enqueues the same turn as a background job: the fallback for a Hub
  /// without the streaming route.
  Future<AgentJob> createJob({
    required String query,
    List<Map<String, String>> messages = const [],
    String documentId = '',
    String sessionId = '',
    String botId = '',
    String clientMessageId = '',
  });

  /// The job status.
  Future<AgentJob> getJob(String jobId);

  /// Stops one background job.
  ///
  /// The other jobs of the session keep running: a session can hold
  /// several tasks at once, and only the one that is not wanted anymore
  /// stops.
  Future<void> cancelJob(String jobId);
}

class AssistantApi implements AssistantTurnSource {
  final ApiClient _client;

  AssistantApi(this._client);

  @override
  Future<AgentJob> createJob({
    required String query,
    List<Map<String, String>> messages = const [],
    String documentId = '',
    String sessionId = '',
    String botId = '',
    String clientMessageId = '',
  }) async {
    final data = await _client.guard(
      () => _client.dio.post<Map<String, dynamic>>(
        '/api/mobile/agent/jobs',
        data: {
          'query': query,
          if (messages.isNotEmpty) 'messages': messages,
          if (documentId.isNotEmpty) 'document_id': documentId,
          if (sessionId.isNotEmpty) 'session_id': sessionId,
          if (botId.isNotEmpty) 'bot_id': botId,
          if (clientMessageId.isNotEmpty) 'client_message_id': clientMessageId,
        },
        options: _client.opts(receiveTimeout: const Duration(seconds: 30)),
      ),
    );
    return AgentJob.fromJson(data);
  }

  @override
  Future<AgentJob> getJob(String jobId) async {
    final data = await _client.guard(
      () => _client.dio.get<Map<String, dynamic>>(
        '/api/mobile/agent/jobs/$jobId',
        options: _client.opts(),
      ),
    );
    return AgentJob.fromJson(data);
  }

  @override
  Future<void> cancelJob(String jobId) async {
    await _client.guard(
      () => _client.dio.delete<Map<String, dynamic>>(
        '/api/mobile/agent/jobs/$jobId',
        options: _client.opts(),
      ),
    );
  }

  /// Streams an assistant turn over server-sent events.
  ///
  /// `POST /api/mobile/search` with `stream: true` runs the same
  /// server-side agent the job endpoint runs, but pushes the turn instead of
  /// making the phone poll: meta, tool_call / tool_result, delta and done.
  ///
  /// Same house pattern as `remote_api.dart`: a raw HttpClient, an explicit
  /// `text/event-stream` check before the first frame, and a line-based
  /// frame reader. The job endpoint stays available for the paths that
  /// still need it (long attachments, background tasks).
  @override
  Stream<AssistantEvent> streamAnswer({
    required String query,
    List<Map<String, String>> messages = const [],
    String documentId = '',
    String sessionId = '',
    String botId = '',
    String clientMessageId = '',
  }) {
    // A controller, not an async* generator: the subscription has to be
    // cancellable at once. A generator waits for its next line before it
    // can be interrupted, so a cancelled turn would keep its connection
    // — and the Hub would keep working on the answer — long after the
    // person gave up on it.
    final controller = StreamController<AssistantEvent>();
    final client = HttpClient();
    client.connectionTimeout = const Duration(seconds: 10);
    var stopped = false;
    controller.onListen = () {
      unawaited(
        _pumpAnswer(
          controller: controller,
          client: client,
          stopped: () => stopped,
          body: {
            'query': query,
            'stream': true,
            if (messages.isNotEmpty) 'messages': messages,
            if (documentId.isNotEmpty) 'document_id': documentId,
            if (sessionId.isNotEmpty) 'session_id': sessionId,
            if (botId.isNotEmpty) 'bot_id': botId,
            if (clientMessageId.isNotEmpty) 'client_message_id': clientMessageId,
          },
        ),
      );
    };
    controller.onCancel = () {
      stopped = true;
      // Closing the connection is what stops the turn: the Hub reads the
      // request context and gives up on the answer.
      client.close(force: true);
      // The stream is over with it. A subscription only finishes its
      // cancel once the controller is closed.
      unawaited(controller.close());
    };
    return controller.stream;
  }

  /// Reads one streamed turn and pushes it into [controller].
  Future<void> _pumpAnswer({
    required StreamController<AssistantEvent> controller,
    required HttpClient client,
    required bool Function() stopped,
    required Map<String, dynamic> body,
  }) async {
    final parser = SseFrameParser();
    try {
      final uri = Uri.parse(_client.absoluteUrl('/api/mobile/search'));
      final request = await client.postUrl(uri);
      final token = _client.account.token;
      if (token.isNotEmpty) {
        request.headers.set(HttpHeaders.authorizationHeader, 'Bearer $token');
      }
      request.headers.set(HttpHeaders.acceptHeader, 'text/event-stream');
      request.headers.contentType = ContentType.json;
      request.write(jsonEncode(body));
      final response = await request.close();
      if (stopped()) return;
      final contentType = response.headers.contentType?.mimeType ?? '';
      if (response.statusCode != 200 ||
          !contentType.contains('text/event-stream')) {
        await response.drain<void>();
        if (response.statusCode == 401) _client.onAuthRejected?.call();
        // The caller falls back to the job endpoint: an older Hub has no
        // streaming route, and that must not look like a broken answer.
        _failAnswer(controller, StateError('sse-unavailable'));
        return;
      }
      await for (final line in response
          .transform(utf8.decoder)
          .transform(const LineSplitter())) {
        if (stopped()) return;
        final frame = parser.addLine(line);
        if (frame == null) continue;
        final event = assistantEventFromFrame(frame);
        if (event != null) controller.add(event);
      }
      if (stopped()) return;
      unawaited(controller.close());
    } on Object catch (error, stack) {
      if (stopped()) return;
      _failAnswer(controller, error, stack);
    } finally {
      client.close(force: true);
    }
  }

  /// Reports a failure of the stream.
  void _failAnswer(
    StreamController<AssistantEvent> controller,
    Object error, [
    StackTrace? stack,
  ]) {
    if (controller.isClosed) return;
    controller.addError(error, stack);
    unawaited(controller.close());
  }

  Future<DocUpload> uploadDocument(String path) async {
    final data = await _client.guard(
      () => _client.dio.post<Map<String, dynamic>>(
        '/api/mobile/documents/upload',
        data: FormData.fromMap({'file': MultipartFile.fromFileSync(path)}),
        options: _client.opts(
          sendTimeout: const Duration(minutes: 2),
          receiveTimeout: const Duration(seconds: 30),
        ),
      ),
    );
    return DocUpload.fromJson(data);
  }

  Future<DocUpload> getUploadTask(String taskId) async {
    final data = await _client.guard(
      () => _client.dio.get<Map<String, dynamic>>(
        '/api/mobile/documents/upload/${Uri.encodeComponent(taskId)}',
        options: _client.opts(),
      ),
    );
    return DocUpload.fromJson(data);
  }
}

final assistantApiProvider = Provider<AssistantApi?>((ref) {
  final client = ref.watch(apiClientProvider);
  return client == null ? null : AssistantApi(client);
});

/// The turn source the assistant screen uses.
///
/// Kept apart from [assistantApiProvider] so a test can drive a turn
/// without a Hub, and so the screen only depends on the three calls a turn
/// actually needs.
final assistantTurnProvider = Provider<AssistantTurnSource?>((ref) {
  return ref.watch(assistantApiProvider);
});
