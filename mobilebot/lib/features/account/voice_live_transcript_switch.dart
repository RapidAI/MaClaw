/// 「实时转写」开关 —— 说话时，识别出的文字实时显示在助手的聊天里。
///
/// 单独一个组件（而不是写死在设置页里）：这一行要能被单独测，也要和设置页
/// 里其它开关长得一样。
library;

import 'package:flutter/material.dart';

import '../../core/locale.dart';

class VoiceLiveTranscriptSwitch extends StatelessWidget {
  /// Whether the live transcript is on.
  final bool value;

  /// Null while the sheet is busy.
  final ValueChanged<bool>? onChanged;

  const VoiceLiveTranscriptSwitch({
    super.key,
    required this.value,
    this.onChanged,
  });

  @override
  Widget build(BuildContext context) {
    return SwitchListTile(
      key: const ValueKey('vs-live-transcript'),
      value: value,
      onChanged: onChanged,
      title: Text(context.S.vsLiveTranscript),
      subtitle: Text(context.S.vsLiveTranscriptHint),
      contentPadding: EdgeInsets.zero,
      dense: true,
    );
  }
}
