import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

/// Professional cobalt-slate workbench palette for MaClaw Mobile.
///
/// Combines Doubao-inspired clean conversational canvas clarity with
/// WorkBuddy / desktop-grade visual hierarchy: crisp neutral surfaces,
/// hairline borders, vibrant cobalt primary emphasis, low-saturation emerald
/// success, and strict WCAG AA contrast across light and dark modes.
abstract final class MaClawColors {
  static const Color brand = Color(0xFF2563EB);
  static const Color brandDeep = Color(0xFF1D4ED8);
  static const Color brandBright = Color(0xFF60A5FA);

  static const Color success = Color(0xFF0F766E);
  static const Color successBright = Color(0xFF5EEAD4);

  static const Color lightScaffold = Color(0xFFF5F7FA);
  static const Color lightSurface = Color(0xFFF9FAFC);
  static const Color lightCard = Color(0xFFFFFFFF);
  static const Color lightBorder = Color(0xFFE5EAF1);
  static const Color lightInk = Color(0xFF0F172A);
  static const Color lightMuted = Color(0xFF64748B);

  // Dark hierarchy: scaffold (lowest) → surface → card → elevated panel.
  // Muted text kept ≥ ~4.5:1 on scaffold for WCAG AA body readability.
  static const Color darkScaffold = Color(0xFF0B0F17);
  static const Color darkSurface = Color(0xFF111827);
  static const Color darkCard = Color(0xFF161F2E);
  static const Color darkElevated = Color(0xFF1E293B);
  static const Color darkBorder = Color(0xFF273449);
  static const Color darkInk = Color(0xFFF1F5F9);
  static const Color darkMuted = Color(0xFF94A3B8);
  static const Color darkInputFill = Color(0xFF0F172A);

  static const double radiusSm = 10;
  static const double radiusMd = 14;
  static const double radiusLg = 18;
  static const double radiusXl = 24;
  static const double spaceXs = 4;
  static const double spaceSm = 8;
  static const double spaceMd = 12;
  static const double spaceLg = 16;
  static const double spaceXl = 20;
  static const double spaceXxl = 28;
}

