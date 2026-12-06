import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/locale.dart';
import 'package:mobilebot/core/theme.dart';
import 'package:mobilebot/features/assistant/assistant_sources.dart';
import 'package:mobilebot/l10n/gen/app_localizations.dart';

import 'l10n_test_helper.dart';

const _rows = [
  SourceRow(
    title: '示例标题',
    url: 'https://example.com/a',
    snippet: '摘要内容',
  ),
  SourceRow(
    title: '第二篇',
    url: 'https://news.example.org/b',
    snippet: '另一段摘要',
  ),
];

/// Pumps the block inside a [Center]: a route's 'home' gets tight
/// constraints, and a tight parent makes SizedBox.shrink() fill it — the
/// loose constraints of [Center] are what the chat bubble gives the block.
Future<void> _pump(WidgetTester tester, Widget child) =>
    tester.pumpWidget(l10nApp(child: Center(child: child)));

/// The localized header text, read from the pumped widget's own context —
/// the same string the block renders.
String _headerText(WidgetTester tester) {
  final ctx = tester.element(find.byType(AssistantSources));
  return ctx.S.asstSourcesTitle(_rows.length);
}

void main() {
  testWidgets('empty rows render nothing at all', (tester) async {
    await _pump(tester, const AssistantSources(rows: []));

    final block = find.byType(AssistantSources);
    expect(find.descendant(of: block, matching: find.byType(Text)), findsNothing);
    expect(
      find.descendant(of: block, matching: find.byType(InkWell)),
      findsNothing,
    );

    final shrink = find.descendant(of: block, matching: find.byType(SizedBox));
    expect(shrink, findsOneWidget);
    expect(tester.getSize(shrink), Size.zero);
  });

  testWidgets('header shows the localized source count', (tester) async {
    await _pump(tester, const AssistantSources(rows: _rows));

    final expected = _headerText(tester);
    expect(expected, isNotEmpty);
    expect(find.text(expected), findsOneWidget);
  });

  testWidgets('collapsed by default, tapping the header reveals the rows', (
    tester,
  ) async {
    await _pump(tester, const AssistantSources(rows: _rows));
    expect(find.text('示例标题'), findsNothing);

    await tester.tap(find.text(_headerText(tester)));
    await tester.pumpAndSettle();

    expect(find.text('示例标题'), findsOneWidget);
    expect(find.text('摘要内容'), findsOneWidget);
    // The snippet is capped at two lines with an ellipsis.
    final snippet = tester.widget<Text>(find.text('摘要内容'));
    expect(snippet.maxLines, 2);
    expect(snippet.overflow, TextOverflow.ellipsis);
  });

  testWidgets('tapping a source row calls onOpen with that url', (
    tester,
  ) async {
    final opened = <String>[];
    await _pump(tester, AssistantSources(rows: _rows, onOpen: opened.add));

    await tester.tap(find.text(_headerText(tester)));
    await tester.pumpAndSettle();

    await tester.tap(find.text('示例标题'));
    await tester.pumpAndSettle();

    expect(opened, ['https://example.com/a']);
  });

  testWidgets('without onOpen the row carries no tap target', (tester) async {
    await _pump(tester, const AssistantSources(rows: _rows));

    await tester.tap(find.text(_headerText(tester)));
    await tester.pumpAndSettle();

    expect(
      find.ancestor(of: find.text('示例标题'), matching: find.byType(InkWell)),
      findsNothing,
    );
  });

  testWidgets('keeps the expanded state across a rebuild', (tester) async {
    await _pump(tester, const AssistantSources(rows: _rows));
    await tester.tap(find.text(_headerText(tester)));
    await tester.pumpAndSettle();
    expect(find.text('示例标题'), findsOneWidget);

    // A fresh instance of the same widget in the same slot: the disclosure
    // stays open, because the expansion state is the block's own.
    await _pump(tester, const AssistantSources(rows: _rows));
    await tester.pumpAndSettle();

    expect(find.text('示例标题'), findsOneWidget);
  });

  testWidgets('title falls back to the url and the domain to the raw url', (
    tester,
  ) async {
    await _pump(
      tester,
      const AssistantSources(
        rows: [
          SourceRow(title: '', url: 'https://example.com/a', snippet: ''),
          SourceRow(title: '有标题', url: 'example.com/x', snippet: ''),
        ],
      ),
    );

    final ctx = tester.element(find.byType(AssistantSources));
    await tester.tap(find.text(ctx.S.asstSourcesTitle(2)));
    await tester.pumpAndSettle();

    // Empty title → the url stands in for it.
    expect(find.text('https://example.com/a'), findsOneWidget);
    // Host of a full url.
    expect(find.text('example.com'), findsOneWidget);
    // Scheme-less url → no host, so the raw url is shown.
    expect(find.text('example.com/x'), findsOneWidget);
  });

  testWidgets('renders inside a narrow bubble in both themes', (tester) async {
    for (final theme in [AppTheme.light(), AppTheme.dark()]) {
      await tester.pumpWidget(
        MaterialApp(
          theme: theme,
          locale: const Locale('zh'),
          localizationsDelegates: AppLocalizations.localizationsDelegates,
          supportedLocales: AppLocalizations.supportedLocales,
          home: Scaffold(
            body: Center(
              child: SizedBox(
                width: 280,
                // A fresh key per brightness: the block keeps its expansion
                // state across rebuilds, so each round starts collapsed.
                child: AssistantSources(
                  key: ValueKey(theme.brightness),
                  rows: _rows,
                ),
              ),
            ),
          ),
        ),
      );

      final ctx = tester.element(find.byType(AssistantSources));
      await tester.tap(find.text(ctx.S.asstSourcesTitle(_rows.length)));
      await tester.pumpAndSettle();

      expect(find.text('示例标题'), findsOneWidget);
      // No overflow, no layout error in either brightness.
      expect(tester.takeException(), isNull);
    }
  });
}
