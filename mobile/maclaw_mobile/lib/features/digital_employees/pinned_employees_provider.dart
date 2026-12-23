import 'dart:convert';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';

const _pinnedEmployeesStorageKey = 'maclaw_pinned_digital_employees_v1';

/// Persists user-pinned ("favorite") digital employee IDs, matching MacLaw GUI's
/// pinned employee quick-launch bar.
final pinnedDigitalEmployeesProvider =
    NotifierProvider<PinnedDigitalEmployeesNotifier, Set<String>>(
  PinnedDigitalEmployeesNotifier.new,
);

class PinnedDigitalEmployeesNotifier extends Notifier<Set<String>> {
  static const _storage = FlutterSecureStorage();
  bool _loaded = false;

  @override
  Set<String> build() {
    if (!_loaded) {
      _loaded = true;
      _restore();
    }
    return const <String>{};
  }

  Future<void> _restore() async {
    try {
      final raw = await _storage.read(key: _pinnedEmployeesStorageKey);
      if (raw == null || raw.trim().isEmpty) return;
      final decoded = jsonDecode(raw);
      if (decoded is List) {
        final ids = decoded
            .whereType<String>()
            .map((e) => e.trim())
            .where((e) => e.isNotEmpty)
            .toSet();
        if (ids.isNotEmpty) {
          state = ids;
        }
      }
    } on Object {
      // Safe fallback in widget tests or platforms without secure storage.
    }
  }

  Future<void> toggle(String employeeId) async {
    final id = employeeId.trim();
    if (id.isEmpty) return;
    final next = Set<String>.from(state);
    if (!next.remove(id)) {
      next.add(id);
    }
    state = next;
    try {
      await _storage.write(
        key: _pinnedEmployeesStorageKey,
        value: jsonEncode(next.toList()),
      );
    } on Object {
      // Keep in-memory state if storage is unavailable.
    }
  }
}
