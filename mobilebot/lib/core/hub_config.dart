/// Official MaClaw HubCenter endpoints used to discover which Hub serves an
/// account. Mirrors `mobile/maclaw_mobile/lib/core/api/official_service.dart`.
library;

import 'package:dio/dio.dart';

import 'locale.dart';

const maclawDefaultHubCenterUrl = 'https://hubs.mypapers.top';
const maclawOfficialHubCenterUrls = [
  maclawDefaultHubCenterUrl,
  'https://hubs.maclaw.top',
  'https://hubs2.maclaw.top',
];

const hubCenterConnectTimeout = Duration(seconds: 8);
const hubCenterSendTimeout = Duration(seconds: 8);
const hubCenterReceiveTimeout = Duration(seconds: 15);

const hubConnectTimeout = Duration(seconds: 15);
const hubSendTimeout = Duration(seconds: 30);
const hubReceiveTimeout = Duration(seconds: 35);

/// Bot turns can stay admitted for minutes; the message POST itself stays
/// short because `Prefer: respond-async` answers 202 quickly.
const botPollInterval = Duration(milliseconds: 1600);

/// 降频档：Hub 还在报状态（activity/status_line/process 变了）、说明这一轮
/// 还在产出时的轮询间隔。档位取舍已定（2026-12-06，见计划文档 §5.16
/// 已知边界）：8s 是上限；数值要不要调等真机轮询计数，不预先动。
const botPollIntervalSlow = Duration(milliseconds: 4000);

/// 更慢档：超长轮次还在产出时的间隔。同上：取舍已定，数值待真机校验。
const botPollIntervalSlower = Duration(milliseconds: 8000);

/// 跑不到这个时长就不降频：最常见的短问答全程 1.6s，跟手一点不变。
/// 取舍已定：约三四个快问快答的长度。
const botPollBusyAfter = Duration(seconds: 6);

/// 跑过这个时长、Hub 还在报状态，才用更慢的档。取舍已定：
/// 此时「还在动」稳定等于长任务，而不是答案正在写。
const botPollSlowerAfter = Duration(minutes: 2);

/// Matches the desktop's `BOT_PENDING_REPLY_WAIT_MS` — a turn may legally
/// run for half an hour; giving up early only hides the poll watch, the
/// journal still lands the reply either way.
const botTurnMaxWait = Duration(minutes: 31);

/// One hub a HubCenter resolve handed back.
class HubRoute {
  final String hubId;
  final String tenantId;
  final String tenantName;
  final String name;
  final String baseUrl;
  final String status;

  const HubRoute({
    this.hubId = '',
    this.tenantId = '',
    this.tenantName = '',
    this.name = '',
    this.baseUrl = '',
    this.status = '',
  });

  factory HubRoute.fromJson(Map<String, dynamic> json) => HubRoute(
    hubId: (json['hub_id'] ?? '').toString(),
    tenantId: (json['tenant_id'] ?? '').toString(),
    tenantName: (json['tenant_name'] ?? '').toString(),
    name: (json['name'] ?? '').toString(),
    baseUrl: (json['base_url'] ?? '').toString(),
    status: (json['status'] ?? '').toString(),
  );

  int get completenessScore =>
      (status == 'online' ? 8 : 0) +
      (tenantId.isNotEmpty ? 4 : 0) +
      (tenantName.isNotEmpty ? 2 : 0) +
      (name.isNotEmpty ? 1 : 0);
}

/// `POST /api/entry/resolve` response.
class EntryResolveResult {
  final String mode;
  final String message;
  final String defaultHubId;
  final List<HubRoute> hubs;

  const EntryResolveResult({
    this.mode = '',
    this.message = '',
    this.defaultHubId = '',
    this.hubs = const [],
  });

  factory EntryResolveResult.fromJson(Map<String, dynamic> json) {
    final raw = json['hubs'];
    return EntryResolveResult(
      mode: (json['mode'] ?? '').toString(),
      message: (json['message'] ?? '').toString(),
      defaultHubId: (json['default_hub_id'] ?? '').toString(),
      hubs: raw is List
          ? raw
                .whereType<Map>()
                .map((e) => HubRoute.fromJson(Map<String, dynamic>.from(e)))
                .toList(growable: false)
          : const [],
    );
  }

