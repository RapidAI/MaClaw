import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import '../../core/api_client.dart';
import '../bots/bots_controller.dart' show failureMessage;
import 'remote_attachments.dart';
import 'remote_models.dart';
import 'viewer_reducer.dart';

/// Matches the Hub's upload cap (`corelib/desktop.UploadMax`); a larger
/// pick is rejected on the phone before any byte is sent.
const int remoteAttachmentMaxBytes = 200 << 20;

/// One account-level SSE. [events] starts after the response headers arrive.
class AccountEventStream {
  AccountEventStream({required this.events, required this.close});

  final Stream<Map<String, dynamic>> events;
  final Future<void> Function() close;
}

/// One display monitor reported by the controlled host.
class RemoteMonitorInfo {
  const RemoteMonitorInfo({
    required this.id,
    required this.name,
    required this.width,
    required this.height,
    required this.primary,
  });

  final String id;
  final String name;
  final int width;
  final int height;
  final bool primary;

  bool get isPortrait => height > width;

  factory RemoteMonitorInfo.fromJson(Map<dynamic, dynamic> j) {
    return RemoteMonitorInfo(
      id: (j['id'] ?? '').toString(),
      name: (j['name'] ?? '').toString(),
      width: (j['width'] is num) ? (j['width'] as num).toInt() : 0,
      height: (j['height'] is num) ? (j['height'] as num).toInt() : 0,
      primary: j['primary'] == true,
    );
  }
}

/// Thin client over `/api/remote-control/*` — the same surface the desktop
/// GUI drives through `App.RemoteControlOp` → `remote_control.exec`. Every op
/// goes through `POST /grants/{id}/op`; the Hub relays it to the controlled
/// machine and answers `{result: ...}`.
class RemoteControlApi {
  RemoteControlApi(this._client);

  final ApiClient _client;

  Future<RemoteControlState> state() async {
    final data = await _client.guard(
      () => _client.dio.get<Map<String, dynamic>>(
        '/api/remote-control/state',
        options: _client.opts(),
      ),
    );
    return RemoteControlState.fromJson(data);
  }

  Future<void> _grantAction(
    String grantId,
    String action, {
    String bindMachineId = '',
  }) async {
    await _client.guard(
      () => _client.dio.post<Map<String, dynamic>>(
        '/api/remote-control/grants/$grantId/$action',
        queryParameters: {
          if (bindMachineId.isNotEmpty) 'machine_id': bindMachineId,
        },
        options: _client.opts(),
      ),
    );
  }

  /// Accepting an incoming invite binds one of my desktops as the controlled
  /// target — a phone has no machine of its own, so [bindMachineId] names
  /// which registered desktop answers.
  Future<void> acceptGrant(String grantId, {String bindMachineId = ''}) =>
      _grantAction(grantId, 'accept', bindMachineId: bindMachineId);
  Future<void> rejectGrant(String grantId) => _grantAction(grantId, 'reject');
  Future<void> ignoreGrant(String grantId) => _grantAction(grantId, 'ignore');
  Future<void> revokeGrant(String grantId) => _grantAction(grantId, 'revoke');

  /// Invite an account to let one of my machines be controlled, or let me
  /// control — the Hub decides direction by which machine holds the grant.
  /// `permission` is `view` or `operate`.
  Future<void> invite(String account, String permission) async {
    await _client.guard(
      () => _client.dio.post<Map<String, dynamic>>(
        '/api/remote-control/invites',
        data: {'account': account.trim(), 'permission': permission},
        options: _client.opts(),
      ),
    );
  }

  /// Pair two machines of my own account (`same_account` grant — no approval
  /// round-trip on the other side). Returns the created/updated grant when the
  /// Hub includes it in the response.
  Future<RcGrant?> sameAccount(String targetMachineId, String permission) async {
    final data = await _client.guard(
      () => _client.dio.post<Map<String, dynamic>>(
        '/api/remote-control/same-account',
        data: {'target_machine_id': targetMachineId, 'permission': permission},
        options: _client.opts(),
      ),
    );
    final raw = data['grant'] is Map ? data['grant'] as Map : data;
    if (raw['id'] != null && raw['id'].toString().trim().isNotEmpty) {
      return RcGrant.fromJson(raw);
    }
    return null;
  }

