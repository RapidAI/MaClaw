/// The assistant's server-sent-event contract.
///
/// The Hub runs the whole agent (LLM + tools) and pushes the turn as SSE
/// frames: meta (the tool surface and the sources the search found),
/// tool_call / tool_result (what it is doing), delta (the answer as it is
/// written), and finally done. The screen used to poll a job status every
/// 1.6s, which meant the first word only appeared after the whole answer
/// was done.
///
/// The parser here is deliberately pure: the same code runs on a socket and
/// in a test, so the wire format is pinned by tests instead of by a device.
library;

import 'dart:convert';

/// One server-sent-event frame: an event name and its JSON payload.
class SseFrame {
  const SseFrame({required this.event, required this.data});

  /// The event name the Hub wrote (`meta`, `delta`, …).
  final String event;

  /// The raw payload, still JSON.
  final String data;
}

/// Reads SSE frames line by line.
///
/// A frame is `event: <name>`, then `data: <json>`, then a blank line.
/// Data lines may repeat (the payload is joined with newlines) and a line
/// starting with a colon is a comment, which some proxies use as a
/// keep-alive.
class SseFrameParser {
  String _event = '';
  final StringBuffer _data = StringBuffer();

  /// Feeds one line and returns the frame when the blank line closed it.
  SseFrame? addLine(String line) {
    if (line.isEmpty) {
      if (_event.isEmpty && _data.isEmpty) return null;
      final frame = SseFrame(event: _event, data: _data.toString());
      _event = '';
      _data.clear();
      return frame;
    }
    if (line.startsWith(':')) return null;
    final colon = line.indexOf(':');
    if (colon < 0) return null;
    final field = line.substring(0, colon);
    var value = line.substring(colon + 1);
    if (value.startsWith(' ')) value = value.substring(1);
    if (field == 'event') {
      _event = value;
    } else if (field == 'data') {
      if (_data.isNotEmpty) _data.write('\n');
      _data.write(value);
    }
    return null;
  }
}

/// One web source the assistant used.
class SearchSource {
  const SearchSource({
    required this.title,
    required this.url,
    required this.snippet,
  });

  final String title;
  final String url;
  final String snippet;

  /// The host of the url, for the source row. Falls back to the raw url
  /// when the url does not parse.
  String get domain {
    final host = Uri.tryParse(url)?.host ?? '';
    return host.isEmpty ? url : host;
  }
}

/// One tool step: what the agent called and what it got back.
class AssistantToolStep {
  const AssistantToolStep({required this.name, required this.result});

  final String name;

  /// The tool output, clipped by the Hub. Empty while the call is running.
  final String result;
}

/// One event of an assistant turn.
sealed class AssistantEvent {
  const AssistantEvent();
}

/// The opening frame: which tools the agent may use and the sources the
/// search already produced.
final class AssistantMeta extends AssistantEvent {
  const AssistantMeta({
    required this.citations,
    required this.tools,
    required this.agent,
  });

  final List<SearchSource> citations;

  /// The full tool surface (web_search, web_fetch, skills, mcp, …).
  final List<String> tools;

  /// False when the Hub answered without an agent (no tools ran).
  final bool agent;
}

/// The agent started a tool call.
final class AssistantToolCall extends AssistantEvent {
  const AssistantToolCall({required this.name, required this.id});

  final String name;
  final String id;
}

/// The tool answered.
final class AssistantToolResult extends AssistantEvent {
  const AssistantToolResult({
    required this.name,
    required this.id,
    required this.result,
  });

  final String name;
  final String id;
  final String result;
}

/// A piece of the answer.
final class AssistantDelta extends AssistantEvent {
  const AssistantDelta(this.text);

  final String text;
}

/// The turn is over.
final class AssistantDone extends AssistantEvent {
  const AssistantDone({
    required this.answer,
    required this.citations,
    required this.steps,
  });

  final String answer;
  final List<SearchSource> citations;

  /// Every tool step of the turn, in order.
  ///
  /// The wire carries it, the phone does not show it: the assistant tab
  /// shows the result only. It stays parsed so the contract does not move
  /// when a client wants the process back.
  final List<AssistantToolStep> steps;
}

/// The turn failed.
final class AssistantError extends AssistantEvent {
  const AssistantError({required this.code, required this.message});

  final String code;
  final String message;
}

/// Turns one SSE frame into an event.
///
/// Returns null for an event name the client does not know: the Hub may add
/// frames, and an unknown one must not break the turn.
AssistantEvent? assistantEventFromFrame(SseFrame frame) {
  final data = _decodeObject(frame.data);
  switch (frame.event) {
    case 'meta':
      return AssistantMeta(
        citations: _sources(data['citations']),
        tools: _strings(data['tools']),
        agent: data['agent'] == true,
      );
    case 'tool_call':
      return AssistantToolCall(
        name: _string(data['name']),
        id: _string(data['id']),
      );
    case 'tool_result':
      return AssistantToolResult(
        name: _string(data['name']),
        id: _string(data['id']),
        result: _string(data['result']),
      );
    case 'delta':
      return AssistantDelta(_string(data['text']));
    case 'done':
      return AssistantDone(
        answer: _string(data['answer']),
        citations: _sources(data['citations']),
        steps: _steps(data['tool_events']),
      );
    case 'error':
      return AssistantError(
        code: _string(data['code']),
        message: _string(data['message']),
      );
    default:
      return null;
  }
}

Map<String, dynamic> _decodeObject(String raw) {
  if (raw.trim().isEmpty) return const <String, dynamic>{};
  try {
    final decoded = jsonDecode(raw);
    if (decoded is Map) return Map<String, dynamic>.from(decoded);
  } on Object {
    // A malformed frame is not worth failing the turn over.
  }
  return const <String, dynamic>{};
}

String _string(Object? value) => value?.toString().trim() ?? '';

List<String> _strings(Object? value) {
  if (value is! List) return const <String>[];
  return <String>[
    for (final item in value)
      if (item != null && item.toString().trim().isNotEmpty) item.toString().trim(),
  ];
}

List<SearchSource> _sources(Object? value) {
  if (value is! List) return const <SearchSource>[];
  final out = <SearchSource>[];
  for (final item in value) {
    if (item is! Map) continue;
    final url = _string(item['url']);
    if (url.isEmpty) continue;
    out.add(
      SearchSource(
        title: _string(item['title']),
        url: url,
        snippet: _string(item['snippet']),
      ),
    );
  }
  return out;
}

List<AssistantToolStep> _steps(Object? value) {
  if (value is! List) return const <AssistantToolStep>[];
  final out = <AssistantToolStep>[];
  for (final item in value) {
    if (item is! Map) continue;
    final name = _string(item['name']);
    if (name.isEmpty) continue;
    final detail = _string(item['detail']);
    // The Hub lists a call and its result as two entries with the same
    // name: one step, not two.
    if (out.isNotEmpty && out.last.name == name) {
      out[out.length - 1] = AssistantToolStep(name: name, result: detail);
      continue;
    }
    out.add(AssistantToolStep(name: name, result: detail));
  }
  return out;
}
