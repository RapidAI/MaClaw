import 'dart:async';
import 'dart:convert';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../../core/api_client.dart';
import '../../core/providers.dart';
import 'assistant_sse.dart';

/// One assistant session.
///
/// The Hub holds the sessions, so the phone and the desktop see the same
/// list. The main session always exists and cannot be deleted.
class AssistantSession {
  final String id;
  final String title;
  final bool isMain;
  final bool pinned;
  final int messageCount;
  final int activeTasks;
  final DateTime updatedAt;

  const AssistantSession({
    required this.id,
    required this.title,
    required this.isMain,
    required this.pinned,
    required this.messageCount,
    required this.activeTasks,
    required this.updatedAt,
  });

  factory AssistantSession.fromJson(Map<String, dynamic> json) =>
      AssistantSession(
        id: json['id'] as String? ?? '',
        title: json['title'] as String? ?? '',
        isMain: json['is_main'] == true,
        pinned: json['pinned'] == true,
        messageCount: _int(json['message_count']),
        activeTasks: _int(json['active_tasks']),
        updatedAt:
            DateTime.tryParse(json['updated_at'] as String? ?? '') ??
            DateTime.fromMillisecondsSinceEpoch(0),
      );

  Map<String, dynamic> toJson() => {
    'id': id,
    'title': title,
    'is_main': isMain,
    'pinned': pinned,
    'message_count': messageCount,
    'active_tasks': activeTasks,
    'updated_at': updatedAt.toIso8601String(),
  };
}

/// One stored turn of a session.
class SessionMessage {
  final String id;
  final String sessionId;
  final String role;
  final String text;
  final List<SearchSource> sources;

  /// The bot that answered the turn, if the question was addressed to one.
  /// The transcript keeps it, so a session opened later still says which
  /// bot ran.
  final String botId;
  final String botName;

  final DateTime createdAt;

  const SessionMessage({
    required this.id,
    required this.sessionId,
    required this.role,
    required this.text,
    required this.sources,
    required this.createdAt,
    this.botId = '',
    this.botName = '',
  });

  bool get isUser => role == 'user';

  factory SessionMessage.fromJson(Map<String, dynamic> json) =>
      SessionMessage(
        id: json['id'] as String? ?? '',
        sessionId: json['session_id'] as String? ?? '',
        role: json['role'] as String? ?? 'assistant',
        text: json['text'] as String? ?? '',
        botId: json['bot_id'] as String? ?? '',
        botName: json['bot_name'] as String? ?? '',
        sources: [
          for (final item in json['sources'] as List? ?? const [])
            if (item is Map)
              SearchSource(
                title: item['title']?.toString() ?? '',
                url: item['url']?.toString() ?? '',
                snippet: item['snippet']?.toString() ?? '',
              ),
        ],
        createdAt:
            DateTime.tryParse(json['created_at'] as String? ?? '') ??
            DateTime.fromMillisecondsSinceEpoch(0),
      );
}

/// One background task of a session.
class SessionTask {
  final String jobId;
  final String status;
  final String query;
  final DateTime createdAt;

  const SessionTask({
    required this.jobId,
    required this.status,
    required this.query,
    required this.createdAt,
  });

  bool get isActive {
    final s = status.toLowerCase();
    return s == 'queued' || s == 'running' || s == 'processing';
  }

  factory SessionTask.fromJson(Map<String, dynamic> json) => SessionTask(
    jobId: json['job_id'] as String? ?? '',
    status: json['status'] as String? ?? '',
    query: json['query'] as String? ?? '',
    createdAt:
        DateTime.tryParse(json['created_at'] as String? ?? '') ??
        DateTime.fromMillisecondsSinceEpoch(0),
  );
}

int _int(Object? value) {
  if (value is int) return value;
  if (value is num) return value.toInt();
  return int.tryParse(value?.toString() ?? '') ?? 0;
}

/// The session list the Hub returns.
///
/// [activeSessionId] is the Hub's default landing session. The Hub does
/// not track a per-client selection, so the client keeps its own.
class SessionList {
  final List<AssistantSession> sessions;
  final String activeSessionId;

  const SessionList({this.sessions = const [], this.activeSessionId = ''});
}

/// One page of stored turns.
///
/// The Hub answers with the newest [messages] (oldest first inside the
/// page) and [hasMore] says whether older turns remain behind it.
class SessionMessagePage {
  final List<SessionMessage> messages;
  final bool hasMore;

  const SessionMessagePage({this.messages = const [], this.hasMore = false});
}

/// What the assistant screen needs from the session endpoints.
///
/// An interface so a test can drive the session list without a Hub.
abstract class AssistantSessionSource {
  /// The sessions of the account.
  Future<SessionList> listSessions();

  /// A new session, named [title] or left to the Hub.
  Future<AssistantSession> createSession({String title = ''});

