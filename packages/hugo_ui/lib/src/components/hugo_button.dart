import 'package:material_ui/material_ui.dart';

import '../theme.dart';

/// Visual variant for [HugoButton].
enum HugoButtonVariant { primary, secondary, ghost, danger }

/// Size scale for [HugoButton], bound to generated control tokens.
enum HugoButtonSize { sm, md, lg }

/// Core interactive button styled strictly from generated HUGO tokens.
class HugoButton extends StatelessWidget {
  const HugoButton({
    super.key,
    required this.label,
    required this.onPressed,
    this.variant = HugoButtonVariant.primary,
    this.size = HugoButtonSize.md,
    this.leadingIcon,
    this.loading = false,
    this.semanticLabel,
  });

  final String label;
  final VoidCallback? onPressed;
  final HugoButtonVariant variant;
  final HugoButtonSize size;
  final IconData? leadingIcon;
  final bool loading;
  final String? semanticLabel;

  bool get _isEnabled => onPressed != null && !loading;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    final double height;
    final double padX;
    final double iconSize;
    switch (size) {
      case HugoButtonSize.sm:
        height = tokens.controlHeightSm;
        padX = tokens.controlPaddingXSm;
        iconSize = tokens.controlIconSm;
      case HugoButtonSize.md:
        height = tokens.controlHeightMd;
        padX = tokens.controlPaddingXMd;
        iconSize = tokens.controlIconSm;
      case HugoButtonSize.lg:
        height = tokens.controlHeightLg;
        padX = tokens.controlPaddingXLg;
        iconSize = tokens.controlIconMd;
    }

    final Color bg;
    final Color fg;
    final Color borderColor;
    switch (variant) {
      case HugoButtonVariant.primary:
        bg = hugo.accentColor;
        fg = tokens.inkInverse;
        borderColor = hugo.isHighContrast ? tokens.fillBorderStrong : hugo.accentColor;
      case HugoButtonVariant.secondary:
        bg = tokens.fillControl;
        fg = tokens.inkPrimary;
        borderColor = tokens.fillBorderStrong;
      case HugoButtonVariant.ghost:
        bg = const Color(0x00000000);
        fg = tokens.inkPrimary;
        borderColor = hugo.isHighContrast ? tokens.fillBorderStrong : const Color(0x00000000);
      case HugoButtonVariant.danger:
        bg = tokens.statusErrorSurface;
        fg = tokens.statusError;
        borderColor = tokens.statusError;
    }

    final effectiveBg = _isEnabled ? bg : tokens.fillMuted;
    final effectiveFg = _isEnabled ? fg : tokens.inkMuted;
    final effectiveBorder = _isEnabled ? borderColor : tokens.fillBorder;
    final borderWidth = hugo.isHighContrast ? 2.0 : 1.0;

    return Semantics(
      button: true,
      enabled: _isEnabled,
      label: semanticLabel ?? label,
      child: Material(
        color: effectiveBg,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(tokens.radiusMd),
          side: BorderSide(color: effectiveBorder, width: borderWidth),
        ),
        child: InkWell(
          onTap: _isEnabled ? onPressed : null,
          borderRadius: BorderRadius.circular(tokens.radiusMd),
          hoverColor: tokens.fillControlHover.withValues(alpha: 0.25),
          focusColor: tokens.inkFocusRing.withValues(alpha: 0.2),
          child: ConstrainedBox(
            constraints: BoxConstraints(minHeight: height),
            child: Padding(
              padding: EdgeInsets.symmetric(horizontal: padX, vertical: 4),
              child: Row(
                mainAxisSize: MainAxisSize.min,
                mainAxisAlignment: MainAxisAlignment.center,
                children: <Widget>[
                  if (loading) ...<Widget>[
                    SizedBox(
                      width: iconSize,
                      height: iconSize,
                      child: CircularProgressIndicator(
                        strokeWidth: 2,
                        valueColor: AlwaysStoppedAnimation<Color>(effectiveFg),
                      ),
                    ),
                    const SizedBox(width: 8),
                  ] else if (leadingIcon != null) ...<Widget>[
                    Icon(leadingIcon, size: iconSize, color: effectiveFg),
                    const SizedBox(width: 6),
                  ],
                  Text(
                    label,
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      height: tokens.typeBodyLineHeight / tokens.typeBodySize,
                      fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                      color: effectiveFg,
                    ),
                  ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}
