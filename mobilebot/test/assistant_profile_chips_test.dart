import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/features/assistant/assistant_api.dart';

void main() {
  const fallback = <String>['今天天气怎么样', '帮我写周报', '查一下任务进度'];

  test('uses current_goals then domain_expertise, capped at 3', () {
    final chips = AssistantApi.suggestionChipsFromProfile({
      'dimensions': {
        'current_goals': {
          'values': ['推进画像', '整理周报', '部署服务', '多余的'],
        },
        'domain_expertise': {
          'values': ['Go', 'Flutter'],
        },
      },
    }, fallback: fallback);
    expect(chips, ['推进画像', '整理周报', '部署服务']);
  });

  test('fills from domain_expertise when goals are short', () {
    final chips = AssistantApi.suggestionChipsFromProfile({
      'dimensions': {
        'current_goals': {'value': '推进画像'},
        'domain_expertise': {
          'values': ['Go', 'Flutter'],
        },
      },
    }, fallback: fallback);
    expect(chips, ['推进画像', 'Go', 'Flutter']);
  });

  test('drops taboo-blocked chips and filters fallback', () {
    final chips = AssistantApi.suggestionChipsFromProfile({
      'dimensions': {
        'current_goals': {
          'values': ['竞品分析', '推进画像'],
        },
        'taboos': {
          'values': ['竞品'],
        },
      },
    }, fallback: fallback);
    expect(chips, ['推进画像']);
  });

  test('falls back when profile has no usable goals', () {
    final chips = AssistantApi.suggestionChipsFromProfile({
      'dimensions': {
        'taboos': {'value': '周报'},
      },
    }, fallback: fallback);
    expect(chips, ['今天天气怎么样', '查一下任务进度']);
  });

  test('empty / malformed doc returns fallback', () {
    expect(
      AssistantApi.suggestionChipsFromProfile(const {}, fallback: fallback),
      fallback,
    );
    expect(
      AssistantApi.suggestionChipsFromProfile({
        'dimensions': 'nope',
      }, fallback: fallback),
      fallback,
    );
  });

  test('skips cleared_at goals and tombstoned taboo values', () {
    final chips = AssistantApi.suggestionChipsFromProfile({
      'dimensions': {
        'current_goals': {
          'values': ['已删目标', '推进画像'],
          'value_cleared_at': {'已删目标': '2026-12-13T12:00:00Z'},
        },
        'taboos': {
          'values': ['竞品', '周报'],
          'cleared_at': '2026-12-13T12:00:00Z',
          'updated_at': '2026-12-13T11:00:00Z',
        },
      },
    }, fallback: fallback);
    // Cleared taboo must not filter; tombstoned goal must not appear.
    expect(chips, ['推进画像']);
  });

  test('folds taboo phrases to keywords before blocking chips', () {
    expect(AssistantApi.profileTabooKeyword('给我搞竞品分析'), '竞品分析');
    final chips = AssistantApi.suggestionChipsFromProfile({
      'dimensions': {
        'current_goals': {
          'values': ['竞品分析报告', '推进画像'],
        },
        'taboos': {
          'values': ['给我搞竞品分析'],
        },
      },
    }, fallback: fallback);
    expect(chips, ['推进画像']);
  });
}
