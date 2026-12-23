import 'package:flutter/material.dart';

import '../../l10n/gen/app_localizations.dart';
import 'bot_models.dart';

/// 与桌面 GUI botAppearance.ts 相同的调色板与形状集。
const botColors = [
  '#16a34a',
  '#2563eb',
  '#7c3aed',
  '#db2777',
  '#ea580c',
  '#ca8a04',
  '#0891b2',
  '#dc2626',
  '#4f46e5',
  '#475569',
];
const botShapes = ['blob', 'cloud', 'leaf', 'square', 'pill', 'circle'];

Color hexColor(String hex) {
  final value = int.tryParse(hex.replaceFirst('#', ''), radix: 16);
  return value == null ? Colors.grey : Color(0xFF000000 | value);
}

String botShapeLabel(String shape, AppLocalizations S) => switch (shape) {
  'blob' => S.shapeBlob,
  'cloud' => S.shapeCloud,
  'leaf' => S.shapeLeaf,
  'square' => S.shapeSquare,
  'pill' => S.shapePill,
  _ => S.shapeCircle,
};

/// Avatar honouring the bot's configured color/shape, falling back to a
/// deterministic palette color by id.
class BotAvatar extends StatelessWidget {
  final Bot bot;
  final double radius;

  /// showAttention draws a small badge dot at the top-right: 主 Bot 的星、
  /// 正在跑的活。只在头像右上角盖一个点，不占卡片宽度。
  final bool showAttention;

  /// Marks a bot that currently has an active run in flight: adds a crisp
  /// live ring around the avatar and highlights the corner dot.
  final bool running;

  const BotAvatar({
    super.key,
    required this.bot,
    this.radius = 20,
    this.showAttention = false,
    this.running = false,
  });

  static const _palette = [
    Color(0xFF5B8DEF),
    Color(0xFF7C5CD6),
    Color(0xFF3FA7A0),
    Color(0xFFD97B42),
    Color(0xFFC15B8F),
    Color(0xFF6AA84F),
    Color(0xFF4E79A7),
    Color(0xFFB85C38),
  ];

  Color _color() {
    if (bot.color.isNotEmpty) {
      final parsed = int.tryParse(bot.color.replaceFirst('#', ''), radix: 16);
      if (parsed != null) return Color(0xFF000000 | parsed);
    }
    return _palette[bot.id.hashCode.abs() % _palette.length];
  }

  @override
  Widget build(BuildContext context) {
    final avatar = _shape();
    final showDot = showAttention || running;
    final core = running
        ? Container(
            padding: const EdgeInsets.all(2),
            decoration: _runningRingDecoration(),
            child: avatar,
          )
        : avatar;
    if (!showDot) return core;
    return Stack(
      clipBehavior: Clip.none,
      children: [
        core,
        Positioned(
          right: -2,
          top: -2,
          child: Container(
            width: radius * 0.62,
            height: radius * 0.62,
            decoration: BoxDecoration(
              color: running
                  ? const Color(0xFF22C55E)
                  : const Color(0xFF3FA7A0),
              shape: BoxShape.circle,
              border: Border.all(
                color: Theme.of(context).colorScheme.surface,
                width: 1.6,
              ),
            ),
          ),
        ),
      ],
    );
  }

  BoxDecoration _runningRingDecoration() {
    final border = Border.all(
      color: const Color(0xFF22C55E).withValues(alpha: 0.78),
      width: 1.8,
    );
    switch (bot.shape) {
      case 'square':
        return BoxDecoration(
          borderRadius: BorderRadius.circular(radius * 0.52),
          border: border,
        );
      case 'pill':
        return BoxDecoration(
          borderRadius: BorderRadius.circular(radius + 2),
          border: border,
        );
      case 'leaf':
        return BoxDecoration(
          borderRadius: BorderRadius.only(
            topLeft: Radius.circular(radius + 2),
            topRight: Radius.circular(radius * 0.34),
            bottomRight: Radius.circular(radius + 2),
            bottomLeft: Radius.circular(radius * 0.34),
          ),
          border: border,
        );
      case 'blob':
        return BoxDecoration(
          borderRadius: BorderRadius.only(
            topLeft: Radius.circular(radius * 0.98),
            topRight: Radius.circular(radius * 0.62),
            bottomLeft: Radius.circular(radius * 0.66),
            bottomRight: Radius.circular(radius + 2),
          ),
          border: border,
        );
      default:
        return BoxDecoration(shape: BoxShape.circle, border: border);
    }
  }