ThemeData buildMaClawTheme(Brightness brightness) {
  final dark = brightness == Brightness.dark;
  final scheme = ColorScheme.fromSeed(
    seedColor: MaClawColors.brand,
    brightness: brightness,
  ).copyWith(
    primary: dark ? MaClawColors.brandBright : MaClawColors.brand,
    onPrimary: dark ? const Color(0xFF082047) : Colors.white,
    primaryContainer:
        dark ? const Color(0xFF172B4D) : const Color(0xFFE8F0FE),
    onPrimaryContainer:
        dark ? const Color(0xFFDBEAFE) : const Color(0xFF1E40AF),
    secondary: dark ? MaClawColors.successBright : MaClawColors.success,
    onSecondary: dark ? const Color(0xFF042F2E) : Colors.white,
    secondaryContainer:
        dark ? const Color(0xFF133834) : const Color(0xFFCCFBF1),
    onSecondaryContainer:
        dark ? const Color(0xFFCCFBF1) : const Color(0xFF115E59),
    tertiary: dark ? const Color(0xFFFBBF24) : const Color(0xFFB45309),
    onTertiary: dark ? const Color(0xFF451A03) : Colors.white,
    tertiaryContainer:
        dark ? const Color(0xFF3D2A0D) : const Color(0xFFFEF3C7),
    onTertiaryContainer:
        dark ? const Color(0xFFFDE68A) : const Color(0xFF78350F),
    surface: dark ? MaClawColors.darkSurface : MaClawColors.lightSurface,
    onSurface: dark ? MaClawColors.darkInk : MaClawColors.lightInk,
    onSurfaceVariant: dark ? MaClawColors.darkMuted : MaClawColors.lightMuted,
    surfaceContainerLowest:
        dark ? MaClawColors.darkScaffold : MaClawColors.lightScaffold,
    surfaceContainerLow:
        dark ? const Color(0xFF131B29) : const Color(0xFFF1F5F9),
    surfaceContainer:
        dark ? MaClawColors.darkElevated : const Color(0xFFEDF2F7),
    surfaceContainerHigh:
        dark ? const Color(0xFF233044) : const Color(0xFFE2E8F0),
    surfaceContainerHighest:
        dark ? const Color(0xFF29374E) : const Color(0xFFDCE3ED),
    outline: dark ? const Color(0xFF475569) : const Color(0xFFCBD5E1),
    outlineVariant:
        dark ? MaClawColors.darkBorder : MaClawColors.lightBorder,
    error: dark ? const Color(0xFFFCA5A5) : const Color(0xFFDC2626),
    onError: dark ? const Color(0xFF450A0A) : Colors.white,
    errorContainer:
        dark ? const Color(0xFF451417) : const Color(0xFFFEE2E2),
    onErrorContainer:
        dark ? const Color(0xFFFECACA) : const Color(0xFF991B1B),
  );

  final scaffold =
      dark ? MaClawColors.darkScaffold : MaClawColors.lightScaffold;
  final cardColor = dark ? MaClawColors.darkCard : MaClawColors.lightCard;
  final borderColor =
      dark ? MaClawColors.darkBorder : MaClawColors.lightBorder;

  final textTheme = _buildTextTheme(brightness, scheme);

  return ThemeData(
    useMaterial3: true,
    brightness: brightness,
    colorScheme: scheme,
    scaffoldBackgroundColor: scaffold,
    canvasColor: scaffold,
    fontFamily: 'Roboto',
    visualDensity: VisualDensity.standard,
    materialTapTargetSize: MaterialTapTargetSize.padded,
    splashFactory: InkRipple.splashFactory,
    textTheme: textTheme,
    primaryTextTheme: textTheme,
    dividerTheme: DividerThemeData(
      color: borderColor,
      thickness: 0.8,
      space: 1,
    ),
    cardTheme: CardThemeData(
      elevation: 0,
      shadowColor: Colors.transparent,
      surfaceTintColor: Colors.transparent,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(MaClawColors.radiusMd),
        side: BorderSide(color: borderColor, width: 0.85),
      ),
      color: cardColor,
      margin: EdgeInsets.zero,
      clipBehavior: Clip.antiAlias,
    ),
    drawerTheme: DrawerThemeData(
      backgroundColor: cardColor,
      surfaceTintColor: Colors.transparent,
      elevation: 4,
      shape: const RoundedRectangleBorder(
        borderRadius: BorderRadius.horizontal(
          right: Radius.circular(MaClawColors.radiusLg),
        ),
      ),
    ),
    appBarTheme: AppBarTheme(
      elevation: 0,
      scrolledUnderElevation: 0,
      centerTitle: false,
      backgroundColor: scaffold,
      foregroundColor: scheme.onSurface,
      surfaceTintColor: Colors.transparent,
      titleTextStyle: textTheme.titleLarge?.copyWith(
        fontWeight: FontWeight.w600,
        color: scheme.onSurface,
      ),
      systemOverlayStyle:
          dark ? SystemUiOverlayStyle.light : SystemUiOverlayStyle.dark,
    ),
    navigationBarTheme: NavigationBarThemeData(
      height: 62,
      elevation: 0,
      backgroundColor: cardColor,
      surfaceTintColor: Colors.transparent,
      shadowColor: Colors.transparent,
      indicatorColor: scheme.primaryContainer,
      indicatorShape: const StadiumBorder(),
      labelBehavior: NavigationDestinationLabelBehavior.alwaysShow,
      iconTheme: WidgetStateProperty.resolveWith((states) {
        final selected = states.contains(WidgetState.selected);
        return IconThemeData(
          size: 21,
          color: selected ? scheme.primary : scheme.onSurfaceVariant,
        );
      }),
      labelTextStyle: WidgetStateProperty.resolveWith((states) {
        final selected = states.contains(WidgetState.selected);
        return textTheme.labelSmall?.copyWith(
          fontSize: 11,
          fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
          color: selected ? scheme.primary : scheme.onSurfaceVariant,
          letterSpacing: 0,
        );
      }),
    ),
    inputDecorationTheme: InputDecorationTheme(
      filled: true,
      fillColor: dark ? MaClawColors.darkInputFill : Colors.white,
      contentPadding: const EdgeInsets.symmetric(horizontal: 14, vertical: 13),
      border: OutlineInputBorder(
        borderRadius: BorderRadius.circular(12),
        borderSide: BorderSide(color: borderColor),
      ),
      enabledBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(12),
        borderSide: BorderSide(color: borderColor),
      ),
      focusedBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(12),
        borderSide: BorderSide(color: scheme.primary, width: 1.5),
      ),
      errorBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(12),
        borderSide: BorderSide(color: scheme.error),
      ),
      focusedErrorBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(12),
        borderSide: BorderSide(color: scheme.error, width: 1.5),
      ),
      labelStyle: textTheme.bodyMedium?.copyWith(
        color: scheme.onSurfaceVariant,
      ),
      hintStyle: textTheme.bodyMedium?.copyWith(
        color: scheme.onSurfaceVariant.withValues(alpha: 0.78),
      ),
      helperStyle: textTheme.bodySmall?.copyWith(
        color: scheme.onSurfaceVariant,
      ),
      prefixIconColor: scheme.onSurfaceVariant,
      suffixIconColor: scheme.onSurfaceVariant,
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: FilledButton.styleFrom(
        elevation: 0,
        minimumSize: const Size(48, 44),
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 11),
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(12),
        ),
        textStyle: textTheme.labelLarge?.copyWith(fontWeight: FontWeight.w600),
      ),
    ),
    outlinedButtonTheme: OutlinedButtonThemeData(
      style: OutlinedButton.styleFrom(
        minimumSize: const Size(48, 44),
        padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 11),
        side: BorderSide(color: borderColor),
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(12),
        ),
        foregroundColor: scheme.onSurface,
        textStyle: textTheme.labelLarge?.copyWith(fontWeight: FontWeight.w600),
      ),
    ),
    textButtonTheme: TextButtonThemeData(
      style: TextButton.styleFrom(
        minimumSize: const Size(38, 38),
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
        foregroundColor: scheme.primary,
        textStyle: textTheme.labelLarge?.copyWith(fontWeight: FontWeight.w600),
      ),
    ),
    iconButtonTheme: IconButtonThemeData(
      style: IconButton.styleFrom(
        minimumSize: const Size(40, 40),
        foregroundColor: scheme.onSurfaceVariant,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(10),
        ),
      ),
    ),
    chipTheme: ChipThemeData(
      backgroundColor:
          dark ? MaClawColors.darkElevated : const Color(0xFFF1F5F9),
      selectedColor: scheme.primaryContainer,
      disabledColor: scheme.surfaceContainerHighest,
      secondarySelectedColor: scheme.primaryContainer,
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
      labelPadding: const EdgeInsets.symmetric(horizontal: 4),
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(20),
        side: BorderSide(color: borderColor, width: 0.8),
      ),
      side: BorderSide(color: borderColor, width: 0.8),
      labelStyle: textTheme.labelMedium?.copyWith(
        color: scheme.onSurface,
        fontWeight: FontWeight.w500,
      ),
      secondaryLabelStyle: textTheme.labelMedium?.copyWith(
        color: scheme.onPrimaryContainer,
        fontWeight: FontWeight.w600,
      ),
      iconTheme: IconThemeData(size: 16, color: scheme.primary),
      showCheckmark: false,
      elevation: 0,
      pressElevation: 0,
    ),
    snackBarTheme: SnackBarThemeData(
      behavior: SnackBarBehavior.floating,
      elevation: 2,
      backgroundColor: dark ? const Color(0xFF1E293B) : const Color(0xFF0F172A),
      contentTextStyle: textTheme.bodyMedium?.copyWith(
        color: Colors.white,
        height: 1.35,
      ),
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(12),
      ),
      insetPadding: const EdgeInsets.fromLTRB(16, 8, 16, 16),
      actionTextColor: MaClawColors.brandBright,
    ),
    dialogTheme: DialogThemeData(
      backgroundColor: cardColor,
      surfaceTintColor: Colors.transparent,
      elevation: 2,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(MaClawColors.radiusLg),
      ),
      titleTextStyle: textTheme.titleLarge?.copyWith(
        fontWeight: FontWeight.w600,
        color: scheme.onSurface,
      ),
      contentTextStyle: textTheme.bodyMedium?.copyWith(
        color: scheme.onSurfaceVariant,
        height: 1.45,
      ),
    ),
    bottomSheetTheme: BottomSheetThemeData(
      backgroundColor: cardColor,
      surfaceTintColor: Colors.transparent,
      elevation: 2,
      showDragHandle: true,
      dragHandleColor: scheme.outlineVariant,
      shape: const RoundedRectangleBorder(
        borderRadius: BorderRadius.vertical(
          top: Radius.circular(MaClawColors.radiusLg),
        ),
      ),
      clipBehavior: Clip.antiAlias,
    ),
    listTileTheme: ListTileThemeData(
      iconColor: scheme.onSurfaceVariant,
      contentPadding: const EdgeInsets.symmetric(horizontal: 4),
      dense: false,
      titleTextStyle: textTheme.titleSmall?.copyWith(
        color: scheme.onSurface,
        fontWeight: FontWeight.w600,
      ),
      subtitleTextStyle: textTheme.bodySmall?.copyWith(
        color: scheme.onSurfaceVariant,
        height: 1.35,
      ),
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(10),
      ),
    ),
    progressIndicatorTheme: ProgressIndicatorThemeData(
      color: scheme.primary,
      linearTrackColor: scheme.surfaceContainerHighest,
      circularTrackColor: scheme.surfaceContainerHighest,
    ),
    floatingActionButtonTheme: FloatingActionButtonThemeData(
      backgroundColor: scheme.primary,
      foregroundColor: scheme.onPrimary,
      elevation: 1,
      focusElevation: 2,
      hoverElevation: 2,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(14),
      ),
    ),
    badgeTheme: BadgeThemeData(
      backgroundColor: scheme.primary,
      textColor: scheme.onPrimary,
      smallSize: 8,
      largeSize: 16,
    ),
    tooltipTheme: TooltipThemeData(
      waitDuration: const Duration(milliseconds: 400),
      decoration: BoxDecoration(
        color: dark ? const Color(0xFF1E293B) : const Color(0xFF0F172A),
        borderRadius: BorderRadius.circular(8),
      ),
      textStyle: textTheme.bodySmall?.copyWith(color: Colors.white),
    ),
    pageTransitionsTheme: const PageTransitionsTheme(
      builders: {
        TargetPlatform.android: FadeUpwardsPageTransitionsBuilder(),
        TargetPlatform.iOS: CupertinoPageTransitionsBuilder(),
        TargetPlatform.windows: FadeUpwardsPageTransitionsBuilder(),
        TargetPlatform.macOS: CupertinoPageTransitionsBuilder(),
        TargetPlatform.linux: FadeUpwardsPageTransitionsBuilder(),
      },
    ),
  );
}

