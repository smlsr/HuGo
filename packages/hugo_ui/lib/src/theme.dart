import 'package:material_ui/material_ui.dart';

import 'tokens.g.dart';

/// Normative per-bot accent hues from generated identity tokens.
/// Per DESIGN.md §18.7, bot identity colors are the only hues in app chrome.
enum HugoBotAccent {
  teal,
  indigo,
  emerald,
  sky,
  violet,
  amber,
  coral,
  rose;

  /// Resolves this bot accent to its theme-specific generated color token.
  Color resolve(HugoTokenSet tokens) {
    switch (this) {
      case HugoBotAccent.teal:
        return tokens.identityTeal;
      case HugoBotAccent.indigo:
        return tokens.identityIndigo;
      case HugoBotAccent.emerald:
        return tokens.identityEmerald;
      case HugoBotAccent.sky:
        return tokens.identitySky;
      case HugoBotAccent.violet:
        return tokens.identityViolet;
      case HugoBotAccent.amber:
        return tokens.identityAmber;
      case HugoBotAccent.coral:
        return tokens.identityCoral;
      case HugoBotAccent.rose:
        return tokens.identityRose;
    }
  }
}

/// Maps integer font weights from generated tokens onto Flutter [FontWeight].
FontWeight hugoFontWeight(int weight) {
  switch (weight) {
    case 100:
      return FontWeight.w100;
    case 200:
      return FontWeight.w200;
    case 300:
      return FontWeight.w300;
    case 400:
      return FontWeight.w400;
    case 500:
      return FontWeight.w500;
    case 600:
      return FontWeight.w600;
    case 700:
      return FontWeight.w700;
    case 800:
      return FontWeight.w800;
    case 900:
      return FontWeight.w900;
    default:
      return FontWeight.w400;
  }
}

/// Theme extension carrying resolved [HugoTokenSet] and per-bot accent color.
@immutable
class HugoThemeExtension extends ThemeExtension<HugoThemeExtension> {
  const HugoThemeExtension({
    required this.mode,
    required this.tokens,
    required this.botAccent,
    required this.accentColor,
  });

  factory HugoThemeExtension.fromMode(
    HugoThemeMode mode, {
    HugoBotAccent botAccent = HugoBotAccent.teal,
    Color? accentOverride,
  }) {
    final tokens = HugoTokens.of(mode);
    return HugoThemeExtension(
      mode: mode,
      tokens: tokens,
      botAccent: botAccent,
      accentColor: accentOverride ?? botAccent.resolve(tokens),
    );
  }

  final HugoThemeMode mode;
  final HugoTokenSet tokens;
  final HugoBotAccent botAccent;
  final Color accentColor;

  bool get isHighContrast => mode == HugoThemeMode.highContrast;
  bool get isLight => mode == HugoThemeMode.light;
  bool get isDark => mode == HugoThemeMode.dark;

  @override
  HugoThemeExtension copyWith({
    HugoThemeMode? mode,
    HugoTokenSet? tokens,
    HugoBotAccent? botAccent,
    Color? accentColor,
  }) {
    final nextMode = mode ?? this.mode;
    final nextTokens = tokens ?? (mode != null ? HugoTokens.of(mode) : this.tokens);
    final nextBotAccent = botAccent ?? this.botAccent;
    final nextAccent =
        accentColor ??
        (botAccent != null || mode != null
            ? nextBotAccent.resolve(nextTokens)
            : this.accentColor);
    return HugoThemeExtension(
      mode: nextMode,
      tokens: nextTokens,
      botAccent: nextBotAccent,
      accentColor: nextAccent,
    );
  }

  @override
  HugoThemeExtension lerp(ThemeExtension<HugoThemeExtension>? other, double t) {
    if (other is! HugoThemeExtension) {
      return this;
    }
    return HugoThemeExtension(
      mode: t < 0.5 ? mode : other.mode,
      tokens: t < 0.5 ? tokens : other.tokens,
      botAccent: t < 0.5 ? botAccent : other.botAccent,
      accentColor: Color.lerp(accentColor, other.accentColor, t) ?? accentColor,
    );
  }
}