  /// Fetch a live desktop frame (or normalized 1:1 ROI crop when zoomed) via Hub relay.
  Future<({
    Uint8List bytes,
    int width,
    int height,
    int srcWidth,
    int srcHeight,
    String mime,
    String displayId,
    List<RemoteMonitorInfo> monitors,
    double cropX,
    double cropY,
    double cropW,
    double cropH,
  })> desktopFrame(
    String grantId, {
    int maxWidth = 1920,
    int quality = 88,
    String format = '',
    String displayId = '',
    double? cropX,
    double? cropY,
    double? cropW,
    double? cropH,
  }) async {
    final body = <String, dynamic>{
      'max_width': maxWidth,
      'quality': quality,
      if (format.isNotEmpty) 'format': format,
      if (displayId.isNotEmpty) 'display_id': displayId,
      if (cropX != null && cropY != null && cropW != null && cropH != null) ...{
        'crop_x': cropX,
        'crop_y': cropY,
        'crop_w': cropW,
        'crop_h': cropH,
      },
    };
    final result = await _op(grantId, 'desktop_frame', body);
    final b64 = (result['jpeg_b64'] ?? result['png_b64'] ?? '').toString();
    if (b64.isEmpty) {
      throw StateError('对端未返回桌面画面');
    }
    final bytes = base64Decode(b64);
    final width = (result['width'] is num) ? (result['width'] as num).toInt() : 0;
    final height =
        (result['height'] is num) ? (result['height'] as num).toInt() : 0;
    final srcWidth =
        (result['src_width'] is num) ? (result['src_width'] as num).toInt() : width;
    final srcHeight =
        (result['src_height'] is num) ? (result['src_height'] as num).toInt() : height;
    final mime = (result['mime'] ?? 'image/jpeg').toString();
    final resDisplayId = (result['display_id'] ?? '').toString();
    final rawMonitors = result['monitors'];
    final monitors = <RemoteMonitorInfo>[
      if (rawMonitors is List)
        for (final item in rawMonitors)
          if (item is Map) RemoteMonitorInfo.fromJson(item),
    ];
    final resCropX =
        (result['crop_x'] is num) ? (result['crop_x'] as num).toDouble() : 0.0;
    final resCropY =
        (result['crop_y'] is num) ? (result['crop_y'] as num).toDouble() : 0.0;
    final resCropW =
        (result['crop_w'] is num) ? (result['crop_w'] as num).toDouble() : 0.0;
    final resCropH =
        (result['crop_h'] is num) ? (result['crop_h'] as num).toDouble() : 0.0;
    return (
      bytes: bytes,
      width: width,
      height: height,
      srcWidth: srcWidth,
      srcHeight: srcHeight,
      mime: mime,
      displayId: resDisplayId,
      monitors: monitors,
      cropX: resCropX,
      cropY: resCropY,
      cropW: resCropW,
      cropH: resCropH,
    );
  }

  /// Send a normalized mouse/keyboard/text input event to the controlled machine.
  Future<void> desktopInput(
    String grantId,
    Map<String, dynamic> event,
  ) async {
    await _op(grantId, 'desktop_input', event);
  }

  Future<Map<String, dynamic>> _op(
    String grantId,
    String op, [
    Map<String, dynamic> body = const {},
  ]) async {
    final data = await _client.guard(
      () => _client.dio.post<Map<String, dynamic>>(
        '/api/remote-control/grants/$grantId/op',
        data: {'op': op, 'body': body},
        options: _client.opts(),
      ),
    );
    final result = data['result'];
    return result is Map ? Map<String, dynamic>.from(result) : const {};
  }

  // -- view-tier ops -------------------------------------------------------

  Future<List<RemoteTask>> listTasks(String grantId) async {
    final result = await _op(grantId, 'list_tasks');
    return [
      for (final item
          in result['tasks'] is List ? result['tasks'] as List : const [])
        if (item is Map) RemoteTask.fromJson(item),
    ];
  }

