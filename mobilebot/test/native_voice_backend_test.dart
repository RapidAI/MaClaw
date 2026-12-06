import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/core/native_voice.dart';

void main() {
  tearDown(() {
    NativeVoice.debugBackendLabel = null;
  });

  test('the required exports stay frozen', () {
    // A phone that has not been updated still carries the old library: a new
    // export may be added to the library, never to this list.
    expect(NativeVoice.requiredExports, [
      'VoiceLastError',
      'VoiceFree',
      'VoiceLoadTTS',
      'VoiceUnloadTTS',
      'VoiceTTS',
      'VoiceLoadASR',
      'VoiceUnloadASR',
      'VoiceASR',
    ]);
    expect(NativeVoice.requiredExports, isNot(contains('VoiceASRBackend')));
    expect(NativeVoice.requiredExports, isNot(contains('VoiceTTSBackend')));
    expect(NativeVoice.requiredExports, isNot(contains('VoiceASRNPUState')));
  });

  test('the backend label is read when the library knows it', () {
    NativeVoice.debugBackendLabel = (symbol) => 'npu';
    expect(NativeVoice.asrBackend(), 'npu');
  });

  test('the voice label comes from its own export', () {
    // One seam covers both engines: the callback is asked for the symbol by
    // name, so the two labels never get mixed up.
    NativeVoice.debugBackendLabel = (symbol) =>
        symbol == 'VoiceTTSBackend' ? 'neon' : 'npu';
    expect(NativeVoice.ttsBackend(), 'neon');
    expect(NativeVoice.asrBackend(), 'npu');
  });

  test('an older library without the export answers nothing', () {
    // The symbol is missing: the lookup throws, and the app keeps working
    // with no fine-grained label.
    NativeVoice.debugBackendLabel = (symbol) =>
        throw ArgumentError('missing export VoiceASRBackend');
    expect(NativeVoice.asrBackend(), '');
    expect(NativeVoice.ttsBackend(), '');
  });

  test('the compile state comes from its own export', () {
    // The state is not a backend label: it says where the accelerator
    // compile is, so the two must not be read from the same symbol.
    NativeVoice.debugBackendLabel = (symbol) =>
        symbol == 'VoiceASRNPUState' ? 'compiling' : 'npu';
    expect(NativeVoice.asrNpuState(), 'compiling');
    expect(NativeVoice.asrBackend(), 'npu');
  });

  test('an older library without the state export answers nothing', () {
    NativeVoice.debugBackendLabel = (symbol) =>
        throw ArgumentError('missing export VoiceASRNPUState');
    expect(NativeVoice.asrNpuState(), '');
  });

  test('a platform without the library answers nothing', () {
    expect(NativeVoice.asrBackend(), '');
    expect(NativeVoice.ttsBackend(), '');
    expect(NativeVoice.asrNpuState(), '');
  });
}
