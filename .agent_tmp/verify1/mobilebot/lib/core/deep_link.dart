/// A screen whose subject the route could not carry.
///
/// The route hands over the object while the app is alive. After a restart —
/// or when the link comes from outside the app — only the id survives, and
/// the object has to be fetched again. Without this, a deep link degraded
/// into an error page: the app was alive when the link was made and dead
/// when it was opened.
library;

import 'package:flutter/material.dart';
import 'package:go_router/go_router.dart';

import 'hub_config.dart';
import 'locale.dart';

class DeepLinkScreen<T> extends StatefulWidget {
  const DeepLinkScreen({
    super.key,
    required this.resolve,
    required this.builder,
    required this.notFound,
    this.loading,
  });

  /// Fetches the subject. Null when it is gone.
  final Future<T?> Function() resolve;

  /// The screen itself.
  final Widget Function(BuildContext context, T subject) builder;

  /// Shown when the subject cannot be found.
  final WidgetBuilder notFound;

  /// Shown while the subject is on its way.
  final Widget? loading;

  @override
  State<DeepLinkScreen<T>> createState() => _DeepLinkScreenState<T>();
}

class _DeepLinkScreenState<T> extends State<DeepLinkScreen<T>> {
  late Future<T?> _future;

  @override
  void initState() {
    super.initState();
    _future = widget.resolve();
  }

  void _retry() {
    // A block body, not an arrow: an arrow would return the Future to
    // setState, which refuses a callback that returns one.
    setState(() {
      _future = widget.resolve();
    });
  }

  @override
  Widget build(BuildContext context) {
    return FutureBuilder<T?>(
      future: _future,
      builder: (context, snapshot) {
        if (snapshot.connectionState != ConnectionState.done) {
          return widget.loading ??
              const Scaffold(
                body: Center(child: CircularProgressIndicator()),
              );
        }
        if (snapshot.hasError) {
          return _DeepLinkFailure(error: snapshot.error!, onRetry: _retry);
        }
        final subject = snapshot.data;
        if (subject == null) return widget.notFound(context);
        return widget.builder(context, subject);
      },
    );
  }
}

/// The page a deep link lands on when the fetch itself failed.
///
/// A network failure is not a "not found": saying so would send the person
/// looking for a task that is still there. So the reason is shown and the
/// fetch can be tried again.
class _DeepLinkFailure extends StatelessWidget {
  const _DeepLinkFailure({required this.error, required this.onRetry});

  final Object error;
  final VoidCallback onRetry;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Scaffold(
      appBar: AppBar(),
      body: Center(
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                context.S.deepLinkLoadFailed(_reason(error)),
                textAlign: TextAlign.center,
                style: theme.textTheme.bodyMedium,
              ),
              const SizedBox(height: 12),
              FilledButton.tonal(
                onPressed: onRetry,
                child: Text(context.S.retry),
              ),
            ],
          ),
        ),
      ),
    );
  }

  /// The shortest true reason for the failure.
  static String _reason(Object error) {
    if (error is HubApiException) {
      final message = error.message.trim();
      if (message.isNotEmpty) return message;
      return error.code;
    }
    return error.toString();
  }
}

/// The page a link the app cannot open lands on.
///
/// The person tapped that link on purpose, so saying nothing is the one
/// answer that is always wrong: say what happened and offer the way back
/// into the app.
class UnsupportedLinkScreen extends StatelessWidget {
  const UnsupportedLinkScreen({super.key});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Scaffold(
      appBar: AppBar(),
      body: Center(
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(
                Icons.link_off,
                size: 32,
                color: theme.colorScheme.onSurfaceVariant,
              ),
              const SizedBox(height: 12),
              Text(
                context.S.deepLinkUnsupported,
                textAlign: TextAlign.center,
                style: theme.textTheme.bodyMedium,
              ),
              const SizedBox(height: 16),
              FilledButton.tonal(
                onPressed: () => context.go('/'),
                child: Text(context.S.backToHome),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
