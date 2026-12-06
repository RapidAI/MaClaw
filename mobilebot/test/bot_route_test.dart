import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/features/assistant/bot_route.dart';
import 'package:mobilebot/features/bots/bot_models.dart';

const _zhang = Bot(id: 'zhang', name: '张三');
const _li = Bot(id: 'li', name: '李四');
const _zhangfeng = Bot(id: 'zhangfeng', name: '张三丰');

void main() {
  group('parseBotRoute', () {
    test('an address with 让 names the bot and strips the address', () {
      final route = parseBotRoute('让张三 帮我查一下明天天气', const [_zhang, _li]);
      expect(route, isNotNull);
      expect(route!.bot.id, 'zhang');
      expect(route.query, '帮我查一下明天天气');
    });

    test('a mention works the same way', () {
      final route = parseBotRoute('@李四 今天几号', const [_zhang, _li]);
      expect(route, isNotNull);
      expect(route!.bot.id, 'li');
      expect(route.query, '今天几号');
    });

    test('a comma may stand for the space', () {
      final route = parseBotRoute('问张三，帮我看看这周的安排', const [_zhang]);
      expect(route, isNotNull);
      expect(route!.bot.id, 'zhang');
      expect(route.query, '帮我看看这周的安排');
    });

    test('the longest name wins', () {
      final route = parseBotRoute('让张三丰 讲个笑话', const [_zhang, _zhangfeng]);
      expect(route, isNotNull);
      expect(route!.bot.id, 'zhangfeng');
      expect(route.query, '讲个笑话');
    });

    test('a name without a separator is not an address', () {
      // "让张三丰" must not be read as the bot 张三 with the question
      // "丰讲个笑话".
      expect(parseBotRoute('让张三丰讲个笑话', const [_zhang]), isNull);
    });

    test('a question that only starts with a name is not an address', () {
      expect(parseBotRoute('张三说他明天来', const [_zhang]), isNull);
      expect(parseBotRoute('问问天气怎么样', const [_zhang]), isNull);
    });

    test('a name that is not one of the persons bots is not an address', () {
      expect(parseBotRoute('让王五 帮我查一下', const [_zhang, _li]), isNull);
    });

    test('an address without a question is not an address', () {
      expect(parseBotRoute('让张三', const [_zhang]), isNull);
      expect(parseBotRoute('让张三 ', const [_zhang]), isNull);
    });

    test('an empty question and an empty bot list route nowhere', () {
      expect(parseBotRoute('', const [_zhang]), isNull);
      expect(parseBotRoute('让张三 查天气', const []), isNull);
    });

    test('the address has to be at the start', () {
      expect(parseBotRoute('帮我让张三查一下天气', const [_zhang]), isNull);
    });
  });
}