  Future<RemoteTaskDetail> getTask(
    String grantId,
    String projectPath, {
    int historyLimit = 0,
  }) async {
    final result = await _op(grantId, 'get_task', {
      'project_path': projectPath,
      if (historyLimit != 0) 'history_limit': historyLimit,
    });
    return RemoteTaskDetail.fromJson(result);
  }

  /// Reads one produced file off the controlled desktop. The Hub allows only
  /// paths the task transcript recorded as delivered attachments.
  Future<RemoteFile> fetchFile(
    String grantId,
    String projectPath,
    String path,
  ) async {
    final result = await _op(grantId, 'fetch_file', {
      'project_path': projectPath,
      'path': path,
    });
    return RemoteFile.fromJson(result);
  }

  // -- operate-tier ops -----------------------------------------------------

  Future<RemoteTask> createTask(
    String grantId, {
    required String name,
    String mode = '',
    String workDir = '',
  }) async {
    final result = await _op(grantId, 'create_task', {
      'name': name.trim(),
      if (mode.isNotEmpty) 'mode': mode,
      if (workDir.trim().isNotEmpty) 'work_dir': workDir.trim(),
    });
    final task = result['task'];
    return task is Map
        ? RemoteTask.fromJson(task)
        : RemoteTask(id: '', name: name.trim());
  }

  Future<void> sendMessage(
    String grantId,
    String projectPath,
    String text,
  ) async {
    await _op(grantId, 'send_message', {
      'project_path': projectPath,
      'text': text,
    });
  }

  Future<void> stopTask(String grantId, String projectPath) async {
    await _op(grantId, 'stop_task', {'project_path': projectPath});
  }

  Future<String> renameTask(
    String grantId,
    String projectPath,
    String name,
  ) async {
    final result = await _op(grantId, 'rename_task', {
      'project_path': projectPath,
      'name': name,
    });
    return result['name'] is String ? result['name'] as String : name;
  }

  Future<void> pinTask(String grantId, String projectPath, bool pinned) async {
    await _op(grantId, 'pin_task', {
      'project_path': projectPath,
      'pinned': pinned,
    });
  }

  /// Stages one attachment into the controlled task's `attachments/` folder:
  /// `POST /api/remote-control/grants/{id}/attach` with one raw chunk body.
  ///
  /// The phone cannot write to that machine's disk and the op channel carries
  /// JSON only, so this route takes the bytes. The Hub asks the controlled
  /// desktop to resolve [projectPath] to the task directory inside its bot's
  /// computer (op `attach_begin`), then places
  /// `attachments/<upload id>-<name>` there. The last answer carries that
  /// path, which the next message quotes so the task agent reads the file by
  /// absolute path.
  ///
  /// [target] is what `get_task` answered: an empty `taskDir`, or a task that
  /// no bot computer owns, is refused before a byte is sent.
  Future<RemoteStagedFile> uploadAttachment(
    String grantId,
    String projectPath,
    RemoteAttachmentTarget target,
    RemoteOutgoingFile file, {
    void Function(int sent, int total)? onProgress,
  }) async {
    if (!target.canAttach) {
      return const RemoteStagedFile(error: 'no-desktop');
    }
    if (file.size <= 0 || file.size > remoteAttachmentMaxBytes) {
      return const RemoteStagedFile(error: 'too-large');
    }
    final uploadId = remoteAttachmentUploadId(
      DateTime.now().microsecondsSinceEpoch,
      file.name,
    );
    const chunkSize = 2 << 20;
    var offset = 0;
    String path = '';
    RandomAccessFile? raf;
    try {
      if (file.disk != null) {
        raf = await file.disk!.open();
      }
      while (offset < file.size) {
        final List<int> chunk;
        if (raf != null) {
          await raf.setPosition(offset);
          chunk = await raf.read(chunkSize);
        } else {
          final source = file.bytes ?? Uint8List(0);
          chunk = source.sublist(
            offset,
            (offset + chunkSize).clamp(0, source.length),
          );
        }
        if (chunk.isEmpty) break;
        final answer = await _client.guard(
          () => _client.dio.post<Map<String, dynamic>>(
            '/api/remote-control/grants/${Uri.encodeComponent(grantId)}/attach',
            data: chunk,
            queryParameters: {
              'task_path': projectPath,
              'upload_id': uploadId,
              'name': file.name,
              'offset': '$offset',
              'total': '${file.size}',
            },
            options: _client.opts(
              receiveTimeout: const Duration(minutes: 5),
              sendTimeout: const Duration(minutes: 5),
            ),
          ),
        );
        offset += chunk.length;
        final returned = answer['path'];
        if (returned is String && returned.trim().isNotEmpty) {
          path = returned.trim();
        }
        onProgress?.call(offset, file.size);
      }
    } on Object catch (error) {
      return RemoteStagedFile(error: failureMessage(error));
    } finally {
      try {
        await raf?.close();
      } on Object {
        // The descriptor is already gone.
      }
    }
    if (path.isEmpty) return const RemoteStagedFile(error: 'no-path');
    return RemoteStagedFile(path: path, name: file.name);
  }

