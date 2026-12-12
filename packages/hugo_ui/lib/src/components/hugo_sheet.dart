import 'package:material_ui/material_ui.dart';

import '../motion.dart';
import '../theme.dart';

/// Bottom/modal sheet container with drag handle, header, body, and footer.
class HugoSheet extends StatelessWidget {
  const HugoSheet({
    super.key,
    required this.title,
    this.subtitle,
    required this.child,
    this.footer,
    this.onClose,
  });

  final String title;
  final String? subtitle;
  final Widget child;
  final Widget? footer;
  final VoidCallback? onClose;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;
    final borderWidth = hugo.isHighContrast ? 2.0 : 1.0;

    return Material(
      color: tokens.surfaceElevated,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.vertical(
          top: Radius.circular(tokens.radiusXl),
        ),
        side: BorderSide(color: tokens.fillBorderStrong, width: borderWidth),
      ),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(20, 10, 20, 20),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Center(
              child: Container(
                width: 36,
                height: 4,
                decoration: BoxDecoration(
                  color: tokens.fillBorderStrong,
                  borderRadius: BorderRadius.circular(tokens.radiusPill),
                ),
              ),
            ),
            const SizedBox(height: 12),
            Row(
              children: <Widget>[
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    mainAxisSize: MainAxisSize.min,
                    children: <Widget>[
                      Text(
                        title,
                        style: TextStyle(
                          fontSize: tokens.typeTitleSize,
                          height:
                              tokens.typeTitleLineHeight / tokens.typeTitleSize,
                          fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                          color: tokens.inkPrimary,
                        ),
                      ),
                      if (subtitle != null && subtitle!.isNotEmpty) ...<Widget>[
                        const SizedBox(height: 2),
                        Text(
                          subtitle!,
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
                if (onClose != null)
                  IconButton(
                    onPressed: onClose,
                    tooltip: 'Close sheet',
                    icon: Icon(
                      Icons.close,
                      size: tokens.controlIconMd,
                      color: tokens.inkSecondary,
                    ),
                  ),
              ],
            ),
            const SizedBox(height: 12),
            child,
            if (footer != null) ...<Widget>[
              const SizedBox(height: 16),
              footer!,
            ],
          ],
        ),
      ),
    );
  }
}

/// Presents a [HugoSheet] as a modal sheet respecting OS reduce-motion.
Future<T?> showHugoSheet<T>({
  required BuildContext context,
  required WidgetBuilder builder,
  bool barrierDismissible = true,
}) {
  final tokens = context.hugoTokens;
  final reduced = HugoMotion.prefersReducedMotion(context);
  return showGeneralDialog<T>(
    context: context,
    barrierDismissible: barrierDismissible,
    barrierLabel: 'Dismiss sheet',
    barrierColor: tokens.surfaceOverlay,
    transitionDuration: reduced ? Duration.zero : tokens.motionSlow,
    pageBuilder: (BuildContext ctx, _, _) => Align(
      alignment: Alignment.bottomCenter,
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 560),
        child: builder(ctx),
      ),
    ),
    transitionBuilder: (BuildContext ctx, Animation<double> anim, _, Widget child) {
      if (HugoMotion.prefersReducedMotion(ctx)) {
        return child;
      }
      final curved = CurvedAnimation(
        parent: anim,
        curve: HugoSpringCurve(HugoMotion.standard),
      );
      return SlideTransition(
        position: Tween<Offset>(
          begin: const Offset(0, 0.25),
          end: Offset.zero,
        ).animate(curved),
        child: FadeTransition(opacity: curved, child: child),
      );
    },
  );
}
