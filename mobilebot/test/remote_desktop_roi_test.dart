import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mobilebot/features/remote/remote_desktop_screen.dart';

void main() {
  group('MaClawGO remote desktop ROI geometry', () {
    test('computeImageDrawRect centers 16:9 desktop inside portrait screen', () {
      final draw = computeImageDrawRect(
        const Size(400, 800),
        const Size(3840, 2160),
      );
      expect(draw.width, closeTo(400, 0.01));
      expect(draw.height, closeTo(225, 0.01));
      expect(draw.left, closeTo(0, 0.01));
      expect(draw.top, closeTo(287.5, 0.01));
    });

    test('computeVisibleNormalizedCrop returns null below zoom threshold', () {
      final crop = computeVisibleNormalizedCrop(
        Matrix4.diagonal3Values(1.2, 1.2, 1.0),
        const Size(800, 450),
        const Size(3840, 2160),
      );
      expect(crop, isNull);
    });

    test('computeVisibleNormalizedCrop maps 2x top-left zoom with 8% margin', () {
      // 2x scale at origin on exact 16:9 stage -> visible [0..0.5] x [0..0.5],
      // plus 8% margin (0.04) -> [0..0.54] x [0..0.54].
      final crop = computeVisibleNormalizedCrop(
        Matrix4.diagonal3Values(2.0, 2.0, 1.0),
        const Size(800, 450),
        const Size(3840, 2160),
      );
      expect(crop, isNotNull);
      expect(crop!.left, closeTo(0.0, 0.001));
      expect(crop.top, closeTo(0.0, 0.001));
      expect(crop.right, closeTo(0.54, 0.001));
      expect(crop.bottom, closeTo(0.54, 0.001));
    });

    test('computeVisibleNormalizedCrop tracks panned 4x bottom-right region', () {
      // Scale 4x and translate so bottom-right quarter (600..800, 337.5..450) is visible.
      final m = Matrix4.identity()
        ..translateByDouble(-2400.0, -1350.0, 0.0, 1.0)
        ..scaleByDouble(4.0, 4.0, 1.0, 1.0);
      final crop = computeVisibleNormalizedCrop(
        m,
        const Size(800, 450),
        const Size(3840, 2160),
      );
      expect(crop, isNotNull);
      // Visible [0.75..1.0], expanded left by 0.25*0.08 = 0.02 -> 0.73..1.0.
      expect(crop!.left, closeTo(0.73, 0.001));
      expect(crop.top, closeTo(0.73, 0.001));
      expect(crop.right, closeTo(1.0, 0.001));
      expect(crop.bottom, closeTo(1.0, 0.001));
    });
  });
}
