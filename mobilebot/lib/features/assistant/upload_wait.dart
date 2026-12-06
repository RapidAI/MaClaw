import 'dart:async';

import '../../core/mobile_realtime.dart';
import 'assistant_api.dart';

/// How long one wait for a push lasts.
///
/// The same pace as the old poll: the push is the fast path, the poll is
/// the net, and the person waits no longer than before.
const uploadEventWait = Duration(milliseconds: 1200);

/// Waits until the Hub has parsed an uploaded document.
///
/// The Hub pushes the parsed draft over the realtime channel, so the
/// phone usually learns about it right away. The poll stays the net for a
/// channel that is not up: it asks the status endpoint, and the answer
/// has the same shape the push carries.
Future<DocUpload> waitForDocumentUpload(
  DocUpload task, {
  required Future<DocUpload> Function(String taskId) poll,
  required MobileRealtimeClient? realtime,
  Duration wait = uploadEventWait,
  Duration timeout = const Duration(minutes: 3),
}) async {
  realtime?.start();
  final deadline = DateTime.now().add(timeout);
  var current = task;
  while (current.taskId.isNotEmpty &&
      !current.isReady &&
      !current.isFailed &&
      DateTime.now().isBefore(deadline)) {
    final event = await _nextUploadEvent(
      realtime,
      taskId: current.taskId,
      wait: wait,
    );
    if (event != null) {
      current = DocUpload.fromJson(event);
      continue;
    }
    current = await poll(current.taskId);
  }
  return current;
}

/// The next push about this upload, or null when none comes in time.
///
/// A push that arrived before this wait started still counts: the Hub
/// does not repeat it.
Future<Map<String, dynamic>?> _nextUploadEvent(
  MobileRealtimeClient? realtime, {
  required String taskId,
  required Duration wait,
}) async {
  if (realtime == null) return null;
  final completer = Completer<Map<String, dynamic>?>();
  final subscription = realtime.events.listen((event) {
    if (event.type != 'document_task' || event.taskId != taskId) return;
    if (!completer.isCompleted) completer.complete(event.task);
  });
  final pending = realtime.takePending('document_task', taskId);
  if (pending != null && !completer.isCompleted) {
    completer.complete(pending.task);
  }
  final timer = Timer(wait, () {
    if (!completer.isCompleted) completer.complete(null);
  });
  final result = await completer.future;
  await subscription.cancel();
  timer.cancel();
  return result;
}
