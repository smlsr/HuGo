import 'package:material_ui/material_ui.dart';

import '../theme.dart';

/// Filter and tag chip with optional selection state and delete action.
class HugoChip extends StatelessWidget {
  const HugoChip({
    super.key,
    required this.label,
    this.selected = false,
    this.icon,
    this.onTap,
    this.onDeleted,
    this.enabled = true,
  });

  final String label;
  final bool selected;
  final IconData? icon;
  final VoidCallback? onTap;
  final VoidCallback? onDeleted;
  final bool enabled;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    final bg = !enabled
        ? tokens.fillMuted
        : selected
        ? hugo.accentColor
        : tokens.fillControl;
    final fg = !enabled
        ? tokens.inkMuted
        : selected
        ? tokens.inkInverse
        : tokens.inkPrimary;
    final borderColor = !enabled
        ? tokens.fillBorder
        : selected
        ? (hugo.isHighContrast ? tokens.fillBorderStrong : hugo.accentColor)
        : tokens.fillBorderStrong;
    final borderWidth = hugo.isHighContrast ? 2.0 : 1.0;

    return Semantics(
      button: onTap != null,
      selected: selected,
      enabled: enabled,
      label: label,
      child: Material(
        color: bg,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(tokens.radiusSm),
          side: BorderSide(color: borderColor, width: borderWidth),
        ),
        child: InkWell(
          onTap: enabled ? onTap : null,
          borderRadius: BorderRadius.circular(tokens.radiusSm),
          child: ConstrainedBox(
            constraints: BoxConstraints(minHeight: tokens.controlHeightSm),
            child: Padding(
              padding: EdgeInsets.symmetric(
                horizontal: tokens.controlPaddingXSm,
                vertical: 4,
              ),
              child: Row(
                mainAxisSize: MainAxisSize.min,
                children: <Widget>[
                  if (icon != null) ...<Widget>[
                    Icon(icon, size: tokens.controlIconSm, color: fg),
                    const SizedBox(width: 6),
                  ],
                  Text(
                    label,
                    style: TextStyle(
                      fontSize: tokens.typeCaptionSize,
                      height:
                          tokens.typeCaptionLineHeight / tokens.typeCaptionSize,
                      fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                      color: fg,
                    ),
                  ),
                  if (onDeleted != null) ...<Widget>[
                    const SizedBox(width: 6),
                    GestureDetector(
                      onTap: enabled ? onDeleted : null,
                      child: Icon(
                        Icons.close,
                        size: tokens.controlIconSm,
                        color: fg,
                        semanticLabel: 'Remove $label',
                      ),
                    ),
                  ],
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}
