import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/chat_ui.dart';
import 'package:mobilebot/core/theme.dart';

/// WCAG 2.1 relative luminance of one colour.
double _luminance(Color c) {
  double channel(double v) => v <= 0.03928
      ? v / 12.92
      : math.pow((v + 0.055) / 1.055, 2.4).toDouble();
  return 0.2126 * channel(c.r) +
      0.7152 * channel(c.g) +
      0.0722 * channel(c.b);
}

/// The WCAG contrast ratio between two colours (1 … 21).
double contrastRatio(Color a, Color b) {
  final la = _luminance(a);
  final lb = _luminance(b);
  final hi = math.max(la, lb);
  final lo = math.min(la, lb);
  return (hi + 0.05) / (lo + 0.05);
}

Widget _app(ThemeData theme, Widget child) => MaterialApp(
  theme: theme,
  debugShowCheckedModeBanner: false,
  home: Scaffold(body: child),
);

void main() {
  group('聊天面的对比度（WCAG AA）', () {
    final themes = [('浅色', AppTheme.light()), ('深色', AppTheme.dark())];
    for (final entry in themes) {
      final label = entry.$1;
      final scheme = entry.$2.colorScheme;
      group(label, () {
        test('用户气泡：文字压在实心主色上', () {
          expect(
            contrastRatio(scheme.onPrimary, scheme.primary),
            greaterThanOrEqualTo(4.5),
          );
        });

        test('助手正文：文字落在画布上', () {
          expect(
            contrastRatio(scheme.onSurface, scheme.surface),
            greaterThanOrEqualTo(4.5),
          );
        });

        test('会话抽屉的元信息行', () {
          expect(
            contrastRatio(scheme.onSurfaceVariant, scheme.surface),
            greaterThanOrEqualTo(4.5),
          );
        });

        test('助手头像的图标', () {
          expect(
            contrastRatio(scheme.primary, scheme.primaryContainer),
            greaterThanOrEqualTo(4.5),
          );
        });

        test('来源块的标题（浅一层的画布上）', () {
          final canvas = Color.alphaBlend(
            scheme.surfaceContainerHighest.withValues(alpha: 0.3),
            scheme.surface,
          );
          expect(
            contrastRatio(scheme.primary, canvas),
            greaterThanOrEqualTo(4.5),
          );
        });

        test('对讲球的麦克风图标（球心的浅色圆盘上）', () {
          expect(
            contrastRatio(scheme.primary, scheme.surfaceContainerHighest),
            greaterThanOrEqualTo(4.5),
          );
        });

        test('对讲球的取消态：图标与提示文字', () {
          expect(
            contrastRatio(scheme.error, scheme.surfaceContainerHighest),
            greaterThanOrEqualTo(4.5),
          );
          expect(
            contrastRatio(scheme.error, scheme.surface),
            greaterThanOrEqualTo(4.5),
          );
        });
      });
    }
  });

  testWidgets('一个 turn 的宽度与间距是共享值', (tester) async {
    tester.view.physicalSize = const Size(780, 1688);
    tester.view.devicePixelRatio = 2;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      _app(
        AppTheme.light(),
        ChatTurn(
          role: ChatRole.assistant,
          child: Text('一段很长的答案'.padRight(120, '长')),
        ),
      ),
    );
    // The bubble is the container MessageBubble builds; the avatar is the
    // other container in that subtree.
    final containers = tester.widgetList<Container>(
      find.descendant(
        of: find.byType(MessageBubble),
        matching: find.byType(Container),
      ),
    );
    final bubble = containers.firstWhere(
      (c) => c.key != const Key('assistant-avatar') && c.constraints != null,
    );
    final constraints = bubble.constraints!;
    expect(constraints.maxWidth, closeTo(390 * chatBubbleWidthFactor, 0.01));
    expect(bubble.margin, chatBubbleMargin);
    // A long answer is capped by that width, not by the screen.
    final rendered = tester.getSize(find.byWidget(bubble));
    expect(rendered.width, closeTo(390 * chatBubbleWidthFactor, 0.01));
  });

  testWidgets('助手头像是圆角方，四态各有各的图标', (tester) async {
    Future<void> show(AssistantAvatarState state) async {
      await tester.pumpWidget(
        _app(AppTheme.light(), AssistantAvatar(state: state)),
      );
    }

    await show(AssistantAvatarState.idle);
    expect(find.byIcon(Icons.auto_awesome), findsOneWidget);
    await show(AssistantAvatarState.listening);
    expect(find.byIcon(Icons.mic), findsOneWidget);
    await show(AssistantAvatarState.speaking);
    expect(find.byIcon(Icons.volume_up), findsOneWidget);
    await show(AssistantAvatarState.thinking);
    expect(find.byType(CircularProgressIndicator), findsOneWidget);

    // The shape is the rounded square every surface draws — not a circle.
    final box = tester.widget<Container>(find.byKey(const Key('assistant-avatar')));
    final decoration = box.decoration! as BoxDecoration;
    expect(decoration.shape, BoxShape.rectangle);
    expect(decoration.borderRadius, BorderRadius.circular(AppRadius.sm));
    final constraints = box.constraints!;
    expect(constraints.maxWidth, AssistantAvatar.size);
    expect(constraints.maxHeight, AssistantAvatar.size);
  });

  testWidgets('没有给定头像时，助手那一轮带头像、人的那一轮不带', (tester) async {
    await tester.pumpWidget(
      _app(
        AppTheme.light(),
        Column(
          children: [
            ChatTurn(role: ChatRole.assistant, child: const Text('答案')),
            ChatTurn(role: ChatRole.user, child: const Text('问题')),
          ],
        ),
      ),
    );
    expect(find.byKey(const Key('assistant-avatar')), findsOneWidget);
  });
}