  Widget _shape() {
    final label = Text(
      bot.initials,
      style: TextStyle(
        color: Colors.white,
        fontWeight: FontWeight.w600,
        fontSize: radius * 0.7,
        letterSpacing: -0.2,
      ),
    );
    final color = _color();
    final gradient = LinearGradient(
      begin: Alignment.topLeft,
      end: Alignment.bottomRight,
      colors: [
        Color.lerp(color, Colors.white, 0.12)!,
        color,
        Color.lerp(color, Colors.black, 0.14)!,
      ],
    );
    final size = radius * 2;
    switch (bot.shape) {
      case 'square':
        return Container(
          width: size,
          height: size,
          alignment: Alignment.center,
          decoration: BoxDecoration(
            gradient: gradient,
            borderRadius: BorderRadius.circular(radius * 0.48),
          ),
          child: label,
        );
      case 'pill':
        return Container(
          width: radius * 2.5,
          height: size,
          alignment: Alignment.center,
          decoration: BoxDecoration(
            gradient: gradient,
            borderRadius: BorderRadius.circular(radius),
          ),
          child: label,
        );
      case 'leaf':
        return Container(
          width: size,
          height: size,
          alignment: Alignment.center,
          decoration: BoxDecoration(
            gradient: gradient,
            borderRadius: BorderRadius.only(
              topLeft: Radius.circular(radius),
              topRight: Radius.circular(radius * 0.28),
              bottomRight: Radius.circular(radius),
              bottomLeft: Radius.circular(radius * 0.28),
            ),
          ),
          child: label,
        );
      case 'blob':
        return Container(
          width: size,
          height: size,
          alignment: Alignment.center,
          decoration: BoxDecoration(
            gradient: gradient,
            borderRadius: BorderRadius.only(
              topLeft: Radius.circular(radius * 0.95),
              topRight: Radius.circular(radius * 0.58),
              bottomLeft: Radius.circular(radius * 0.62),
              bottomRight: Radius.circular(radius * 0.98),
            ),
          ),
          child: label,
        );
      case 'cloud':
        return ClipPath(
          clipper: _CloudAvatarClipper(),
          child: Container(
            width: size,
            height: size,
            alignment: Alignment.center,
            decoration: BoxDecoration(gradient: gradient),
            child: label,
          ),
        );
      default:
        return Container(
          width: size,
          height: size,
          alignment: Alignment.center,
          decoration: BoxDecoration(
            gradient: gradient,
            shape: BoxShape.circle,
          ),
          child: label,
        );
    }
  }
}

/// Soft four-lobe cloud silhouette mirroring the desktop GUI cloud avatar.
class _CloudAvatarClipper extends CustomClipper<Path> {
  @override
  Path getClip(Size size) {
    final w = size.width;
    final h = size.height;
    final path = Path()
      ..addOval(Rect.fromCircle(center: Offset(w * 0.50, h * 0.34), radius: w * 0.30))
      ..addOval(Rect.fromCircle(center: Offset(w * 0.30, h * 0.56), radius: w * 0.28))
      ..addOval(Rect.fromCircle(center: Offset(w * 0.70, h * 0.56), radius: w * 0.28))
      ..addOval(Rect.fromCircle(center: Offset(w * 0.50, h * 0.66), radius: w * 0.30));
    return path;
  }

  @override
  bool shouldReclip(covariant CustomClipper<Path> oldClipper) => false;
}

Color runStatusColor(String status) => switch (status.toLowerCase()) {
  'running' || 'accepted' || 'pending' => const Color(0xFF3FA7A0),
  'paused' => const Color(0xFFD97B42),
  'waiting_for_user' || 'waiting' => const Color(0xFFC15B8F),
  'failed' || 'error' => const Color(0xFFD64545),
  'done' || 'finished' || 'completed' => const Color(0xFF6AA84F),
  _ => Colors.grey,
};
