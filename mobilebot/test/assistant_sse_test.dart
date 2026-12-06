import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/features/assistant/assistant_sse.dart';

/// The assistant's SSE contract.
///
/// The Hub drives the whole turn over server-sent events. The phone used to
/// poll a job status instead, which meant the answer only appeared once it
/// was completely done. These tests pin the wire format the screen depends
/// on: one broken frame must never break the turn.
void main() {
  group('SseFrameParser', () {
    test('assembles a frame from an event line and a data line', () {
      final parser = SseFrameParser();

      expect(parser.addLine('event: delta'), isNull);
      expect(parser.addLine('data: {"text":"nihao"}'), isNull);
      final frame = parser.addLine('');

      expect(frame, isNotNull);
      expect(frame!.event, 'delta');
      expect(frame.data, '{"text":"nihao"}');
    });

    test('joins repeated data lines with a newline', () {
      final parser = SseFrameParser();

      parser.addLine('event: done');
      parser.addLine('data: {"answer":');
      parser.addLine('data: "full"}');
      final frame = parser.addLine('');

      expect(frame!.data, '{"answer":\n"full"}');
    });

    test('ignores comments and unknown fields', () {
      final parser = SseFrameParser();

      parser.addLine(': keep-alive');
      parser.addLine('id: 42');
      parser.addLine('retry: 3000');
      parser.addLine('event: meta');
      parser.addLine('data: {"agent":true}');
      final frame = parser.addLine('');

      expect(frame!.event, 'meta');
      expect(frame.data, '{"agent":true}');
    });

    test('an empty line without a frame yields nothing', () {
      final parser = SseFrameParser();

      expect(parser.addLine(''), isNull);
    });

    test('a frame is delivered once', () {
      final parser = SseFrameParser();

      parser.addLine('event: delta');
      parser.addLine('data: {"text":"a"}');
      expect(parser.addLine(''), isNotNull);
      expect(parser.addLine(''), isNull);
    });
  });

  group('assistantEventFromFrame', () {
    AssistantEvent? from(String event, String data) =>
        assistantEventFromFrame(SseFrame(event: event, data: data));

    test('meta carries the sources and the tool surface', () {
      final event = from(
        'meta',
        '{"agent":true,'
        '"tools":["web_search","web_fetch"],'
        '"citations":[{"title":"report","url":"https://news.example.com/a","snippet":"digest"}]}',
      );

      expect(event, isA<AssistantMeta>());
      final meta = event! as AssistantMeta;
      expect(meta.agent, isTrue);
      expect(meta.tools, ['web_search', 'web_fetch']);
      expect(meta.citations, hasLength(1));
      expect(meta.citations.single.title, 'report');
      expect(meta.citations.single.url, 'https://news.example.com/a');
      expect(meta.citations.single.snippet, 'digest');
      expect(meta.citations.single.domain, 'news.example.com');
    });

    test('tool_call and tool_result carry the tool name', () {
      final call = from('tool_call', '{"name":"web_search","id":"web_search"}');
      final result = from(
        'tool_result',
        '{"name":"web_search","id":"web_search","result":"3 hits"}',
      );

      expect(call, isA<AssistantToolCall>());
      expect((call! as AssistantToolCall).name, 'web_search');
      expect(result, isA<AssistantToolResult>());
      expect((result! as AssistantToolResult).result, '3 hits');
    });

    test('delta carries the text', () {
      final event = from('delta', '{"text":"today"}');

      expect(event, isA<AssistantDelta>());
      expect((event! as AssistantDelta).text, 'today');
    });

    test('done carries the answer, the sources and the tool steps', () {
      final event = from(
        'done',
        '{"answer":"32 degrees","citations":[{"title":"weather","url":"https://t.example.com"}],'
        '"tool_events":[{"kind":"call","id":"web_search","name":"web_search","detail":""},'
        '{"kind":"result","id":"web_search","name":"web_search","detail":"live"}]}',
      );

      expect(event, isA<AssistantDone>());
      final done = event! as AssistantDone;
      expect(done.answer, '32 degrees');
      expect(done.citations.single.title, 'weather');
      expect(done.steps, hasLength(1));
      expect(done.steps.single.name, 'web_search');
      expect(done.steps.single.result, 'live');
    });

    test('error carries the code and the message', () {
      final event = from(
        'error',
        '{"code":"MOBILE_LLM_FAILED","message":"assistant request failed"}',
      );

      expect(event, isA<AssistantError>());
      expect((event! as AssistantError).code, 'MOBILE_LLM_FAILED');
      expect((event as AssistantError).message, 'assistant request failed');
    });

    test('a bot turn is read like any other turn', () {
      // The frames the Hub writes for a question that was addressed to
      // one of the person's own bots: no sources, no tool steps, and the
      // bot's name on the meta frame.
      final meta = from(
        'meta',
        '{"citations":null,"query":"帮我查一下明天天气","tenant_id":"t","user_id":"u",'
        '"llm_mode":"maclaw_bot","llm_request_id":"","llm_usage_record_id":"",'
        '"status":"streaming","agent":true,"bot_id":"bot-zhang","bot_name":"张三"}',
      );

      expect(meta, isA<AssistantMeta>());
      final assistantMeta = meta! as AssistantMeta;
      expect(assistantMeta.agent, isTrue);
      expect(assistantMeta.citations, isEmpty);
      expect(assistantMeta.tools, isEmpty);

      final delta = from('delta', '{"text":"明天多云"}');
      expect((delta! as AssistantDelta).text, '明天多云');

      final done = from(
        'done',
        '{"citations":null,"query":"帮我查一下明天天气","llm_mode":"maclaw_bot",'
        '"status":"ready","answer":"明天多云，18 到 26 度。","agent":true,'
        '"bot_id":"bot-zhang","bot_name":"张三"}',
      );

      expect(done, isA<AssistantDone>());
      final assistantDone = done! as AssistantDone;
      expect(assistantDone.answer, '明天多云，18 到 26 度。');
      expect(assistantDone.citations, isEmpty);
      expect(assistantDone.steps, isEmpty);
    });

    test('an unknown event is ignored', () {
      expect(from('heartbeat', '{}'), isNull);
    });

    test('a malformed payload does not break the turn', () {
      final event = from('delta', '{not json');

      expect(event, isA<AssistantDelta>());
      expect((event! as AssistantDelta).text, '');
    });

    test('a citation without a url is dropped', () {
      final event = from(
        'meta',
        '{"citations":[{"title":"no link"},{"title":"yes","url":"https://a.example.com"}]}',
      );

      final meta = event! as AssistantMeta;
      expect(meta.citations, hasLength(1));
      expect(meta.citations.single.title, 'yes');
    });
  });

  test('a source without a parsable url keeps the raw url as its domain', () {
    const source = SearchSource(title: 'x', url: 'not a url', snippet: '');

    expect(source.domain, 'not a url');
  });
}