  /// Renames or pins one session.
  Future<AssistantSession> updateSession(
    String id, {
    String? title,
    bool? pinned,
  });

  /// Removes one session. The main session cannot be removed.
  Future<void> deleteSession(String id);

  /// The stored turns of one session.
  Future<SessionMessagePage> listMessages(
    String sessionId, {
    int limit = 50,
    DateTime? before,
  });

  /// The background tasks of one session.
  Future<List<SessionTask>> listTasks(String sessionId);
}

/// The Hub's session endpoints.
class AssistantSessionApi implements AssistantSessionSource {
  final ApiClient _client;

  AssistantSessionApi(this._client);

  @override
  Future<SessionList> listSessions() async {
    final data = await _client.guard(
      () => _client.dio.get<Map<String, dynamic>>(
        '/api/mobile/agent/sessions',
        options: _client.opts(),
      ),
    );
    return SessionList(
      sessions: [
        for (final item in data['sessions'] as List? ?? const [])
          if (item is Map)
            AssistantSession.fromJson(Map<String, dynamic>.from(item)),
      ],
      activeSessionId: data['active_session_id'] as String? ?? '',
    );
  }

  @override
  Future<AssistantSession> createSession({String title = ''}) async {
    final data = await _client.guard(
      () => _client.dio.post<Map<String, dynamic>>(
        '/api/mobile/agent/sessions',
        data: {if (title.isNotEmpty) 'title': title},
        options: _client.opts(),
      ),
    );
    return AssistantSession.fromJson(_sessionOf(data));
  }

  @override
  Future<AssistantSession> updateSession(
    String id, {
    String? title,
    bool? pinned,
  }) async {
    final data = await _client.guard(
      () => _client.dio.patch<Map<String, dynamic>>(
        '/api/mobile/agent/sessions/${Uri.encodeComponent(id)}',
        data: {
          'title': ?title,
          'pinned': ?pinned,
        },
        options: _client.opts(),
      ),
    );
    return AssistantSession.fromJson(_sessionOf(data));
  }

  @override
  Future<void> deleteSession(String id) async {
    await _client.guard(
      () => _client.dio.delete<Map<String, dynamic>>(
        '/api/mobile/agent/sessions/${Uri.encodeComponent(id)}',
        options: _client.opts(),
      ),
    );
  }

  /// The stored turns of a session, oldest first inside the page.
  ///
  /// [before] pages backwards: only turns older than that instant.
  @override
  Future<SessionMessagePage> listMessages(
    String sessionId, {
    int limit = 50,
    DateTime? before,
  }) async {
    final data = await _client.guard(
      () => _client.dio.get<Map<String, dynamic>>(
        '/api/mobile/agent/sessions/${Uri.encodeComponent(sessionId)}/messages',
        queryParameters: {
          'limit': '$limit',
          if (before != null) 'before': before.toUtc().toIso8601String(),
        },
        options: _client.opts(),
      ),
    );
    return SessionMessagePage(
      messages: [
        for (final item in data['messages'] as List? ?? const [])
          if (item is Map)
            SessionMessage.fromJson(Map<String, dynamic>.from(item)),
      ],
      hasMore: data['has_more'] == true,
    );
  }

  @override
  Future<List<SessionTask>> listTasks(String sessionId) async {
    final data = await _client.guard(
      () => _client.dio.get<Map<String, dynamic>>(
        '/api/mobile/agent/sessions/${Uri.encodeComponent(sessionId)}/tasks',
        options: _client.opts(),
      ),
    );
    return [
      for (final item in data['tasks'] as List? ?? const [])
        if (item is Map)
          SessionTask.fromJson(Map<String, dynamic>.from(item)),
    ];
  }

  static Map<String, dynamic> _sessionOf(Map<String, dynamic> data) {
    final nested = data['session'];
    if (nested is Map) return Map<String, dynamic>.from(nested);
    return data;
  }
}

final assistantSessionApiProvider = Provider<AssistantSessionApi?>((ref) {
  final client = ref.watch(apiClientProvider);
  return client == null ? null : AssistantSessionApi(client);
});

/// The session source the assistant screen uses.
///
/// Kept apart from [assistantSessionApiProvider] so a test can drive the
/// session list without a Hub.
final assistantSessionSourceProvider = Provider<AssistantSessionSource?>(
  (ref) {
    return ref.watch(assistantSessionApiProvider);
  },
);

/// The sessions of the active account.
class AssistantSessionsState {
  final List<AssistantSession> sessions;
  final String currentId;
  final bool loading;
  final String? error;

  const AssistantSessionsState({
    this.sessions = const [],
    this.currentId = 'main',
    this.loading = false,
    this.error,
  });

  AssistantSession? get current {
    for (final session in sessions) {
      if (session.id == currentId) return session;
    }
    return sessions.isEmpty ? null : sessions.first;
  }

