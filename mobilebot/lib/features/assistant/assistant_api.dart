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

  const AgentJob({
    this.jobId = '',
    this.status = '',
    this.answer = '',
    this.message = '',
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

  /// Downloads the synced desktop-user profile document from Hub.
  ///
  /// Soft-fails to an empty map when the account has no cloud profile yet
  /// (404 / has_document=false) so empty-state suggestions can fall back to
  /// the built-in chips. Transient Hub faults (5xx / network / other 4xx)
  /// rethrow so the sheet can show an error and chips can retry — they must
  /// not be painted as "no profile". A rejected credential still trips
  /// [ApiClient.onAuthRejected].
  Future<Map<String, dynamic>> fetchDesktopUserProfile() async {
    final status = await _client.guard(
      () => _client.dio.get<Map<String, dynamic>>(
        '/api/profile/status',
        queryParameters: const {'scope': 'desktop-user'},
        options: _client.opts(),
      ),
    );
    if (status['has_document'] != true) {
      return const <String, dynamic>{};
    }
    try {
      final response = await _client.dio.get<Map<String, dynamic>>(
        '/api/profile',
        queryParameters: const {'scope': 'desktop-user'},
        options: _client.opts(),
      );
      final code = response.statusCode ?? 0;
      if (code == 401) {
        _client.onAuthRejected?.call();
        return const <String, dynamic>{};
      }
      if (code == 404) return const <String, dynamic>{};
      if (code < 200 || code >= 300) {
        throw DioException(
          requestOptions: response.requestOptions,
          response: response,
          type: DioExceptionType.badResponse,
          message: 'profile get $code',
        );
      }
      // Status already said has_document: a null/empty body is still a
      // document shell (so the sheet can offer clear), not "not synced".
      final data = response.data;
      if (data == null || data.isEmpty) {
        return const <String, dynamic>{'dimensions': <String, dynamic>{}};
      }
      return data;
    } on DioException catch (error) {
      if (error.response?.statusCode == 401) {
        _client.onAuthRejected?.call();
        return const <String, dynamic>{};
      }
      if (error.response?.statusCode == 404) {
        return const <String, dynamic>{};
      }
      rethrow;
    }
  }

  /// Clears the Hub-synced desktop-user profile document.
  ///
  /// Returns false on auth / network / server failure so the UI can keep the
  /// local rows and ask the person to retry. Auth rejection still notifies
  /// the session via [ApiClient.onAuthRejected].
  Future<bool> clearDesktopUserProfile() async {
    try {
      final response = await _client.dio.delete<Map<String, dynamic>>(
        '/api/profile',
        queryParameters: const {'scope': 'desktop-user'},
        options: _client.opts(),
      );
      final code = response.statusCode ?? 0;
      if (code == 401) {
        _client.onAuthRejected?.call();
        return false;
      }
      return code >= 200 && code < 300;
    } on DioException catch (error) {
      if (error.response?.statusCode == 401) {
        _client.onAuthRejected?.call();
      }
      return false;
    }
  }

  /// Parses Hub profile timestamps. Go `encoding/json` emits RFC3339Nano
  /// (up to 9 fractional digits); Dart [DateTime.tryParse] only accepts ≤6,
  /// so nanos must be trimmed or a re-confirmed dim looks still-cleared.
  static DateTime? profileParseTime(Object? raw) {
    if (raw == null) return null;
    var s = '$raw'.trim();
    if (s.isEmpty) return null;
    final direct = DateTime.tryParse(s);
    if (direct != null) return direct;
    // Trim fractional seconds past microseconds: .123456789Z → .123456Z
    final trimmed = s.replaceFirstMapped(
      RegExp(r'(\.\d{6})\d+'),
      (m) => m[1]!,
    );
    if (trimmed != s) {
      final parsed = DateTime.tryParse(trimmed);
      if (parsed != null) return parsed;
    }
    // Last resort: drop the fractional part entirely.
    final noFrac = s.replaceFirstMapped(
      RegExp(r'\.\d+(?=Z|[+-]|\s|$)'),
      (_) => '',
    );
    return DateTime.tryParse(noFrac);
  }

  /// Whether a synced dimension is tombstoned (`cleared_at` wins unless
  /// `updated_at` is strictly later) — mirrors Hub ParseProfileSyncDocument.
  static bool profileDimIsCleared(Map dim) {
    final clearedRaw = dim['cleared_at'];
    if (clearedRaw == null) return false;
    final updatedRaw = dim['updated_at'];
    if (updatedRaw == null) return true;
    final cleared = profileParseTime(clearedRaw);
    if (cleared == null) return false; // bad tombstone stamp → fail open (show)
    final updated = profileParseTime(updatedRaw);
    if (updated == null) return true;
    return !updated.isAfter(cleared);
  }

  /// value_updated_at mention time. Missing → null so a bare dim updated_at
  /// cannot resurrect every tombstoned value (matches Hub valueMentionTime).
  static DateTime? profileValueMentionTime(Map dim, String text) {
    final table = dim['value_updated_at'];
    if (table is! Map) return null;
    final direct = table[text];
    if (direct != null) return profileParseTime(direct);
    final lower = text.trim().toLowerCase();
    for (final key in table.keys) {
      if ('$key'.trim().toLowerCase() == lower) {
        return profileParseTime(table[key]);
      }
    }
    return null;
  }

  /// Tombstone keys are valueMatchKey results: raw text for most dims, but
  /// taboo keys are folded keywords — exact phrase match alone would keep
  /// showing / filtering with a lifted taboo.
  static bool profileDimValueTombstoned(
    Map dim,
    String text, {
    String? dimName,
  }) {
    final tombs = dim['value_cleared_at'];
    if (tombs is! Map) return false;
    final lower = text.trim().toLowerCase();
    if (lower.isEmpty) return false;
    final mentioned = profileValueMentionTime(dim, text);
    final isTaboo = dimName == 'taboos';
    for (final key in tombs.keys) {
      final k = '$key'.trim().toLowerCase();
      if (k.isEmpty) continue;
      var hit = k == lower;
      if (!hit && isTaboo && k.length >= 2 && lower.contains(k)) hit = true;
      if (!hit) continue;
      final tombAt = profileParseTime(tombs[key]);
      if (mentioned != null &&
          tombAt != null &&
          mentioned.isAfter(tombAt)) {
        continue;
      }
      return true;
    }
    return false;
  }

  /// Live display values for one dimension (skips cleared / tombstoned).
  static List<String> profileDimLiveValues(Map dim, {String? dimName}) {
    if (profileDimIsCleared(dim)) return const [];
    final out = <String>[];
    final values = dim['values'];
    // When values[] is present it is authoritative — do not fall back to a
    // stale `value` after every listed entry was tombstoned.
    final hasValuesList = values is List && values.isNotEmpty;
    if (hasValuesList) {
      for (final item in values) {
        final text = '$item'.trim();
        if (text.isEmpty ||
            profileDimValueTombstoned(dim, text, dimName: dimName)) {
          continue;
        }
        if (!out.contains(text)) out.add(text);
      }
      return out;
    }
    final single = '${dim['value'] ?? ''}'.trim();
    if (single.isNotEmpty &&
        !profileDimValueTombstoned(dim, single, dimName: dimName)) {
      out.add(single);
    }
    return out;
  }

  /// Fold a taboo phrase to the keyword chips should match — same intent as
  /// corelib/user.TabooObjectKeyword (desktop Blocked list). Without this,
  /// 「给我搞竞品分析」never contains-matches chip text 「竞品分析报告」.
  static String profileTabooKeyword(String phrase) {
    const politeness = ['帮我', '给我', '替我', '我要'];
    const pointers = ['那种', '这种', '这类', '此类'];
    const verbs = [
      '生成', '整理', '改用', '建立', '发布', '产出', '编写', '输出', '完成', '处理',
      '执行', '操作', '准备', '解决', '增加', '改进', '发送', '提交', '撰写', '汇报',
      '搞', '做', '写', '出', '改', '加', '提', '整', '弄', '用', '说', '问', '发', '建',
    ];
    const suffixes = [
      '生成', '写', '做', '搞', '弄', '发', '出', '建', '提', '整', '加', '改', '用',
      '说', '问',
    ];
    const trailers = [
      '了', '过', '着', '个', '份', '次', '篇', '套', '点', '些', '本', '张', '条',
      '台', '件', '项', '种', '批', '轮', '遍',
    ];
    const scopes = [
      '从今以后', '今后以后', '以后', '今后', '永远', '再也', '真的', '千万', '绝对',
      '务必', '每次都', '每次', 'every time',
    ];
    const pronouns = ['我们', '我'];
    final original = phrase.trim();
    if (original.isEmpty) return '';

    String? trimPrefix(String s, String p) {
      if (!s.startsWith(p)) return null;
      final next = s.substring(p.length).trimLeft();
      return next.isEmpty ? null : next;
    }

    String? trimSuffix(String s, String p) {
      if (!s.endsWith(p)) return null;
      final next = s.substring(0, s.length - p.length).trimRight();
      return next.isEmpty ? null : next;
    }

    String stripTrailer(String s) {
      final runes = s.runes.toList();
      const nums = '一二两三四五六七八九十几半';
      if (runes.length >= 3 && nums.contains(String.fromCharCode(runes[0]))) {
        for (final trailer in trailers) {
          if (trailer.runes.length == 1 &&
              String.fromCharCode(runes[1]) == trailer) {
            return String.fromCharCodes(runes.skip(2)).trimLeft();
          }
        }
      }
      for (final trailer in trailers) {
        final next = trimPrefix(s, trailer);
        if (next != null) return next;
      }
      return s;
    }

    String stripPatient(String s) {
      for (final pronoun in pronouns) {
        if (!s.startsWith(pronoun)) continue;
        for (final p in politeness) {
          if (s.startsWith(p)) return s;
        }
        var next = s.substring(pronoun.length).trimLeft();
        if (next.startsWith('的')) {
          next = next.substring(1).trimLeft();
        }
        return next;
      }
      return s;
    }

    bool endsLatin(String s) {
      final runes = s.trimRight().runes.toList();
      for (var i = runes.length - 1; i >= 0; i--) {
        final c = String.fromCharCode(runes[i]);
        if (RegExp(r'[A-Za-z0-9_]').hasMatch(c)) return true;
        if (!RegExp(r'\s').hasMatch(c)) return false;
      }
      return false;
    }

    String stripTrailing(String s) {
      for (final p in politeness) {
        final next = trimSuffix(s, p);
        if (next != null) return next;
      }
      for (final pronoun in pronouns) {
        final next = trimSuffix(s, pronoun);
        if (next != null && !RegExp(r'(自|己)$').hasMatch(next)) return next;
      }
      return s;
    }

    String stripScope(String s) {
      for (final scope in scopes) {
        final next = trimPrefix(s, scope);
        if (next != null) return next;
      }
      for (final scope in scopes) {
        final next = trimSuffix(s, scope);
        if (next != null) return next;
      }
      return s;
    }

    ({String text, int verbs}) stripPrefix(String s, int verbsUsed) {
      final scoped = stripScope(s);
      if (scoped != s) return (text: scoped, verbs: 0);
      for (final p in politeness) {
        final next = trimPrefix(s, p);
        if (next != null) return (text: next, verbs: 0);
      }
      for (final p in pointers) {
        final next = trimPrefix(s, p);
        if (next != null) return (text: next, verbs: 0);
      }
      if (verbsUsed > 0) return (text: s, verbs: 0);
      for (final verb in verbs) {
        final next = trimPrefix(s, verb);
        if (next == null) continue;
        final peeled = stripPatient(stripTrailer(next));
        if (peeled.runes.length < 2) continue;
        return (text: peeled, verbs: 1);
      }
      return (text: s, verbs: 0);
    }

    String stripSuffix(String s) {
      for (final suffix in suffixes) {
        if (s.length < suffix.length || !s.endsWith(suffix)) continue;
        final head = s.substring(0, s.length - suffix.length).trimRight();
        if (!endsLatin(head)) continue;
        final next = trimSuffix(s, suffix);
        if (next != null) return next;
      }
      return s;
    }

    var keyword = original;
    var verbsUsed = 0;
    for (var round = 0; round < 6; round++) {
      final trimmed = stripTrailing(keyword);
      final pref = stripPrefix(trimmed, verbsUsed);
      verbsUsed += pref.verbs;
      final next = stripSuffix(pref.text);
      if (next == keyword) break;
      keyword = next;
    }
    if (keyword.runes.length < 2) return original;
    return keyword;
  }

  /// Suggestion chips derived from current_goals / domain_expertise, with
  /// taboo-blocked fixed prompts removed.
  static List<String> suggestionChipsFromProfile(
    Map<String, dynamic> doc, {
    required List<String> fallback,
  }) {
    final dims = doc['dimensions'];
    if (dims is! Map) return fallback;
    final taboos = <String>{};
    final tabooDim = dims['taboos'];
    if (tabooDim is Map) {
      for (final text in profileDimLiveValues(tabooDim, dimName: 'taboos')) {
        final kw = profileTabooKeyword(text);
        final folded = (kw.isNotEmpty ? kw : text).toLowerCase();
        if (folded.isNotEmpty) taboos.add(folded);
      }
    }
    bool blocked(String text) {
      final lower = text.toLowerCase();
      for (final taboo in taboos) {
        if (taboo.isNotEmpty && lower.contains(taboo)) return true;
      }
      return false;
    }

    final out = <String>[];
    void take(String key) {
      final dim = dims[key];
      if (dim is! Map) return;
      for (final text in profileDimLiveValues(dim, dimName: key)) {
        if (text.isEmpty || blocked(text) || out.contains(text)) continue;
        out.add(text);
        if (out.length >= 3) return;
      }
    }

    take('current_goals');
    if (out.length < 3) take('domain_expertise');
    if (out.isEmpty) {
      return [for (final item in fallback) if (!blocked(item)) item];
    }
    return out.take(3).toList(growable: false);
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

/// Bumped when the Hub desktop-user profile is cleared (or otherwise
/// invalidated) so empty-state suggestion chips reload instead of keeping
/// goals that no longer exist.
final profileHintsEpochProvider = StateProvider<int>((ref) => 0);

/// The turn source the assistant screen uses.
///
/// Kept apart from [assistantApiProvider] so a test can drive a turn
/// without a Hub, and so the screen only depends on the three calls a turn
/// actually needs.
final assistantTurnProvider = Provider<AssistantTurnSource?>((ref) {
  return ref.watch(assistantApiProvider);
});
