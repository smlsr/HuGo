import 'package:material_ui/material_ui.dart';

import '../motion.dart';
import '../theme.dart';

/// Descriptor for a single tab in [HugoTabs].
class HugoTabItem {
  const HugoTabItem({
    required this.id,
    required this.label,
    this.badgeCount,
    this.itemKey,
  });

  final String id;
  final String label;
  final int? badgeCount;
  final Key? itemKey;
}

/// Tokenized horizontal tab strip with per-bot accent active indicator.
class HugoTabs extends StatelessWidget {
  const HugoTabs({
    super.key,
    required this.items,
    required this.selectedIndex,
    required this.onSelected,
  });

  final List<HugoTabItem> items;
  final int selectedIndex;
  final ValueChanged<int> onSelected;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;
    final duration = HugoMotion.resolveDuration(
      context,
      tokens.motionFast,
      tokens: tokens,
    );

    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border(
          bottom: BorderSide(
            color: hugo.isHighContrast
                ? tokens.fillBorderStrong
                : tokens.fillBorder,
            width: hugo.isHighContrast ? 1.5 : 1.0,
          ),
        ),
      ),
      child: SingleChildScrollView(
        scrollDirection: Axis.horizontal,
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            for (var i = 0; i < items.length; i++)
              _HugoTabButton(
                item: items[i],
                selected: i == selectedIndex,
                duration: duration,
                onTap: () => onSelected(i),
              ),
          ],
        ),
      ),
    );
  }
}

class _HugoTabButton extends StatelessWidget {
  const _HugoTabButton({
    required this.item,
    required this.selected,
    required this.duration,
    required this.onTap,
  });

  final HugoTabItem item;
  final bool selected;
  final Duration duration;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    return Semantics(
      button: true,
      selected: selected,
      label: item.label,
      child: InkWell(
        key: item.itemKey,
        onTap: onTap,
        borderRadius: BorderRadius.vertical(
          top: Radius.circular(tokens.radiusSm),
        ),
        child: Padding(
          padding: EdgeInsets.symmetric(
            horizontal: tokens.controlPaddingXMd,
            vertical: 8,
          ),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              Row(
                mainAxisSize: MainAxisSize.min,
                children: <Widget>[
                  Text(
                    item.label,
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      height: tokens.typeBodyLineHeight / tokens.typeBodySize,
                      fontWeight: hugoFontWeight(
                        selected
                            ? tokens.typeTitleWeight
                            : tokens.typeBodyWeight,
                      ),
                      color: selected ? tokens.inkPrimary : tokens.inkSecondary,
                    ),
                  ),
                  if (item.badgeCount != null) ...<Widget>[
                    const SizedBox(width: 6),
                    DecoratedBox(
                      decoration: BoxDecoration(
                        color: selected
                            ? hugo.accentColor
                            : tokens.fillMuted,
                        borderRadius: BorderRadius.circular(tokens.radiusPill),
                      ),
                      child: Padding(
                        padding: const EdgeInsets.symmetric(
                          horizontal: 6,
                          vertical: 1,
                        ),
                        child: Text(
                          '${item.badgeCount}',
                          style: TextStyle(
                            fontSize: tokens.typeCaptionSize,
                            height:
                                tokens.typeCaptionLineHeight /
                                tokens.typeCaptionSize,
                            fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                            color: selected
                                ? tokens.inkInverse
                                : tokens.inkSecondary,
                          ),
                        ),
                      ),
                    ),
                  ],
                ],
              ),
              const SizedBox(height: 6),
              AnimatedContainer(
                duration: duration,
                height: hugo.isHighContrast ? 3 : 2,
                width: selected ? 28 : 0,
                decoration: BoxDecoration(
                  color: hugo.accentColor,
                  borderRadius: BorderRadius.circular(tokens.radiusPill),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
