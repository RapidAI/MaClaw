import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/features/bots/bot_models.dart';

void main() {
  test('parseCollabFriends parses outgoing/incoming entries and deduplicates', () {
    final entries = parseCollabFriends({
      'entries': [
        {
          'invite_id': 'inv-out-1',
          'user_id': 'u-bob',
          'contact': 'bob@example.com',
          'direction': 'outgoing',
          'status': 'accepted',
          'bots': [
            {
              'bot_id': 'bot_b',
              'name': '检索助手',
              'alias': '检索助手#bob@example.com',
              'pseudo_id': 'collab:inv-out-1:bot_b',
            },
          ],
        },
        {
          'invite_id': 'inv-out-1',
          'user_id': 'u-bob',
          'contact': 'bob@example.com',
          'direction': 'outgoing',
          'status': 'accepted',
          'bots': [],
        },
        {
          'invite_id': 'inv-in-1',
          'user_id': 'u-alice',
          'contact': 'alice@example.com',
          'direction': 'incoming',
          'status': 'accepted',
          'bots': [
            {'bot_id': 'bot_a', 'name': '我的助手'},
          ],
        },
      ],
      'invites': [
        {
          'id': 'inv-in-1',
          'shared_bot_ids': ['bot_a', 'bot_a2'],
        },
      ],
    });

    expect(entries.length, 2);
    expect(entries[0].inviteId, 'inv-out-1');
    expect(entries[0].direction, 'outgoing');
    expect(entries[0].bots.first.alias, '检索助手#bob@example.com');
    expect(entries[1].inviteId, 'inv-in-1');
    expect(entries[1].direction, 'incoming');
    expect(entries[1].sharedBotIds, ['bot_a', 'bot_a2']);
  });
}
