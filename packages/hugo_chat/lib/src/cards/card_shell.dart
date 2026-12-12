import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

/// Shared visual frame for all inline HUGO chat cards across dark, light, and
/// high-contrast themes.
class HugoChatCardShell extends StatelessWidget {
  const HugoChatCardShell({
    super.key,
    required this.title,
    this.subtitle,
    required this.statusKind,
    required this.statusLabel,
    this.body,
    this.errorMessage,
    this.actions = const <Widget>[],
  });

  final String title;
  final String? subtitle;
  final HugoStatusKind statusKind;
  final String statusLabel;
  final Widget? body;
  final String? errorMessage;
  final List<Widget> actions;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(
          color: tokens.fillBorderStrong,
          width: hugo.isHighContrast ? 2.0 : 1.0,
        ),
      ),
      child: Padding(
        padding: const EdgeInsets.all(14),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            Row(
              crossAxisAlignment: CrossAxisAlignment.start,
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
                        const SizedBox(height: 4),
                        Text(
                          subtitle!,
                          style: TextStyle(
                            fontSize: tokens.typeBodySize,
                            height:
                                tokens.typeBodyLineHeight / tokens.typeBodySize,
                            color: tokens.inkSecondary,
                          ),
                        ),
                      ],
                    ],
                  ),
                ),
                const SizedBox(width: 10),
                HugoStatusPill(kind: statusKind, label: statusLabel),
              ],
            ),
            if (body != null) ...<Widget>[
              const SizedBox(height: 10),
              body!,
            ],
            if (errorMessage != null && errorMessage!.isNotEmpty) ...<Widget>[
              const SizedBox(height: 10),
              DecoratedBox(
                key: const Key('card-error'),
                decoration: BoxDecoration(
                  color: tokens.statusErrorSurface,
                  borderRadius: BorderRadius.circular(tokens.radiusSm),
                  border: Border.all(color: tokens.statusError),
                ),
                child: Padding(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 10,
                    vertical: 6,
                  ),
                  child: Text(
                    errorMessage!,
                    style: TextStyle(
                      fontSize: tokens.typeCaptionSize,
                      color: tokens.statusError,
                    ),
                  ),
                ),
              ),
            ],
            if (actions.isNotEmpty) ...<Widget>[
              const SizedBox(height: 12),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: actions,
              ),
            ],
          ],
        ),
      ),
    );
  }
}
