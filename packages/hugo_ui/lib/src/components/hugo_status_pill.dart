import 'package:flutter/widgets.dart';

import '../theme.dart';

/// Semantic status kinds paired with generated status tokens.
enum HugoStatusKind { ok, warn, error, info, idle }

/// Status pill that ALWAYS displays an explicit text label alongside a visual
/// indicator so status is never communicated by color alone (SCREENS.md).
class HugoStatusPill extends StatelessWidget {
  HugoStatusPill({
    super.key,
    required this.kind,
    required this.label,
    this.icon,
  }) : assert(
         label.trim().isNotEmpty,
         'HugoStatusPill requires a non-empty text label (status is never shown by color alone).',
       );

  final HugoStatusKind kind;
  final String label;
  final IconData? icon;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    final Color fg;
    final Color bg;
    switch (kind) {
      case HugoStatusKind.ok:
        fg = tokens.statusOk;
        bg = tokens.statusOkSurface;
      case HugoStatusKind.warn:
        fg = tokens.statusWarn;
        bg = tokens.statusWarnSurface;
      case HugoStatusKind.error:
        fg = tokens.statusError;
        bg = tokens.statusErrorSurface;
      case HugoStatusKind.info:
        fg = tokens.statusInfo;
        bg = tokens.statusInfoSurface;
      case HugoStatusKind.idle:
        fg = tokens.statusIdle;
        bg = tokens.statusIdleSurface;
    }

    return Semantics(
      label: 'Status: $label',
      child: DecoratedBox(
        decoration: BoxDecoration(
          color: bg,
          borderRadius: BorderRadius.circular(tokens.radiusPill),
          border: Border.all(
            color: hugo.isHighContrast ? fg : fg.withValues(alpha: 0.45),
            width: hugo.isHighContrast ? 1.5 : 1.0,
          ),
        ),
        child: Padding(
          padding: EdgeInsets.symmetric(
            horizontal: tokens.controlPaddingXSm + 2,
            vertical: 3,
          ),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              if (icon != null)
                Icon(icon, size: 12, color: fg)
              else
                Container(
                  width: 7,
                  height: 7,
                  decoration: BoxDecoration(color: fg, shape: BoxShape.circle),
                ),
              const SizedBox(width: 6),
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
            ],
          ),
        ),
      ),
    );
  }
}
