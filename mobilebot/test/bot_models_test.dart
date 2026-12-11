import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/features/bots/bot_models.dart';
import 'package:mobilebot/l10n/gen/app_localizations.dart';

void main() {
  // The helpers take a localization object; the zh template mirrors the
  // original hardcoded strings these tests assert on.
  final S = lookupAppLocalizations(const Locale('zh'));
  group('Bot', () {
    test('parses hub shape incl. appearance and primary', () {
      final bot = Bot.fromJson({
        'id': 'b1',
        'name': '  小助 ',
        'description': '帮我干活',
        'instance_id': 'i9',
        'desktop_mode': 'isolated',
        'color': '#2563eb',
        'shape': 'cloud',
        'primary': true,
        'created_at': '2026-01-02T03:04:05Z',
      });
      expect(bot.id, 'b1');
      expect(bot.name, '小助');
      expect(bot.title, '小助');
      expect(bot.desktopMode, 'isolated');
      expect(bot.color, '#2563eb');
      expect(bot.shape, 'cloud');
      expect(bot.primary, isTrue);
      expect(bot.createdAt, isNotNull);
    });

    test('quota line and computer mark', () {
      final open = DesktopBotQuota.fromJson({'limit': null, 'used': 2});
      expect(open.known, isTrue);
      expect(open.exhausted, isFalse);
      expect(open.label(S), '已用 2');
      final full = DesktopBotQuota.fromJson({'limit': 1, 'used': 1});
      expect(full.exhausted, isTrue);
      expect(full.label(S), '已用 1 / 1');
      expect(DesktopBotQuota.fromJson(null).known, isFalse);
      expect(desktopModeMark('', S), '电脑·共用');
      expect(desktopModeMark('isolated', S), '电脑·独立');
      expect(desktopModeMark('none', S), '无电脑');
      expect(botHasComputer('none'), isFalse);
      expect(botHasComputer('shared'), isTrue);
    });

    test('title falls back to description then id', () {
      expect(Bot.fromJson({'id': 'b2', 'description': ' d '}).title, 'd');
      expect(Bot.fromJson({'id': 'b3'}).title, 'b3');
    });

    test('initials use first letters of words', () {
      expect(Bot.fromJson({'id': 'x', 'name': 'Research Bot'}).initials, 'RB');
      expect(Bot.fromJson({'id': 'x', 'name': '研'}).initials, '研');
    });

    test('initials keep emoji and grapheme clusters whole', () {
      expect(Bot.fromJson({'id': 'x', 'name': '🤖助手'}).initials, '🤖');
      expect(Bot.fromJson({'id': 'x', 'name': '👨‍💻 助手'}).initials, '👨‍💻助');
    });
  });

  group('FeedNote / SaidNote', () {
    test('FeedNote parses cross-note fields', () {
      final note = FeedNote.fromJson({
        'id': 'n1',
        'from': 'b1',
        'target': 'b2',
        'kind': 'delegate',
        'text': '去做',
        'order': '跑报表',
        'topic': 'progress',
        'run_id': 'r1',
        'created_at': '2026-01-02T03:04:05Z',
        'artifacts': ['report.xlsx'],
      });
      expect(note.kind, 'delegate');
      expect(note.order, '跑报表');
      expect(note.artifacts, ['report.xlsx']);
      expect(note.at, isNotNull);
    });

    test('SaidNote merges artifacts and files[].name, dedupes', () {
      final note = SaidNote.fromJson({
        'id': 's1',
        'from': 'b1',
        'kind': 'say',
        'text': '搞定了',
        'created_at': '2026-01-02T03:04:05Z',
        'artifacts': ['a.png'],
        'files': [
          {'name': 'a.png'},
          {'name': 'b.txt'},
        ],
        'answered_by': ['b2'],
      });
      expect(note.isMine, isFalse);
      expect(note.files, ['a.png', 'b.txt']);
      expect(note.answeredBy, ['b2']);
    });

    test('SaidNote.isMine for the persons own room messages', () {
      expect(
        SaidNote.fromJson({'from': 'human', 'kind': 'room'}).isMine,
        isTrue,
      );
    });
  });

  group('BotRoom / BotAssignment / MaterialUpload', () {
    test('BotRoom parses members and attention map', () {
      final room = BotRoom.fromJson({
        'id': 'r1',
        'name': '项目组',
        'members': ['b1', 'b2'],
        'attention': {'b1': 'mentions', 'b2': 'all'},
        'created_at': '2026-01-02T03:04:05Z',
      });
      expect(room.members, ['b1', 'b2']);
      expect(room.attention['b1'], 'mentions');
    });

    test('BotAssignment parses state and report', () {
      final a = BotAssignment.fromJson({
        'id': 'a1',
        'owner_bot': 'b1',
        'target_bot': 'b2',
        'task': '整理数据',
        'state': 'running',
        'last_report': '做到一半',
        'open_question': '要哪种格式？',
        'artifacts': ['out.csv'],
        'result_note_id': 'n9',
        'created_at': '2026-01-02T03:04:05Z',
      });
      expect(a.state, 'running');
      expect(a.openQuestion, '要哪种格式？');
      expect(a.artifacts, ['out.csv']);
    });

    test('MaterialUpload parses path once done', () {
      final up = MaterialUpload.fromJson({
        'upload_id': 'u1',
        'name': 'x.zip',
        'received': 100,
        'total': 100,
        'done': true,
        'path': '~/素材/b/x.zip',
      });
      expect(up.done, isTrue);
      expect(up.path, '~/素材/b/x.zip');
    });
  });

  group('BotCredits', () {
    test('parses limited quota', () {
      final c = BotCredits.fromJson({
        'applies': true,
        'unlimited': false,
        'limit': 100,
        'used': 42.5,
        'remaining': 57.5,
      });
      expect(c.applies, isTrue);
      expect(c.unlimited, isFalse);
      expect(c.used, 42.5);
      expect(c.remaining, 57.5);
    });
  });

  group('parseBotAskOptions', () {
    test('accepts list of strings', () {
      expect(parseBotAskOptions(['a', 'b']), ['a', 'b']);
    });

    test('parses JSON string payloads', () {
      expect(parseBotAskOptions('["yes","no"]'), ['yes', 'no']);
      expect(parseBotAskOptions('{"options":["x"]}'), ['x']);
    });

    test('handles option objects with labels', () {
      final opts = parseBotAskOptions([
        {'label': '甲'},
        {'value': 'v2', 'label': '乙'},
      ]);
      expect(opts, isNotEmpty);
      expect(opts.first, contains('甲'));
    });

    test('junk input yields empty', () {
      expect(parseBotAskOptions('not json'), isEmpty);
      expect(parseBotAskOptions(null), isEmpty);
      expect(parseBotAskOptions(42), isEmpty);
    });
  });

  group('BotQuestion', () {
    test('secret question is answerable and secret', () {
      final q = BotQuestion.fromJson({
        'ask_user_secret_name': 'api_key',
        'ask_user_question': '需要密钥',
      });
      expect(q.isSecret, isTrue);
      expect(q.isAnswerable, isTrue);
    });

    test('choice question is answerable via options', () {
      final q = BotQuestion.fromJson({'ask_user_options_json': '["A","B"]'});
      expect(q.isChoice, isTrue);
      expect(q.isAnswerable, isTrue);
      expect(q.isSecret, isFalse);
    });
  });

  group('SupplementResult / FollowUpRoute', () {
    test('supplement parses accepted outcome', () {
      final r = SupplementResult.fromJson({
        'supplement_id': 'sup-1',
        'accepted': true,
        'state': 'queued',
        'detail': '下一步生效',
        'run_id': 'r1',
      });
      expect(r.accepted, isTrue);
      expect(r.state, 'queued');
      expect(r.runId, 'r1');
    });

    test('followup parses routed and unrouted shapes', () {
      final routed = FollowUpRoute.fromJson({
        'routed': true,
        'reason': 'routed',
        'bot_id': 'b2',
        'run_id': 'r9',
        'supplement_id': 'sup-9',
      });
      expect(routed.routed, isTrue);
      expect(routed.botId, 'b2');

      final missed = FollowUpRoute.fromJson({
        'routed': false,
        'reason': 'run_ended',
      });
      expect(missed.routed, isFalse);
      expect(missed.reason, 'run_ended');
    });
  });

  group('DesktopProxyMode / computer', () {
    test('proxy mode view parses locked state and warning', () {
      final m = DesktopProxyMode.fromJson({
        'mode': 'direct',
        'user_mode': 'direct',
        'tenant_default': 'smart',
        'locked': false,
        'applied': false,
        'warning': '下次打开生效',
      });
      expect(m.mode, 'direct');
      expect(m.applied, isFalse);
      expect(m.warning, '下次打开生效');
    });

    test('computer caps and result parse', () {
      final caps = DesktopComputerCaps.fromJson({
        'restart_allowed': true,
        'reset_allowed': false,
      });
      expect(caps.restartAllowed, isTrue);
      expect(caps.resetAllowed, isFalse);

      final r = ComputerResult.fromJson({
        'action': 'restart',
        'container': 'c1',
        'status': 'restarted',
      });
      expect(r.action, 'restart');
      expect(r.status, 'restarted');
    });
  });

  group('BotDesktop', () {
    test('watch answer parses input_granted separately from user_control', () {
      final d = BotDesktop.fromJson({
        'novnc_url': '/vnc.html?x=1',
        'user_control': true,
        'input_granted': false,
        'desktop_mode': 'shared',
      });
      expect(d.isRunning, isTrue);
      expect(d.userControl, isTrue);
      expect(d.inputGranted, isFalse);
    });

    test('absent input_granted defaults to false', () {
      final d = BotDesktop.fromJson({'novnc_url': '/vnc.html'});
      expect(d.inputGranted, isFalse);
      expect(d.userControl, isFalse);
    });

    test('an android watch answers running with no page', () {
      final d = BotDesktop.fromJson({
        'novnc_url': '',
        'desktop_state': 'running',
        'desktop_type': 'android_phone',
        'desktop_mode': 'isolated',
      });
      expect(d.isRunning, isTrue);
      expect(d.isAndroid, isTrue);
      expect(d.novncUrl, isEmpty);
    });

    test('an old hub without desktop_state keeps the page-as-running mark', () {
      final d = BotDesktop.fromJson({'novnc_url': '/vnc.html?x=1'});
      expect(d.isRunning, isTrue);
      expect(d.isAndroid, isFalse);
      final asleep = BotDesktop.fromJson({'desktop_state': 'asleep'});
      expect(asleep.isRunning, isFalse);
      expect(asleep.isAndroid, isFalse);
    });
  });

  group('isAndroidDesktopType', () {
    test('accepts only the two redroid kinds', () {
      expect(isAndroidDesktopType('android_phone'), isTrue);
      expect(isAndroidDesktopType('android_tablet'), isTrue);
      expect(isAndroidDesktopType('Android_Phone'), isTrue);
      expect(isAndroidDesktopType('linux'), isFalse);
      expect(isAndroidDesktopType(''), isFalse);
      expect(isAndroidDesktopType(null), isFalse);
    });
  });

  group('isDesktopHandoffAsk', () {
    ChatMessage ask({
      String attentionReason = 'login_wall',
      String inputType = 'text',
      String secretName = '',
      List<String> options = const [],
    }) => ChatMessage(
      id: 'a1',
      role: 'assistant',
      content: 'q',
      attentionReason: attentionReason,
      question: BotQuestion(
        inputType: inputType,
        secretName: secretName,
        options: options,
      ),
    );

    test('free-text ask with a handoff is a takeover card', () {
      expect(isDesktopHandoffAsk(ask()), isTrue);
    });

    test('choice and secret asks keep the answer card', () {
      expect(
        isDesktopHandoffAsk(ask(inputType: 'choice', options: ['A', 'B'])),
        isFalse,
      );
      // isSecret keys off secretName — the same signal _AskCard uses for
      // the obscured field.
      expect(isDesktopHandoffAsk(ask(secretName: 'SITE_PASSWORD')), isFalse);
    });

    test('plain ask without a handoff is not a takeover', () {
      expect(isDesktopHandoffAsk(ask(attentionReason: '')), isFalse);
    });
  });

  group('PendingDelivery', () {
    test('keeps the person task, drops a machine round\'s task', () {
      final mine = PendingDelivery.fromJson({
        'bot_id': 'b1',
        'run_id': 'r1',
        'task': '帮我整理桌面上的文件',
      });
      expect(mine.personTask, '帮我整理桌面上的文件');

      // A timer's own round carries the schedule's action, which on a bot
      // that drives its own computer holds the ssh line and the key path.
      // Hub marks it control input; the card must not present it as the
      // person's request (2026-12-05).
      final timer = PendingDelivery.fromJson({
        'bot_id': 'b1',
        'run_id': 'r2',
        'task': '登录 macmini（ssh znsoft@home.rapidai.tech 端口 99，密钥 ~/.ssh/id_ed25519）',
        'control_input': true,
      });
      expect(timer.task, isNotEmpty);
      expect(timer.personTask, isEmpty);

      // A hand-back turn carries the control instruction, not a request.
      final handback = PendingDelivery.fromJson({
        'run_id': 'r3',
        'task': '我已经在桌面上完成了需要我做的操作（登录/验证），桌面交还给你，请继续刚才的任务。',
        'continuation': true,
      });
      expect(handback.personTask, isEmpty);
    });

    test('reads a mark that arrives as a string or a number', () {
      expect(PendingDelivery.fromJson({'control_input': 'true'}).controlInput, isTrue);
      expect(PendingDelivery.fromJson({'control_input': 1}).controlInput, isTrue);
      expect(PendingDelivery.fromJson({'control_input': 'no'}).controlInput, isFalse);
      expect(PendingDelivery.fromJson({'continuation': true}).continuation, isTrue);
    });
  });

  group('BotReply', () {
    test('the body a person reads is the host sentence, not the prose', () {
      final reply = BotReply.fromJson({
        'text': '本机桌面工具本轮被限制，无法再执行构建命令',
        'send_to_user': '这一步需要你接管电脑。',
      });
      expect(reply.sendToUser, '这一步需要你接管电脑。');
      // The phone used to render the reply's text as the bubble body, so
      // the person read the model's own account of what happened while
      // the host knew the real cause.
      expect(reply.bodyText, '这一步需要你接管电脑。');
      expect(reply.isEmpty, isFalse);
    });

    test('a reply without a host sentence keeps its own text', () {
      final reply = BotReply.fromJson({'text': '做完了。'});
      expect(reply.sendToUser, isEmpty);
      expect(reply.bodyText, '做完了。');
      expect(reply.isEmpty, isFalse);
    });

    test('a host sentence with no text is still a reply', () {
      final reply = BotReply.fromJson({'send_to_user': '做完了。'});
      expect(reply.bodyText, '做完了。');
      expect(reply.isEmpty, isFalse);
    });

    test('an empty reply stays empty', () {
      expect(BotReply.fromJson({}).isEmpty, isTrue);
    });
  });

  group('attentionReasonLabel', () {
    test('every desktop reason class reads as a sentence', () {
      // The closed set the desktop sends. A code outside it is passed
      // through on purpose, so a newer desktop still reads sensibly.
      const classes = [
        'login_wall',
        'login',
        'captcha_widget',
        'mfa',
        'login_qr',
        'payment_confirm',
        'consent_dialog',
        'computer_takeover',
      ];
      for (final reason in classes) {
        final label = attentionReasonLabel(reason, S);
        expect(label, isNotEmpty);
        expect(label, isNot(reason));
        expect(label, matches(RegExp(r'[\u4e00-\u9fa5]')));
      }
    });

    test('an unknown class is not hidden', () {
      expect(attentionReasonLabel('brand_new_reason', S), 'brand_new_reason');
    });
  });
}
