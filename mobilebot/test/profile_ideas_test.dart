import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/features/ideas/idea_generator.dart';

void main() {
  group('generateIdeasFromProfile', () {
    test('synthesizes personalized ideas from profile dimensions', () {
      final doc = <String, dynamic>{
        'dimensions': {
          'current_goals': {
            'values': ['发布 MaClaw 移动端 v2'],
          },
          'domain_expertise': {
            'values': ['AI Agent 工程', 'Flutter 移动端'],
          },
          'tool_preferences': {
            'values': ['Go', 'VS Code'],
          },
          'work_patterns': {
            'values': ['早晨集中攻坚'],
          },
          'delivery_preferences': {
            'values': ['结论先行、列表呈现'],
          },
        },
      };

      final bundle = generateIdeasFromProfile(doc, isZh: true);
      expect(bundle.hasProfile, isTrue);
      expect(bundle.activeDimensionCount, 5);

      final personalized = bundle.ideas.where((i) => i.isPersonalized).toList();
      expect(personalized.length, greaterThanOrEqualTo(4));
      expect(
        personalized.any((i) => i.title.contains('发布 MaClaw 移动端 v2')),
        isTrue,
      );
      expect(
        personalized.any((i) => i.title.contains('AI Agent 工程')),
        isTrue,
      );
      expect(
        personalized.any((i) => i.title.contains('Go、VS Code')),
        isTrue,
      );
      // Delivery preference is woven into generated prompts.
      expect(
        personalized.first.prompt,
        contains('结论先行、列表呈现'),
      );
    });

    test('filters out ideas that match user taboos', () {
      final doc = <String, dynamic>{
        'dimensions': {
          'current_goals': {
            'values': ['研究加密货币量化', '优化移动端体验'],
          },
          'taboos': {
            'values': ['不要提加密货币', '避免行程'],
          },
        },
      };

      final bundle = generateIdeasFromProfile(doc, isZh: true);
      expect(bundle.tabooCount, 2);
      expect(
        bundle.ideas.any((i) => i.title.contains('加密货币')),
        isFalse,
      );
      expect(
        bundle.ideas.any((i) => i.title.contains('行程')),
        isFalse,
      );
      expect(
        bundle.ideas.any((i) => i.title.contains('优化移动端体验')),
        isTrue,
      );
    });

    test('falls back cleanly to curated ideas when profile is empty', () {
      final bundle = generateIdeasFromProfile(const {}, isZh: true);
      expect(bundle.hasProfile, isFalse);
      expect(bundle.activeDimensionCount, 0);
      expect(bundle.ideas.length, greaterThanOrEqualTo(4));
      expect(bundle.ideas.every((i) => !i.isPersonalized), isTrue);
    });
  });
}
