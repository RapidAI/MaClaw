import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/features/account/profile_sheet.dart';

void main() {
  test('profileRowsFromDoc maps Chinese labels and skips empty dims', () {
    final rows = profileRowsFromDoc({
      'dimensions': {
        // Intentionally out of storage order: sorted output must still put
        // communication_style before current_goals.
        'current_goals': {
          'values': ['推进画像', '整理周报'],
        },
        'communication_style': {
          'value': '简短',
          'user_confirmed': true,
        },
        'taboos': {'value': '  '},
        'unknown_dim': {'value': '留着'},
      },
    });
    expect(rows.length, 3);
    expect(rows[0].label, '沟通方式');
    expect(rows[0].value, '简短');
    expect(rows[0].confirmed, isTrue);
    expect(rows[1].label, '当前主线与目标');
    expect(rows[1].value, '推进画像、整理周报');
    expect(rows[2].label, 'unknown dim');
    expect(rows[2].value, '留着');
  });

  test('profileRowsFromDoc soft-fails on malformed docs', () {
    expect(profileRowsFromDoc(const {}), isEmpty);
    expect(profileRowsFromDoc({'dimensions': 'nope'}), isEmpty);
  });

  test('profileRowsFromDoc skips cleared_at and value tombstones', () {
    final rows = profileRowsFromDoc({
      'dimensions': {
        'communication_style': {
          'value': '旧风格',
          'cleared_at': '2026-12-13T12:00:00Z',
          'updated_at': '2026-12-13T11:00:00Z',
        },
        'preferred_languages': {
          'values': ['Go', 'Python'],
          'value_cleared_at': {'Python': '2026-12-13T12:00:00Z'},
        },
        'current_goals': {
          'value': '推进画像',
          'cleared_at': '2026-12-13T10:00:00Z',
          'updated_at': '2026-12-13T12:00:00Z',
        },
      },
    });
    expect(rows.length, 2);
    expect(rows[0].label, '偏好语言');
    expect(rows[0].value, 'Go');
    expect(rows[1].label, '当前主线与目标');
    expect(rows[1].value, '推进画像');
  });

  test('profileRowsFromDoc accepts Go RFC3339Nano stamps and ignores stale value', () {
    final rows = profileRowsFromDoc({
      'dimensions': {
        'current_goals': {
          'values': ['已删'],
          'value': '已删、不该露馅',
          'value_cleared_at': {'已删': '2026-12-13T12:00:00.123456789Z'},
        },
        'communication_style': {
          'value': '简短',
          'cleared_at': '2026-12-13T10:00:00.123456789Z',
          'updated_at': '2026-12-13T12:00:00.987654321Z',
        },
      },
    });
    expect(rows.length, 1);
    expect(rows[0].label, '沟通方式');
    expect(rows[0].value, '简短');
  });

  test('profileRowsFromDoc matches taboo keyword tombstones and resurrection', () {
    final lifted = profileRowsFromDoc({
      'dimensions': {
        'taboos': {
          'values': ['给我搞竞品分析'],
          'value_cleared_at': {'竞品分析': '2026-12-13T12:00:00Z'},
        },
      },
    });
    expect(lifted, isEmpty);

    final resurrected = profileRowsFromDoc({
      'dimensions': {
        'taboos': {
          'values': ['Python'],
          'value_cleared_at': {'Python': '2026-12-13T10:00:00Z'},
          'value_updated_at': {'Python': '2026-12-13T12:00:00Z'},
        },
      },
    });
    expect(resurrected.length, 1);
    expect(resurrected[0].value, 'Python');
  });
}
