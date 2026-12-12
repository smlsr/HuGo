import 'dart:ui' show Color;

import 'package:hugo_ui/hugo_ui.dart';

import 'attention_state.dart';

/// Animation mode used when OS reduce-motion is disabled.
enum AttentionAnimationStyle {
  pulseFast,
  breathe,
  sweep,
  steady,
  none,
}

/// Token-mapped visual specification for one [AttentionState] under a
/// [HugoTokenSet] (`CR-009`, `D-052`).
final class AttentionVisualSpec {
  const AttentionVisualSpec({
    required this.state,
    required this.rimColor,
    required this.secondaryRimColor,
    required this.surfaceColor,
    required this.badgeForegroundColor,
    required this.animationStyle,
    required this.doubleStaticRing,
    required this.desaturateMark,
  });

  final AttentionState state;
  final Color rimColor;
  final Color secondaryRimColor;
  final Color surfaceColor;
  final Color badgeForegroundColor;
  final AttentionAnimationStyle animationStyle;
  final bool doubleStaticRing;
  final bool desaturateMark;

  /// Formats a [Color] as uppercase `#RRGGBB` hex string for SVG output.
  static String toHexRgb(Color color) {
    final r = (color.r * 255.0).round().clamp(0, 255);
    final g = (color.g * 255.0).round().clamp(0, 255);
    final b = (color.b * 255.0).round().clamp(0, 255);
    String hex(int v) => v.toRadixString(16).padLeft(2, '0').toUpperCase();
    return '#${hex(r)}${hex(g)}${hex(b)}';
  }

  /// Resolves visual tokens strictly from generated [HugoTokenSet] (`tokens.g.dart`).
  factory AttentionVisualSpec.resolve(
    AttentionState state, {
    HugoTokenSet? tokens,
    HugoThemeMode mode = HugoThemeMode.dark,
  }) {
    final t = tokens ?? HugoTokens.of(mode);
    switch (state) {
      case AttentionState.urgent:
        return AttentionVisualSpec(
          state: state,
          rimColor: t.statusError,
          secondaryRimColor: t.statusError,
          surfaceColor: t.statusErrorSurface,
          badgeForegroundColor: t.inkInverse,
          animationStyle: AttentionAnimationStyle.pulseFast,
          doubleStaticRing: true,
          desaturateMark: false,
        );
      case AttentionState.attentionNeeded:
        return AttentionVisualSpec(
          state: state,
          rimColor: t.statusWarn,
          secondaryRimColor: t.statusWarn,
          surfaceColor: t.statusWarnSurface,
          badgeForegroundColor: t.inkInverse,
          animationStyle: AttentionAnimationStyle.breathe,
          doubleStaticRing: false,
          desaturateMark: false,
        );
      case AttentionState.working:
        return AttentionVisualSpec(
          state: state,
          rimColor: t.statusInfo,
          secondaryRimColor: t.identitySky,
          surfaceColor: t.statusInfoSurface,
          badgeForegroundColor: t.inkInverse,
          animationStyle: AttentionAnimationStyle.sweep,
          doubleStaticRing: false,
          desaturateMark: false,
        );
      case AttentionState.idle:
        return AttentionVisualSpec(
          state: state,
          rimColor: t.identityTeal,
          secondaryRimColor: t.identityEmerald,
          surfaceColor: t.statusOkSurface,
          badgeForegroundColor: t.inkInverse,
          animationStyle: AttentionAnimationStyle.steady,
          doubleStaticRing: false,
          desaturateMark: false,
        );
      case AttentionState.offline:
        return AttentionVisualSpec(
          state: state,
          rimColor: t.statusIdle,
          secondaryRimColor: t.statusIdle,
          surfaceColor: t.statusIdleSurface,
          badgeForegroundColor: t.inkInverse,
          animationStyle: AttentionAnimationStyle.none,
          doubleStaticRing: false,
          desaturateMark: true,
        );
    }
  }
}
