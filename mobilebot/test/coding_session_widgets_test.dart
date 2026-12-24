import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:mobilebot/features/remote/activity_rows.dart';
import 'package:mobilebot/features/remote/coding_session_widgets.dart';
import 'package:mobilebot/features/remote/remote_models.dart';

void main() {
  group('formatToolActivitySummary', () {
    test('formats single, two, and many tools cleanly', () {
      expect(
        formatToolActivitySummary(['Run command'], isZh: false),
        'Used Run command',
      );
      expect(
        formatToolActivitySummary(['Run command', 'Edit file'], isZh: false),
        'Used Run command and Edit file',
      );
      expect(
        formatToolActivitySummary(
          [
            'Run command',
            'Edit file',
            for (var i = 0; i < 19; i++) 'Read file',
          ],
          isZh: false,
        ),
        'Used Run command, Edit file, and 19 more',
      );
      expect(
        formatToolActivitySummary(
          ['Run command', 'Edit file', 'Read file'],
          isZh: true,
        ),
        '调用了 Run command、Edit file 等共 3 项',
      );
    });
  });

  group('extractBackgroundTasks', () {
    test('extracts running tool rows first, falling back to running task phase', () {
      final rows = [
        const ActivityRow(
          kind: ActivityRowKind.tool,
          seq: 1,
          toolName: 'run_terminal',
          toolTarget: 'Run Go unit tests for maclawsrv',
          toolKind: ToolKind.run,
          toolState: ToolState.running,
        ),
      ];
      final fromTools = extractBackgroundTasks(
        task: const RemoteTask(id: 't1', activeStatus: 'running'),
        activityRows: rows,
      );
      expect(fromTools.length, 1);
      expect(fromTools.first.title, 'Run Go unit tests for maclawsrv');

      final fromPhase = extractBackgroundTasks(
        task: const RemoteTask(
          id: 't1',
          activePhase: 'Running unit tests',
          activeStatus: 'running',
        ),
        activityRows: const [],
      );
      expect(fromPhase.length, 1);
      expect(fromPhase.first.title, 'Running unit tests');
    });
  });

  group('coding session widgets', () {
    testWidgets('renders background tasks bar and files summary card', (
      tester,
    ) async {
      var bgTapped = false;
      var filesTapped = false;
      var viewAllTapped = false;

      await tester.pumpWidget(
        MaterialApp(
          locale: const Locale('zh'),
          home: Scaffold(
            body: Column(
              children: [
                CodingFilesSummaryCard(
                  fileCount: 7,
                  totalArtifactCount: 14,
                  subtitle: 'remote_task_screen.dart 等',
                  onTap: () => filesTapped = true,
                  onViewAll: () => viewAllTapped = true,
                ),
                CodingBackgroundTasksBar(
                  tasks: const [
                    CodingBackgroundTask(
                      title: 'Run Go unit tests for maclawsrv',
                    ),
                  ],
                  onTap: () => bgTapped = true,
                ),
              ],
            ),
          ),
        ),
      );

      expect(find.text('7 个文件已变更'), findsOneWidget);
      expect(find.text('查看全部 14 个文件'), findsOneWidget);
      expect(find.text('1 个后台任务'), findsOneWidget);
      expect(find.text('Run Go unit tests for maclawsrv'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('coding-files-summary-card')));
      await tester.tap(find.text('查看全部 14 个文件'));
      await tester.tap(find.byKey(const ValueKey('coding-background-tasks-bar')));
      await tester.pump();

      expect(filesTapped, isTrue);
      expect(viewAllTapped, isTrue);
      expect(bgTapped, isTrue);
    });
  });
}
