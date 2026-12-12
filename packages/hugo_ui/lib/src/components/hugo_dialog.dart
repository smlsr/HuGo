import 'package:material_ui/material_ui.dart';

import '../motion.dart';
import '../theme.dart';

/// Modal confirmation and form dialog styled from generated HUGO tokens.
class HugoDialog extends StatelessWidget {
  const HugoDialog({
    super.key,
    required this.title,
    this.description,
    this.content,
    this.actions = const <Widget>[],
    this.maxWidth = 440,
  });

  final String title;
  final String? description;
  final Widget? content;
  final List<Widget> actions;
  final double maxWidth;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    return Center(
      child: ConstrainedBox(
        constraints: BoxConstraints(maxWidth: maxWidth),
        child: Material(
          color: tokens.surfaceElevated,
          shape: RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(tokens.radiusXl),
            side: BorderSide(
              color: tokens.fillBorderStrong,
              width: hugo.isHighContrast ? 2.0 : 1.0,
            ),
          ),
          child: Padding(
            padding: const EdgeInsets.all(20),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: <Widget>[
                Text(
                  title,
                  style: TextStyle(
                    fontSize: tokens.typeTitleSize,
                    height: tokens.typeTitleLineHeight / tokens.typeTitleSize,
                    fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                    color: tokens.inkPrimary,
                  ),
                ),
                if (description != null && description!.isNotEmpty) ...<Widget>[
                  const SizedBox(height: 8),
                  Text(
                    description!,
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      height: tokens.typeBodyLineHeight / tokens.typeBodySize,
                      fontWeight: hugoFontWeight(tokens.typeBodyWeight),
                      color: tokens.inkSecondary,
                    ),
                  ),
                ],
                if (content != null) ...<Widget>[
                  const SizedBox(height: 14),
                  content!,
                ],
                if (actions.isNotEmpty) ...<Widget>[
                  const SizedBox(height: 18),
                  Row(
                    mainAxisAlignment: MainAxisAlignment.end,
                    children: <Widget>[
                      for (var i = 0; i < actions.length; i++) ...<Widget>[
                        if (i > 0) const SizedBox(width: 8),
                        actions[i],
                      ],
                    ],
                  ),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// Presents a [HugoDialog] respecting OS reduce-motion.
Future<T?> showHugoDialog<T>({
  required BuildContext context,
  required WidgetBuilder builder,
  bool barrierDismissible = true,
}) {
  final tokens = context.hugoTokens;
  final reduced = HugoMotion.prefersReducedMotion(context);
  return showGeneralDialog<T>(
    context: context,
    barrierDismissible: barrierDismissible,
    barrierLabel: 'Dismiss dialog',
    barrierColor: tokens.surfaceOverlay,
    transitionDuration: reduced ? Duration.zero : tokens.motionNormal,
    pageBuilder: (BuildContext ctx, _, _) => builder(ctx),
    transitionBuilder: (BuildContext ctx, Animation<double> anim, _, Widget child) {
      if (HugoMotion.prefersReducedMotion(ctx)) {
        return child;
      }
      final curved = CurvedAnimation(
        parent: anim,
        curve: HugoSpringCurve(HugoMotion.standard),
      );
      return FadeTransition(
        opacity: curved,
        child: ScaleTransition(
          scale: Tween<double>(begin: 0.96, end: 1.0).animate(curved),
          child: child,
        ),
      );
    },
  );
}
