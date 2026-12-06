import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/locale.dart';
import 'package:mobilebot/core/voice_engine.dart';

/// A timeout is the one failure the person cannot fix by trying again, so
/// it has to say what happened in their language — and without the
/// framework's "Bad state:" prefix, which is not an explanation.
void main() {
  test('模型加载超时：给用户看的是本地化文案', () {
    final message = VoiceTimeout(sharedL10n.voiceModelLoadTimeout).toString();

    expect(message, sharedL10n.voiceModelLoadTimeout);
    expect(message, isNotEmpty);
    expect(message, isNot(contains('Bad state')));
  });

  test('识别超时：给用户看的是本地化文案', () {
    final message = VoiceTimeout(sharedL10n.voiceTranscribeTimeout).toString();

    expect(message, sharedL10n.voiceTranscribeTimeout);
    expect(message, isNot(contains('Bad state')));
  });

  test('两个超时各有各的说法', () {
    expect(
      sharedL10n.voiceModelLoadTimeout,
      isNot(sharedL10n.voiceTranscribeTimeout),
    );
  });
}