  /// One browse page of the controlled machine's directories for the
  /// new-task work-dir picker. An empty [path] opens its default dir.
  Future<RemoteDirList> listDirs(String grantId, String path) async {
    final result = await _op(grantId, 'list_dirs', {'path': path});
    final list = result.isEmpty ? const <String, dynamic>{} : result;
    return RemoteDirList.fromJson(list);
  }

  /// Negotiates the viewer contract. The phone always asks for proto 2.
  Future<Map<String, dynamic>> watchTask(String grantId, String projectPath) {
    return _op(grantId, 'watch_task', watchTaskBody(projectPath));
  }

  /// GET the account SSE. Completes when the response headers say
  /// `text/event-stream`, before the first `data:` line.
  Future<AccountEventStream> openAccountStream(
    String grantId,
    String projectPath, {
    int afterCursor = 0,
  }) async {
    final client = HttpClient();
    client.connectionTimeout = const Duration(seconds: 10);
    try {
      final path =
          '/api/remote-control/grants/${Uri.encodeComponent(grantId)}/stream';
      final uri = Uri.parse(_client.absoluteUrl(path)).replace(
        queryParameters: {
          'project_path': projectPath,
          if (afterCursor > 0) 'after_cursor': '$afterCursor',
        },
      );
      final request = await client.getUrl(uri);
      final token = _client.account.token;
      if (token.isNotEmpty) {
        request.headers.set(HttpHeaders.authorizationHeader, 'Bearer $token');
      }
      request.headers.set(HttpHeaders.acceptHeader, 'text/event-stream');
      final response = await request.close();
      final contentType = response.headers.contentType?.mimeType ?? '';
      if (response.statusCode != 200 ||
          !contentType.contains('text/event-stream')) {
        await response.drain<void>();
        client.close(force: true);
        throw StateError('sse-unavailable');
      }
      final controller = StreamController<Map<String, dynamic>>();
      var pending = '';
      void dispatch() {
        final raw = pending;
        pending = '';
        if (raw.isEmpty || controller.isClosed) return;
        try {
          final decoded = jsonDecode(raw);
          if (decoded is Map) {
            controller.add(Map<String, dynamic>.from(decoded));
          }
        } catch (error) {
          if (!controller.isClosed) controller.addError(error);
        }
      }

      final sub = response
          .transform(utf8.decoder)
          .transform(const LineSplitter())
          .listen(
            (line) {
              if (line.isEmpty) {
                dispatch();
                return;
              }
              if (line.startsWith(':')) return;
              if (!line.startsWith('data:')) return;
              var data = line.substring(5);
              if (data.startsWith(' ')) data = data.substring(1);
              pending = pending.isEmpty ? data : '$pending\n$data';
            },
            onError: controller.addError,
            onDone: () {
              dispatch();
              if (!controller.isClosed) controller.close();
            },
            cancelOnError: true,
          );
      var closed = false;
      Future<void> close() async {
        if (closed) return;
        closed = true;
        await sub.cancel();
        client.close(force: true);
        if (!controller.isClosed) await controller.close();
      }

      return AccountEventStream(events: controller.stream, close: close);
    } catch (error) {
      client.close(force: true);
      if (error is StateError) rethrow;
      throw StateError('sse-unavailable');
    }
  }
}
