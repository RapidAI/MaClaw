import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/app.dart' show HomeShellState;

/// Cloud tasks are the account-level agent list, not a machine's tasks. They
/// open from the remote page's scope switch and from Me, as a pushed screen,
/// so the bottom bar must not spend a slot on them.
void main() {
  test('bottom navigation has 5 focused tabs without cloud', () {
    expect(HomeShellState.tabs, const [
      '/',
      '/remote',
      '/ideas',
      '/goals',
      '/account',
    ]);
    expect(HomeShellState.tabs, isNot(contains('/cloud')));
  });
}