  AssistantSessionsState copyWith({
    List<AssistantSession>? sessions,
    String? currentId,
    bool? loading,
    String? error,
    bool clearError = false,
  }) => AssistantSessionsState(
    sessions: sessions ?? this.sessions,
    currentId: currentId ?? this.currentId,
    loading: loading ?? this.loading,
    error: clearError ? null : (error ?? this.error),
  );
}

/// The session list, the current session and the offline mirror.
///
/// The mirror keeps the last known list on the device, so the drawer opens
/// with something in it even when the Hub is unreachable.
class AssistantSessionsController extends Notifier<AssistantSessionsState> {
  static const _mirrorKey = 'mobilebot.assistant.sessions';

  @override
  AssistantSessionsState build() {
    // The mirror is restored by [refresh], not here: a provider must
    // not write its own state while it is still building.
    return const AssistantSessionsState();
  }

  Future<void> refresh() async {
    final api = ref.read(assistantSessionSourceProvider);
    if (api == null) {
      // No Hub: the mirror is all there is.
      await _restoreMirror();
      return;
    }
    state = state.copyWith(loading: true, clearError: true);
    try {
      final list = await api.listSessions();
      final sessions = list.sessions;
      state = state.copyWith(
        sessions: sessions,
        loading: false,
        clearError: true,
        currentId: _pickCurrent(sessions, list.activeSessionId),
      );
      await _writeMirror(sessions);
    } on Object catch (error) {
      // The Hub is out of reach: the mirror keeps the drawer usable.
      await _restoreMirror();
      state = state.copyWith(loading: false, error: error.toString());
    }
  }

  Future<AssistantSession?> create({String title = ''}) async {
    final api = ref.read(assistantSessionSourceProvider);
    if (api == null) return null;
    try {
      final session = await api.createSession(title: title);
      await refresh();
      state = state.copyWith(currentId: session.id);
      return session;
    } on Object catch (error) {
      state = state.copyWith(error: error.toString());
      return null;
    }
  }

  /// Pins or unpins one session.
  ///
  /// The Hub keeps the pinned sessions at the top of the list, so the
  /// client only has to ask — the order comes back with the refresh.
  Future<bool> pin(String id, bool pinned) async {
    final api = ref.read(assistantSessionSourceProvider);
    if (api == null) return false;
    try {
      await api.updateSession(id, pinned: pinned);
      await refresh();
      return true;
    } on Object catch (error) {
      state = state.copyWith(error: error.toString());
      return false;
    }
  }

  Future<bool> rename(String id, String title) async {
    final api = ref.read(assistantSessionSourceProvider);
    if (api == null) return false;
    try {
      await api.updateSession(id, title: title);
      await refresh();
      return true;
    } on Object catch (error) {
      state = state.copyWith(error: error.toString());
      return false;
    }
  }

  Future<bool> remove(String id) async {
    final api = ref.read(assistantSessionSourceProvider);
    if (api == null) return false;
    try {
      await api.deleteSession(id);
      if (state.currentId == id) {
        state = state.copyWith(currentId: 'main');
      }
      await refresh();
      return true;
    } on Object catch (error) {
      state = state.copyWith(error: error.toString());
      return false;
    }
  }

  /// Switches to another session. The caller reloads the history.
  void select(String id) {
    if (id.isEmpty || id == state.currentId) return;
    state = state.copyWith(currentId: id);
  }

  /// The session the page shows: the one the person picked, else the
  /// Hub's default, else the first one in the list.
  String _pickCurrent(
    List<AssistantSession> sessions,
    String activeSessionId,
  ) {
    if (sessions.any((s) => s.id == state.currentId)) return state.currentId;
    if (activeSessionId.isNotEmpty &&
        sessions.any((s) => s.id == activeSessionId)) {
      return activeSessionId;
    }
    return sessions.isEmpty ? state.currentId : sessions.first.id;
  }

  Future<void> _writeMirror(List<AssistantSession> sessions) async {
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setString(
        _mirrorKey,
        jsonEncode([for (final s in sessions) s.toJson()]),
      );
    } on Object {
      // No local cache: the list still comes from the Hub.
    }
  }

  Future<void> _restoreMirror() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      final raw = prefs.getString(_mirrorKey);
      if (raw == null || raw.isEmpty) return;
      final decoded = jsonDecode(raw);
      if (decoded is! List) return;
      final sessions = [
        for (final item in decoded)
          if (item is Map)
            AssistantSession.fromJson(Map<String, dynamic>.from(item)),
      ];
      if (sessions.isEmpty) return;
      // The Hub already answered: the mirror is older than the live list.
      if (state.sessions.isNotEmpty) return;
      state = state.copyWith(sessions: sessions);
    } on Object {
      // A broken mirror must never break the drawer.
    }
  }
}

final assistantSessionsProvider =
    NotifierProvider<AssistantSessionsController, AssistantSessionsState>(
      AssistantSessionsController.new,
    );
