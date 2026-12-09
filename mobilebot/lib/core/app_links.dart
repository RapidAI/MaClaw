/// Links that come from outside the app.
///
/// The app can be opened by a link (`maclaw://app/rooms/42`). The link
/// names a route; the screen behind that route then fetches its subject
/// by id (see `deep_link.dart`) — a link carries ids, never objects.
library;

import 'package:flutter/services.dart';

/// The scheme the app answers to.
const externalLinkScheme = 'maclaw';

/// The host every link carries. The path after it is the app's own route,
/// so a link reads like the page it opens.
const externalLinkHost = 'app';

/// The route a link that names nothing the app knows lands on.
const unsupportedLinkRoute = '/link';

// The query keys the app's own routes use. They are here because three
// callers share them: the routes, the feature models that build them, and
// the external links that point at them.
/// The instance id in a cloud-task link.
const linkInstanceKey = 'i';

/// The task id in a cloud-task link.
const linkTaskKey = 't';

/// The grant id in a remote-task link.
const linkGrantKey = 'g';

/// The task path in a remote-task link.
const linkPathKey = 'p';

/// The task name in a remote-task link.
const linkNameKey = 'n';

/// The route an external link asks for, or null when the link is not one
/// the app knows.
///
/// The link's path is the app's own path: `maclaw://app/rooms/42` opens
/// the room 42. The ids are required — a link that names no room is not a
/// link, it is a typo.
String? routeForExternalLink(Uri uri) {
  if (uri.scheme.toLowerCase() != externalLinkScheme) return null;
  // The host is a constant, and a hand-written link often leaves it out:
  // `maclaw:///rooms/42` is the same link.
  final host = uri.host.toLowerCase();
  if (host.isNotEmpty && host != externalLinkHost) return null;
  final segments = uri.pathSegments.where((s) => s.isNotEmpty).toList();
  if (segments.isEmpty) return null;
  switch (segments.first) {
    case 'rooms':
      if (segments.length != 2 || segments[1].isEmpty) return null;
      return '/rooms/${Uri.encodeComponent(segments[1])}';
    case 'cloud':
      if (segments.length != 2 || segments[1] != 'task') return null;
      final instance = uri.queryParameters[linkInstanceKey] ?? '';
      final task = uri.queryParameters[linkTaskKey] ?? '';
      if (instance.isEmpty || task.isEmpty) return null;
      return _route('/cloud/task', {linkInstanceKey: instance, linkTaskKey: task});
    case 'remote':
      if (segments.length != 2 || segments[1] != 'task') return null;
      final grant = uri.queryParameters[linkGrantKey] ?? '';
      final path = uri.queryParameters[linkPathKey] ?? '';
      if (grant.isEmpty || path.isEmpty) return null;
      final name = uri.queryParameters[linkNameKey] ?? '';
      return _route('/remote/task', {
        linkGrantKey: grant,
        linkPathKey: path,
        linkNameKey: name,
      });
    case 'assistant':
      return '/assistant';
    // Bubao's board: the read-only view of what the desktop is running.
    case 'bubao':
      return '/bubao';
    default:
      return null;
  }
}

/// A route with its query, encoded the way the router reads it back.
String _route(String path, Map<String, String> query) {
  final q = query.entries
      .map((e) => '${Uri.encodeComponent(e.key)}=${Uri.encodeComponent(e.value)}')
      .join('&');
  return q.isEmpty ? path : '$path?$q';
}

/// Where the links from outside the app come from.
///
/// The native side hands over the link the app was launched with, and
/// pushes the ones that arrive while it runs.
class ExternalLinkService {
  ExternalLinkService({MethodChannel? channel, EventChannel? events})
      : _channel = channel ?? const MethodChannel(externalLinkChannel),
        _events = events ?? const EventChannel(externalLinkEventChannel);

  /// The channel the launch link is read from.
  static const externalLinkChannel = 'maclawgo/deeplink';

  /// The channel the links that arrive later are pushed on.
  static const externalLinkEventChannel = 'maclawgo/deeplink/events';

  final MethodChannel _channel;
  final EventChannel _events;

  /// The link the app was launched with, if it was launched by one.
  Future<Uri?> initialLink() async {
    try {
      final raw = await _channel.invokeMethod<String>('getInitialLink');
      if (raw == null || raw.isEmpty) return null;
      return Uri.tryParse(raw);
    } on MissingPluginException {
      // No native side (a host test, or a platform without the channel).
      return null;
    } on PlatformException {
      return null;
    }
  }

  /// The links that arrive while the app is running.
  Stream<Uri> links() => _events.receiveBroadcastStream().map((event) {
        if (event is! String || event.isEmpty) return null;
        return Uri.tryParse(event);
      }).where((uri) => uri != null).cast<Uri>();
}