TextTheme _buildTextTheme(Brightness brightness, ColorScheme scheme) {
  final base = brightness == Brightness.dark
      ? Typography.material2021(platform: TargetPlatform.android).white
      : Typography.material2021(platform: TargetPlatform.android).black;

  TextStyle tune(
    TextStyle? style, {
    FontWeight weight = FontWeight.w400,
    double? letterSpacing,
    double height = 1.35,
  }) {
    return (style ?? const TextStyle()).copyWith(
      fontWeight: weight,
      letterSpacing: letterSpacing,
      height: height,
      color: scheme.onSurface,
    );
  }

  return base.copyWith(
    displaySmall: tune(
      base.displaySmall,
      weight: FontWeight.w700,
      letterSpacing: -0.02,
      height: 1.2,
    ),
    headlineLarge: tune(
      base.headlineLarge,
      weight: FontWeight.w700,
      letterSpacing: -0.02,
      height: 1.22,
    ),
    headlineMedium: tune(
      base.headlineMedium,
      weight: FontWeight.w700,
      letterSpacing: -0.015,
      height: 1.25,
    ),
    headlineSmall: tune(
      base.headlineSmall,
      weight: FontWeight.w700,
      letterSpacing: -0.01,
      height: 1.26,
    ),
    titleLarge: tune(
      base.titleLarge,
      weight: FontWeight.w600,
      height: 1.28,
    ),
    titleMedium: tune(
      base.titleMedium,
      weight: FontWeight.w600,
      height: 1.3,
    ),
    titleSmall: tune(
      base.titleSmall,
      weight: FontWeight.w600,
      height: 1.3,
    ),
    bodyLarge: tune(base.bodyLarge, height: 1.5),
    bodyMedium: tune(base.bodyMedium, height: 1.48),
    bodySmall: tune(
      base.bodySmall,
      height: 1.4,
    ).copyWith(color: scheme.onSurfaceVariant),
    labelLarge: tune(base.labelLarge, weight: FontWeight.w600, height: 1.2),
    labelMedium: tune(base.labelMedium, weight: FontWeight.w500, height: 1.2),
    labelSmall: tune(
      base.labelSmall,
      weight: FontWeight.w500,
      height: 1.2,
    ).copyWith(color: scheme.onSurfaceVariant),
  );
}
