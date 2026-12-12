import 'package:material_ui/material_ui.dart';

import '../theme.dart';
import 'hugo_button.dart';
import 'hugo_status_pill.dart';

/// Transient notification toast pairing a labeled [HugoStatusPill] with
/// message copy, optional action button, and dismiss affordance.
class HugoToast extends StatelessWidget {
  const HugoToast({
    super.key,
    required this.kind,
    required this.statusLabel,
    required this.message,
    this.actionLabel,
    this.onAction,
    this.onDismiss,
  });

  final HugoStatusKind kind;
  final String statusLabel;
  final String message;
  final String? actionLabel;
  final VoidCallback? onAction;
  final VoidCallback? onDismiss;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    final Color stripeColor;
    switch (kind) {
      case HugoStatusKind.ok:
        stripeColor = tokens.statusOk;
      case HugoStatusKind.warn:
        stripeColor = tokens.statusWarn;
      case HugoStatusKind.error:
        stripeColor = tokens.statusError;
      case HugoStatusKind.info:
        stripeColor = tokens.statusInfo;
      case HugoStatusKind.idle:
        stripeColor = tokens.statusIdle;
    }

    return Semantics(
      liveRegion: true,
      label: '$statusLabel: $message',
      child: Material(
        color: tokens.surfaceElevated,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(tokens.radiusLg),
          side: BorderSide(
            color: hugo.isHighContrast ? stripeColor : tokens.fillBorderStrong,
            width: hugo.isHighContrast ? 2.0 : 1.0,
          ),
        ),
        child: Padding(
          padding: EdgeInsets.symmetric(
            horizontal: tokens.controlPaddingXMd,
            vertical: 10,
          ),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              Container(
                width: 4,
                height: 28,
                decoration: BoxDecoration(
                  color: stripeColor,
                  borderRadius: BorderRadius.circular(tokens.radiusPill),
                ),
              ),
              const SizedBox(width: 10),
              HugoStatusPill(kind: kind, label: statusLabel),
              const SizedBox(width: 10),
              Flexible(
                child: Text(
                  message,
                  style: TextStyle(
                    fontSize: tokens.typeBodySize,
                    height: tokens.typeBodyLineHeight / tokens.typeBodySize,
                    fontWeight: hugoFontWeight(tokens.typeBodyWeight),
                    color: tokens.inkPrimary,
                  ),
                ),
              ),
              if (actionLabel != null && onAction != null) ...<Widget>[
                const SizedBox(width: 10),
                HugoButton(
                  label: actionLabel!,
                  size: HugoButtonSize.sm,
                  variant: HugoButtonVariant.secondary,
                  onPressed: onAction,
                ),
              ],
              if (onDismiss != null) ...<Widget>[
                const SizedBox(width: 4),
                IconButton(
                  onPressed: onDismiss,
                  tooltip: 'Dismiss notification',
                  icon: Icon(
                    Icons.close,
                    size: tokens.controlIconSm,
                    color: tokens.inkSecondary,
                  ),
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }
}