  /// Picks the most usable hub: prefer the server default, then online hubs,
  /// then whichever candidate carries the most routing detail.
  HubRoute? get selectedHub {
    if (hubs.isEmpty) return null;
    final usable = hubs.where((h) => h.baseUrl.isNotEmpty).toList();
    if (usable.isEmpty) return hubs.first;
    Iterable<HubRoute> pool = usable;
    final preferred = defaultHubId.trim();
    if (preferred.isNotEmpty) {
      final match = pool.where((h) => h.hubId == preferred).toList();
      if (match.isNotEmpty) pool = match;
    } else {
      final online = pool.where((h) => h.status == 'online').toList();
      if (online.isNotEmpty) pool = online;
    }
    return pool.reduce(
      (a, b) => b.completenessScore > a.completenessScore ? b : a,
    );
  }
}

String normalizeHubUrl(String raw) {
  var url = raw.trim();
  if (url.isEmpty) return url;
  if (!url.startsWith('http://') && !url.startsWith('https://')) {
    url = 'https://$url';
  }
  while (url.endsWith('/')) {
    url = url.substring(0, url.length - 1);
  }
  return url;
}

Dio hubCenterDio({String? baseUrl}) => Dio(
  BaseOptions(
    baseUrl: normalizeHubUrl(baseUrl ?? maclawDefaultHubCenterUrl),
    connectTimeout: hubCenterConnectTimeout,
    sendTimeout: hubCenterSendTimeout,
    receiveTimeout: hubCenterReceiveTimeout,
  ),
);

Dio hubDio(String hubUrl) => Dio(
  BaseOptions(
    baseUrl: normalizeHubUrl(hubUrl),
    connectTimeout: hubConnectTimeout,
    sendTimeout: hubSendTimeout,
    receiveTimeout: hubReceiveTimeout,
  ),
);

/// Error shape Hub answers with: `{"error": CODE, "message": "…"}`.
class HubApiException implements Exception {
  final String code;
  final String message;
  final int? statusCode;

  const HubApiException(this.code, this.message, {this.statusCode});

  bool get isUnauthorized =>
      statusCode == 401 ||
      statusCode == 403 ||
      code == 'UNAUTHORIZED' ||
      code == 'MACHINE_UNAUTHORIZED';

  /// Stricter than [isUnauthorized]: the Hub also answers 403 for
  /// feature-level denials (e.g. `BOT_DISABLED` when bot access is off),
  /// which must NOT bounce the session to re-login. Only a bare 401 or an
  /// explicit credential-rejection code means the token itself is dead.
  bool get isAuthRejected =>
      statusCode == 401 ||
      code == 'UNAUTHORIZED' ||
      code == 'MACHINE_UNAUTHORIZED';

  @override
  String toString() => 'HubApiException($code, $statusCode): $message';
}

HubApiException hubExceptionFrom(Object error) {
  if (error is HubApiException) return error;
  if (error is DioException) {
    final data = error.response?.data;
    var code = '';
    var message = '';
    if (data is Map) {
      final rawError = data['error'];
      // Most Hub errors are {"error":"CODE"}; gateways/proxies may nest a
      // structured {"error":{...}} object instead — unwrap it rather than
      // throwing a TypeError that hides the real failure.
      if (rawError is Map) {
        code = (rawError['code'] ?? rawError['name'] ?? rawError['error'] ?? '')
            .toString()
            .trim();
        message = (rawError['message'] ?? '').toString().trim();
      } else {
        final rawCode = rawError ?? data['code'];
        if (rawCode != null) code = rawCode.toString().trim();
      }
      if (message.isEmpty) {
        message = (data['message'] ?? '').toString().trim();
      }
    }
    final status = error.response?.statusCode;
    if (message.isEmpty) {
      final s = sharedL10n;
      message = switch (error.type) {
        DioExceptionType.connectionTimeout ||
        DioExceptionType.receiveTimeout ||
        DioExceptionType.sendTimeout => s.netTimeout,
        DioExceptionType.connectionError => s.netConnectionError,
        DioExceptionType.badCertificate => s.netBadCertificate,
        _ =>
          (status != null && status >= 500)
              ? s.netServerError
              : s.netRequestFailed,
      };
    }
    return HubApiException(
      code.isNotEmpty ? code : 'HTTP_$status',
      message,
      statusCode: status,
    );
  }
  return HubApiException('UNKNOWN', error.toString());
}
