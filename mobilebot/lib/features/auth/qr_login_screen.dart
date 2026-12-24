import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:mobile_scanner/mobile_scanner.dart';

import '../../core/hub_config.dart';
import '../../core/locale.dart';
import '../../core/providers.dart';
import '../../core/theme.dart';
import 'desktop_auth_qr.dart';

/// What a scanned QR is for.
enum QrScanMode {
  /// Redeem the desktop GUI's "移动认证二维码" and sign this phone in.
  desktopLogin,
  /// Authorize a third-party client (e.g. RapidEditor AI) to use the
  /// signed-in maclaw account's official service.
  thirdPartyAuthorize,
}

/// Scan-or-paste entry. In [QrScanMode.desktopLogin] it redeems the desktop
/// GUI's "移动认证二维码" and signs this phone in. In
/// [QrScanMode.thirdPartyAuthorize] it grants a third-party client access to
/// the already-signed-in account's official service (no account switch).
class QrLoginScreen extends ConsumerStatefulWidget {
  /// Test hook: replaces the camera preview.
  final Widget? scanner;

  /// Test hook: builds a custom scanner surface and gets the submit callback.
  final Widget Function(ValueChanged<String> onPayload)? scannerBuilder;

  final QrScanMode mode;

  const QrLoginScreen({
    super.key,
    this.scanner,
    this.scannerBuilder,
    this.mode = QrScanMode.desktopLogin,
  });

  @override
  ConsumerState<QrLoginScreen> createState() => _QrLoginScreenState();
}

class _QrLoginScreenState extends ConsumerState<QrLoginScreen> {
  final _manualCtrl = TextEditingController();
  var _submitting = false;
  String? _message;
  var _messageIsSuccess = false;

  @override
  void dispose() {
    _manualCtrl.dispose();
    super.dispose();
  }

