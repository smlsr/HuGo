import 'package:material_ui/material_ui.dart';

import '../theme.dart';

/// Standard list row for roster entries, approvals inbox, routines, and settings.
class HugoListRow extends StatelessWidget {
  const HugoListRow({
    super.key,
    required this.title,
    this.subtitle,
    this.leading,
    this.trailing,
    this.selected = false,
    this.onTap,
    this.enabled = true,
  });

  final String title;
  final String? subtitle;
  final Widget? leading;
  final Widget? trailing;
  final bool selected;
  final VoidCallback? onTap;
  final bool enabled;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    final bg = selected ? tokens.fillSubtle : tokens.surfaceCard;
    final borderColor = selected
        ? hugo.accentColor
        : (hugo.isHighContrast ? tokens.fillBorderStrong : tokens.fillBorder);
    final borderWidth = hugo.isHighContrast || selected ? 1.5 : 1.0;

    return Semantics(
      button: onTap != null,
      selected: selected,
      enabled: enabled,
      label: subtitle != null ? '$title, $subtitle' : title,
      child: Material(
        color: bg,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(tokens.radiusLg),
          side: BorderSide(color: borderColor, width: borderWidth),
        ),
        child: InkWell(
          onTap: enabled ? onTap : null,
          borderRadius: BorderRadius.circular(tokens.radiusLg),
          hoverColor: tokens.fillControlHover.withValues(alpha: 0.3),
          child: ConstrainedBox(
            constraints: BoxConstraints(minHeight: tokens.controlTouchMin),
            child: Padding(
              padding: EdgeInsets.symmetric(
                horizontal: tokens.controlPaddingXMd,
                vertical: 10,
              ),
              child: Row(
                children: <Widget>[
                  if (selected) ...<Widget>[
                    Container(
                      width: 3,
                      height: 24,
                      decoration: BoxDecoration(
                        color: hugo.accentColor,
                        borderRadius: BorderRadius.circular(tokens.radiusPill),
                      ),
                    ),
                    const SizedBox(width: 10),
                  ],
                  if (leading != null) ...<Widget>[
                    leading!,
                    const SizedBox(width: 12),
                  ],
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      mainAxisSize: MainAxisSize.min,
                      children: <Widget>[
                        Text(
                          title,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: tokens.typeBodySize,
                            height:
                                tokens.typeBodyLineHeight / tokens.typeBodySize,
                            fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                            color: enabled ? tokens.inkPrimary : tokens.inkMuted,
                          ),
                        ),
                        if (subtitle != null && subtitle!.isNotEmpty) ...<Widget>[
                          const SizedBox(height: 2),
                          Text(
                            subtitle!,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(
                              fontSize: tokens.typeCaptionSize,
                              height:
                                  tokens.typeCaptionLineHeight /
                                  tokens.typeCaptionSize,
                              fontWeight: hugoFontWeight(
                                tokens.typeCaptionWeight,
                              ),
                              color: tokens.inkSecondary,
                            ),
                          ),
                        ],
                      ],
                    ),
                  ),
                  if (trailing != null) ...<Widget>[
                    const SizedBox(width: 12),
                    trailing!,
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