/// Factory for HUGO Flutter [ThemeData] built directly from generated tokens.
abstract final class HugoTheme {
  static ThemeData build({
    HugoThemeMode mode = HugoThemeMode.dark,
    HugoBotAccent botAccent = HugoBotAccent.teal,
    Color? accentOverride,
  }) {
    final ext = HugoThemeExtension.fromMode(
      mode,
      botAccent: botAccent,
      accentOverride: accentOverride,
    );
    final tokens = ext.tokens;
    final accent = ext.accentColor;
    final brightness =
        mode == HugoThemeMode.light ? Brightness.light : Brightness.dark;

    final colorScheme = ColorScheme(
      brightness: brightness,
      primary: accent,
      onPrimary: tokens.inkInverse,
      secondary: tokens.fillControlActive,
      onSecondary: tokens.inkPrimary,
      error: tokens.statusError,
      onError: tokens.inkInverse,
      surface: tokens.surfaceCard,
      onSurface: tokens.inkPrimary,
      onSurfaceVariant: tokens.inkSecondary,
      outline: tokens.fillBorder,
      outlineVariant: tokens.fillBorderStrong,
      surfaceContainerLowest: tokens.surfaceCanvas,
      surfaceContainerLow: tokens.surfaceSidebar,
      surfaceContainer: tokens.surfaceCard,
      surfaceContainerHigh: tokens.surfaceElevated,
      surfaceContainerHighest: tokens.fillSubtle,
      scrim: tokens.surfaceOverlay,
    );

    final primaryFont = tokens.typeFontSans.split(',').first.trim();
    final textTheme = TextTheme(
      displaySmall: TextStyle(
        fontFamily: primaryFont,
        fontSize: tokens.typeDisplaySize,
        height: tokens.typeDisplayLineHeight / tokens.typeDisplaySize,
        fontWeight: hugoFontWeight(tokens.typeDisplayWeight),
        color: tokens.inkPrimary,
      ),
      headlineSmall: TextStyle(
        fontFamily: primaryFont,
        fontSize: tokens.typeHeadingSize,
        height: tokens.typeHeadingLineHeight / tokens.typeHeadingSize,
        fontWeight: hugoFontWeight(tokens.typeHeadingWeight),
        color: tokens.inkPrimary,
      ),
      titleMedium: TextStyle(
        fontFamily: primaryFont,
        fontSize: tokens.typeTitleSize,
        height: tokens.typeTitleLineHeight / tokens.typeTitleSize,
        fontWeight: hugoFontWeight(tokens.typeTitleWeight),
        color: tokens.inkPrimary,
      ),
      bodyMedium: TextStyle(
        fontFamily: primaryFont,
        fontSize: tokens.typeBodySize,
        height: tokens.typeBodyLineHeight / tokens.typeBodySize,
        fontWeight: hugoFontWeight(tokens.typeBodyWeight),
        color: tokens.inkPrimary,
      ),
      bodySmall: TextStyle(
        fontFamily: primaryFont,
        fontSize: tokens.typeCaptionSize,
        height: tokens.typeCaptionLineHeight / tokens.typeCaptionSize,
        fontWeight: hugoFontWeight(tokens.typeCaptionWeight),
        color: tokens.inkSecondary,
      ),
      labelMedium: TextStyle(
        fontFamily: primaryFont,
        fontSize: tokens.typeCaptionSize,
        height: tokens.typeCaptionLineHeight / tokens.typeCaptionSize,
        fontWeight: hugoFontWeight(tokens.typeTitleWeight),
        color: tokens.inkPrimary,
      ),
    );

    return ThemeData(
      useMaterial3: true,
      brightness: brightness,
      colorScheme: colorScheme,
      scaffoldBackgroundColor: tokens.surfaceCanvas,
      canvasColor: tokens.surfaceSidebar,
      cardColor: tokens.surfaceCard,
      dividerColor: tokens.fillBorder,
      focusColor: tokens.inkFocusRing,
      hoverColor: tokens.fillControlHover,
      highlightColor: tokens.fillControlActive,
      textTheme: textTheme,
      fontFamily: primaryFont,
      extensions: <ThemeExtension<dynamic>>[ext],
    );
  }

  static ThemeData dark({
    HugoBotAccent botAccent = HugoBotAccent.teal,
    Color? accentOverride,
  }) =>
      build(
        mode: HugoThemeMode.dark,
        botAccent: botAccent,
        accentOverride: accentOverride,
      );

  static ThemeData light({
    HugoBotAccent botAccent = HugoBotAccent.teal,
    Color? accentOverride,
  }) =>
      build(
        mode: HugoThemeMode.light,
        botAccent: botAccent,
        accentOverride: accentOverride,
      );

  static ThemeData highContrast({
    HugoBotAccent botAccent = HugoBotAccent.teal,
    Color? accentOverride,
  }) =>
      build(
        mode: HugoThemeMode.highContrast,
        botAccent: botAccent,
        accentOverride: accentOverride,
      );

  static HugoThemeExtension of(BuildContext context) {
    return Theme.of(context).extension<HugoThemeExtension>() ??
        HugoThemeExtension.fromMode(HugoThemeMode.dark);
  }
}

/// Convenience accessors for reading HUGO theme tokens from [BuildContext].
extension HugoThemeContext on BuildContext {
  HugoThemeExtension get hugoTheme => HugoTheme.of(this);
  HugoTokenSet get hugoTokens => HugoTheme.of(this).tokens;
}
