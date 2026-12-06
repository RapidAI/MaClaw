import '../bots/bot_models.dart';

/// One addressed question: the bot that should answer it and the question
/// without the address.
class BotRoute {
  const BotRoute({required this.bot, required this.query});

  /// The bot the question is addressed to.
  final Bot bot;

  /// The question as the bot should read it: the address is not part of it.
  final String query;
}

/// The words that introduce a bot: 「让张三 …」「问李四 …」「@王五 …」.
///
/// Only an explicit marker counts. A question that merely starts with a
/// name ("张三说他明天来") is a normal question for the assistant — routing
/// it away would take the person's words from them.
const List<String> botRoutePrefixes = ['让', '问', '@'];

/// What may stand between the name and the question: a space, a comma or a
/// colon. The name has to end there, so "张三丰" is never read as "张三"
/// when the person typed it without a separator.
const String botRouteSeparators = ' \t，,：:、。？！?!';

/// Parses 「让张三 帮我查天气」 into the bot and the question.
///
/// The longest name wins, so a bot named "张三丰" is preferred over one
/// named "张三". A name without a question behind it is not an address:
/// 「让张三」 alone is a question for the assistant.
BotRoute? parseBotRoute(String text, List<Bot> bots) {
  final trimmed = text.trim();
  if (trimmed.isEmpty || bots.isEmpty) return null;
  // The longest name first: the shorter one would match inside the longer.
  final ordered = [...bots]
    ..sort((a, b) => b.title.trim().length.compareTo(a.title.trim().length));
  for (final prefix in botRoutePrefixes) {
    if (!trimmed.startsWith(prefix)) continue;
    final rest = trimmed.substring(prefix.length).trimLeft();
    if (rest.isEmpty) continue;
    for (final bot in ordered) {
      final name = bot.title.trim();
      if (name.isEmpty || !rest.startsWith(name)) continue;
      final after = rest.substring(name.length);
      if (after.isEmpty) continue;
      if (!botRouteSeparators.contains(after[0])) continue;
      // The separator ends the address: the bot reads the question, not
      // the punctuation that introduced it.
      final query = after.substring(1).trim();
      if (query.isEmpty) continue;
      return BotRoute(bot: bot, query: query);
    }
  }
  return null;
}