  Future<void> _submit(String payload) async {
    final text = payload.trim();
    if (text.isEmpty || _submitting) return;
    setState(() {
      _submitting = true;
      _message = null;
      _messageIsSuccess = false;
    });
    try {
      if (widget.mode == QrScanMode.thirdPartyAuthorize) {
        await _submitAuthorization(text);
      } else {
        await _submitLogin(text);
      }
    } on Object catch (error) {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _message = _errorText(error);
      });
    }
  }

  Future<void> _submitLogin(String text) async {
    late final DesktopAuthQrPayload parsed;
    try {
      parsed = parseDesktopAuthQrPayload(text);
    } on FormatException catch (error) {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _message = error.message;
      });
      return;
    }
    final clientId = await ref.read(clientIdProvider.future);
    if (!mounted) return;
    final language = Localizations.localeOf(context).languageCode;
    final result = await ref.read(authApiProvider).redeemDesktopQr(
          payload: parsed,
          machineName: 'MaclawGo',
          clientId: clientId,
          language: language,
        );
    if (!mounted) return;
    if (!result.confirmed) {
      setState(() {
        _submitting = false;
        _message = result.message.isNotEmpty
            ? result.message
            : context.S.pendingApproval;
      });
      return;
    }
    await ref.read(sessionProvider.notifier).addAccount(result.account!);
    if (!mounted) return;
    // The router's session redirect also fires; going home directly keeps
    // the scan page from flashing during the handoff.
    context.go('/');
  }

  Future<void> _submitAuthorization(String text) async {
    final active = ref.read(sessionProvider).active;
    if (active == null || active.token.isEmpty) {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _message = '请先登录 MaClaw 账号，再授权设备';
      });
      return;
    }
    late final ThirdPartyAuthQrPayload parsed;
    try {
      parsed = parseThirdPartyAuthQrPayload(text);
    } on FormatException catch (error) {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _message = error.message;
      });
      return;
    }
    final api = ref.read(authApiProvider);
    if (parsed.isRelay) {
      // HubCenter-relay QR (no hub_url): authorize on THIS account's own Hub,
      // then hand the minted credential back to the center for the waiting
      // desktop client. The user never needs to know which Hub they are on.
      final hubSession = await api.createThirdPartyHubSession(
        hubUrl: active.hubUrl,
      );
      await api.authorizeThirdParty(
        payload: hubSession.payload,
        accountHubUrl: active.hubUrl,
        accessToken: active.token,
      );
      // The Hub mints the token during authorize; a short retry absorbs any
      // read-after-write gap.
      ({String accessToken, String email})? credential;
      var fetched = false;
      Object? lastError;
      for (var attempt = 0; attempt < 3 && !fetched; attempt++) {
        try {
          credential = await api.fetchThirdPartyToken(
            hubUrl: active.hubUrl,
            sessionId: hubSession.payload.sessionId,
            pollToken: hubSession.pollToken,
          );
          fetched = true;
        } on Object catch (error) {
          lastError = error;
        }
      }
      if (credential == null) {
        throw lastError ??
            const HubApiException('TOKEN_NOT_READY', '授权凭证未就绪，请重试');
      }
      await api.deliverThirdPartyToken(
        centerUrl: parsed.centerUrl,
        sessionId: parsed.sessionId,
        hubUrl: active.hubUrl,
        accessToken: credential.accessToken,
        email: credential.email,
      );
      if (!mounted) return;
      final name = hubSession.payload.clientName.isNotEmpty
          ? hubSession.payload.clientName
          : (parsed.clientName.isNotEmpty ? parsed.clientName : '第三方设备');
      setState(() {
        _submitting = false;
        _messageIsSuccess = true;
        _message = '已授权 $name 使用你的 MaClaw 官方服务，可以回到电脑端继续。';
      });
      return;
    }
    final clientName = await api.authorizeThirdParty(
          payload: parsed,
          accountHubUrl: active.hubUrl,
          accessToken: active.token,
        );
    if (!mounted) return;
    final name = clientName.isNotEmpty ? clientName : '第三方设备';
    setState(() {
      _submitting = false;
      _messageIsSuccess = true;
      _message = '已授权 $name 使用你的 MaClaw 官方服务，可以回到电脑端继续。';
    });
  }

  bool get _isAuthorize => widget.mode == QrScanMode.thirdPartyAuthorize;

  String _errorText(Object error) {
    final text = error.toString();
    final S = context.S;
    if (_isAuthorize) {
      if (text.contains('INVALID_QR') || text.contains('QR_EXPIRED') ||
          text.contains('INVALID_DESKTOP_QR')) {
        return '授权二维码无效或已过期，请让电脑端重新生成';
      }
      if (text.contains('UNAUTHORIZED')) {
        return '登录状态已失效，请重新登录后再授权';
      }
      if (text.contains('CLIENT_MISMATCH')) {
        return '此二维码属于另一个客户端，无法授权';
      }
    }
    if (text.contains('INVALID_DESKTOP_QR')) {
      return S.qrInvalid;
    }
    if (text.contains('QR_OWNER_UNAVAILABLE')) {
      return S.qrOwnerUnavailable;
    }
    if (text.contains('PHONE_IDENTITY_REQUIRED')) {
      return S.qrPhoneRequired;
    }
    // An older Hub has no redeem route at all.
    if (text.contains('HTTP_404') || text.contains('NOT_FOUND')) {
      return S.qrHubTooOld;
    }
    return text.isNotEmpty ? text : S.opFailedRetry;
  }

  void _handleDetect(BarcodeCapture capture) {
    for (final barcode in capture.barcodes) {
      final value = barcode.rawValue?.trim() ?? '';
      if (value.isEmpty) continue;
      HapticFeedback.mediumImpact();
      _submit(value);
      return;
    }
  }

  Future<void> _pasteFromClipboard() async {
    HapticFeedback.selectionClick();
    final data = await Clipboard.getData(Clipboard.kTextPlain);
    final text = data?.text?.trim() ?? '';
    if (!mounted || text.isEmpty) return;
    _manualCtrl.text = text;
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    return Scaffold(
      appBar: AppBar(
        title: Text(
          _isAuthorize ? '授权设备' : context.S.scanToSignIn,
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
        ),
      ),
      body: SafeArea(
        child: ListView(
          keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
          padding: const EdgeInsets.fromLTRB(
            AppSpacing.xl,
            AppSpacing.lg,
            AppSpacing.xl,
            AppSpacing.xxl + AppSpacing.xs,
          ),
          children: [
            Text(
              _isAuthorize ? '扫描电脑端的授权二维码' : context.S.qrScanTitle,
              style: theme.textTheme.titleLarge,
            ),
            const SizedBox(height: AppSpacing.sm),
            Text(
              _isAuthorize
                  ? '确认后，该设备将可以使用你账号下的 MaClaw 官方服务。'
                  : context.S.qrScanHint,
              style: theme.textTheme.bodyMedium?.copyWith(
                color: scheme.onSurfaceVariant,
              ),
            ),
            const SizedBox(height: AppSpacing.lg),
            AspectRatio(
              aspectRatio: 1,
              child: ClipRRect(
                borderRadius: BorderRadius.circular(AppRadius.lg),
                child: DecoratedBox(
                  decoration: BoxDecoration(
                    color: scheme.surfaceContainerLow,
                    border: Border.all(color: scheme.outlineVariant),
                    borderRadius: BorderRadius.circular(AppRadius.lg),
                  ),
                  child:
                      widget.scannerBuilder?.call(_submit) ??
                      widget.scanner ??
                      MobileScanner(
                        onDetect: _submitting ? (_) {} : _handleDetect,
                      ),
                ),
              ),
            ),
            const SizedBox(height: AppSpacing.lg),
            TextField(
              controller: _manualCtrl,
              minLines: 2,
              maxLines: 4,
              decoration: InputDecoration(
                labelText: context.S.qrPasteLabel,
                prefixIcon: const Icon(Icons.qr_code_2_outlined),
                suffixIcon: IconButton(
                  tooltip: '粘贴',
                  icon: const Icon(Icons.content_paste_rounded, size: 19),
                  onPressed: _submitting ? null : _pasteFromClipboard,
                ),
              ),
            ),
            const SizedBox(height: AppSpacing.md),
            FilledButton.icon(
              onPressed: _submitting
                  ? null
                  : () {
                      HapticFeedback.lightImpact();
                      _submit(_manualCtrl.text);
                    },
              icon: _submitting
                  ? const SizedBox.square(
                      dimension: 18,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : const Icon(Icons.login),
              label: Text(
                _submitting
                    ? context.S.signingIn
                    : (_isAuthorize ? '确认授权' : context.S.confirmSignIn),
              ),
            ),
            if (_message != null) ...[
              const SizedBox(height: AppSpacing.md),
              Text(
                _message!,
                style: theme.textTheme.bodyMedium?.copyWith(
                  color: _messageIsSuccess ? scheme.primary : scheme.error,
                ),
              ),
            ],
          ],
        ),
      ),
    );
  }
}
