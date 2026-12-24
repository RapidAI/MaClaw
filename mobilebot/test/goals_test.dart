import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:mobilebot/features/goals/goal_models.dart';
import 'package:mobilebot/features/goals/goals_screen.dart';

void main() {
  group('goal_models', () {
    test('TrackedGoal serializes and deserializes cleanly', () {
      final now = DateTime(2026, 12, 23, 5, 20);
      final g = TrackedGoal(
        id: 'g1',
        title: '家庭服务器状态检查',
        nextStep: '等你运行12月16日发送的只读检查清单后贴回输出。',
        category: GoalCategory.career,
        completed: false,
        fromProfile: false,
        updatedAt: now,
      );
      final restored = TrackedGoal.fromJson(g.toJson());
      expect(restored.id, 'g1');
      expect(restored.title, '家庭服务器状态检查');
      expect(restored.nextStep, '等你运行12月16日发送的只读检查清单后贴回输出。');
      expect(restored.category, GoalCategory.career);
      expect(restored.completed, isFalse);
      expect(restored.buildAdvancePrompt(isZh: true), contains('家庭服务器状态检查'));
    });

    test('mergeProfileGoals imports live current_goals without duplicates or dismissed items', () {
      final existing = [
        TrackedGoal(
          id: 'local_1',
          title: '家庭服务器状态检查',
          nextStep: '等待贴回输出',
          updatedAt: DateTime(2026, 12, 23),
        ),
      ];
      final profileDoc = <String, dynamic>{
        'dimensions': {
          'current_goals': {
            'values': [
              '家庭服务器状态检查',
              '完成 Q1 架构评审',
              '每周跑步 3 次',
              '已忽略的旧目标',
            ],
          },
        },
      };

      final merged = mergeProfileGoals(
        existing: existing,
        profileDoc: profileDoc,
        dismissedTitles: {'已忽略的旧目标'},
        isZh: true,
      );

      final titles = merged.map((g) => g.title).toList();
      expect(titles, contains('家庭服务器状态检查'));
      expect(titles, contains('完成 Q1 架构评审'));
      expect(titles, contains('每周跑步 3 次'));
      expect(titles, isNot(contains('已忽略的旧目标')));
      expect(titles.where((t) => t == '家庭服务器状态检查').length, 1);

      final runGoal = merged.firstWhere((g) => g.title == '每周跑步 3 次');
      expect(runGoal.category, GoalCategory.health);
      expect(runGoal.fromProfile, isTrue);
    });

    test('health category provides Muse starter prompt and guided options', () {
      expect(GoalCategory.health.starterPrompt(isZh: true), '我想设定一个健康目标');
      expect(
        GoalCategory.health.guidedOptions(isZh: true),
        containsAll(['改善睡眠和精力', '增加运动和体力', '管理体重']),
      );
    });
  });

  group('GoalsScreen widget', () {
    testWidgets('renders Muse sections and launches guided health option', (
      tester,
    ) async {
      SharedPreferences.setMockInitialValues({});
      String? pickedPrompt;

      await tester.pumpWidget(
        ProviderScope(
          child: MaterialApp(
            locale: const Locale('zh'),
            home: GoalsScreen(
              botTitle: '码卡龙3龙',
              onPickPrompt: (p) => pickedPrompt = p,
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('目标'), findsOneWidget);
      expect(find.text('追踪'), findsOneWidget);
      expect(find.text('创建目标'), findsOneWidget);
      expect(find.text('健康'), findsOneWidget);
      expect(find.text('人际关系'), findsOneWidget);
      expect(find.text('金融'), findsOneWidget);
      expect(find.text('事业'), findsOneWidget);

      // Tap "健康" to open Muse guided dashed-option sheet.
      await tester.tap(find.text('健康'));
      await tester.pumpAndSettle();

      expect(find.text('我想设定一个健康目标'), findsOneWidget);
      expect(find.text('好啊，你最想先往哪方面努力？'), findsOneWidget);
      expect(find.text('改善睡眠和精力'), findsOneWidget);

      // Tap first dashed option -> creates goal + triggers onPickPrompt.
      await tester.tap(find.text('改善睡眠和精力'));
      await tester.pumpAndSettle();

      expect(pickedPrompt, isNotNull);
      expect(pickedPrompt, contains('改善睡眠和精力'));
    });
  });
}
