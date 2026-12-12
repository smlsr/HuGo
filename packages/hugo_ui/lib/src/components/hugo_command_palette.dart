import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../theme.dart';
import 'hugo_dialog.dart';
import 'hugo_text_field.dart';

/// Actionable entry displayed in [HugoCommandPalette].
class HugoCommandItem {
  const HugoCommandItem({
    required this.id,
    required this.title,
    required this.onSelect,
    this.category,
    this.shortcut,
    this.keywords = const <String>[],
  });

  final String id;
  final String title;
  final String? category;
  final String? shortcut;
  final List<String> keywords;
  final VoidCallback onSelect;

  bool matches(String query) {
    final needle = query.trim().toLowerCase();
    if (needle.isEmpty) return true;
    if (title.toLowerCase().contains(needle)) return true;
    if (category != null && category!.toLowerCase().contains(needle)) {
      return true;
    }
    return keywords.any((String kw) => kw.toLowerCase().contains(needle));
  }
}

/// Keyboard-first command palette (Cmd/Ctrl+K) for reaching bots, chats,
/// routines, skills, and settings (DESIGN.md §18.5).
class HugoCommandPalette extends StatefulWidget {
  const HugoCommandPalette({
    super.key,
    required this.items,
    this.placeholder = 'Search bots, commands, or settings...',
    this.emptyMessage = 'No matching commands',
    this.onClose,
    this.maxWidth = 520,
  });

  final List<HugoCommandItem> items;
  final String placeholder;
  final String emptyMessage;
  final VoidCallback? onClose;
  final double maxWidth;

  @override
  State<HugoCommandPalette> createState() => _HugoCommandPaletteState();
}

class _HugoCommandPaletteState extends State<HugoCommandPalette> {
  final TextEditingController _controller = TextEditingController();
  String _query = '';
  int _activeIndex = 0;

  List<HugoCommandItem> get _filtered =>
      widget.items.where((HugoCommandItem item) => item.matches(_query)).toList();

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  void _onQueryChanged(String value) {
    setState(() {
      _query = value;
      _activeIndex = 0;
    });
  }

  void _moveSelection(int delta) {
    final items = _filtered;
    if (items.isEmpty) return;
    setState(() {
      _activeIndex = (_activeIndex + delta) % items.length;
      if (_activeIndex < 0) _activeIndex += items.length;
    });
  }

  void _activateCurrent() {
    final items = _filtered;
    if (items.isEmpty) return;
    final idx = _activeIndex.clamp(0, items.length - 1);
    items[idx].onSelect();
  }

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;
    final filtered = _filtered;
    final safeIndex = filtered.isEmpty
        ? 0
        : _activeIndex.clamp(0, filtered.length - 1);

    return CallbackShortcuts(
      bindings: <ShortcutActivator, VoidCallback>{
        const SingleActivator(LogicalKeyboardKey.arrowDown): () =>
            _moveSelection(1),
        const SingleActivator(LogicalKeyboardKey.arrowUp): () =>
            _moveSelection(-1),
        const SingleActivator(LogicalKeyboardKey.enter): _activateCurrent,
        const SingleActivator(LogicalKeyboardKey.escape): () =>
            widget.onClose?.call(),
      },
      child: Center(
        child: ConstrainedBox(
          constraints: BoxConstraints(maxWidth: widget.maxWidth),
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
              padding: const EdgeInsets.all(14),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: <Widget>[
                  HugoTextField(
                    key: const Key('cmdk-input'),
                    controller: _controller,
                    hintText: widget.placeholder,
                    prefixIcon: Icons.search,
                    onChanged: _onQueryChanged,
                    onSubmitted: (_) => _activateCurrent(),
                  ),
                  const SizedBox(height: 10),
                  if (filtered.isEmpty)
                    Padding(
                      padding: const EdgeInsets.symmetric(vertical: 16),
                      child: Center(
                        child: Text(
                          widget.emptyMessage,
                          style: TextStyle(
                            fontSize: tokens.typeBodySize,
                            color: tokens.inkMuted,
                          ),
                        ),
                      ),
                    )
                  else
                    Flexible(
                      child: ConstrainedBox(
                        constraints: const BoxConstraints(maxHeight: 280),
                        child: ListView.separated(
                        shrinkWrap: true,
                        itemCount: filtered.length,
                        separatorBuilder: (_, _) => const SizedBox(height: 4),
                        itemBuilder: (BuildContext ctx, int index) {
                          final item = filtered[index];
                          final active = index == safeIndex;
                          return Material(
                            color: active
                                ? tokens.fillSubtle
                                : const Color(0x00000000),
                            shape: RoundedRectangleBorder(
                              borderRadius: BorderRadius.circular(
                                tokens.radiusMd,
                              ),
                              side: BorderSide(
                                color: active
                                    ? hugo.accentColor
                                    : const Color(0x00000000),
                                width: hugo.isHighContrast ? 2.0 : 1.0,
                              ),
                            ),
                            child: InkWell(
                              key: Key('cmdk-item-${item.id}'),
                              onTap: item.onSelect,
                              borderRadius: BorderRadius.circular(
                                tokens.radiusMd,
                              ),
                              child: Padding(
                                padding: EdgeInsets.symmetric(
                                  horizontal: tokens.controlPaddingXMd,
                                  vertical: 8,
                                ),
                                child: Row(
                                  children: <Widget>[
                                    Expanded(
                                      child: Column(
                                        crossAxisAlignment:
                                            CrossAxisAlignment.start,
                                        mainAxisSize: MainAxisSize.min,
                                        children: <Widget>[
                                          Text(
                                            item.title,
                                            style: TextStyle(
                                              fontSize: tokens.typeBodySize,
                                              fontWeight: hugoFontWeight(
                                                active
                                                    ? tokens.typeTitleWeight
                                                    : tokens.typeBodyWeight,
                                              ),
                                              color: tokens.inkPrimary,
                                            ),
                                          ),
                                          if (item.category != null)
                                            Text(
                                              item.category!,
                                              style: TextStyle(
                                                fontSize:
                                                    tokens.typeCaptionSize,
                                                color: tokens.inkMuted,
                                              ),
                                            ),
                                        ],
                                      ),
                                    ),
                                    if (item.shortcut != null)
                                      DecoratedBox(
                                        decoration: BoxDecoration(
                                          color: tokens.fillControl,
                                          borderRadius: BorderRadius.circular(
                                            tokens.radiusXs,
                                          ),
                                          border: Border.all(
                                            color: tokens.fillBorderStrong,
                                          ),
                                        ),
                                        child: Padding(
                                          padding: const EdgeInsets.symmetric(
                                            horizontal: 6,
                                            vertical: 2,
                                          ),
                                          child: Text(
                                            item.shortcut!,
                                            style: TextStyle(
                                              fontSize: tokens.typeCaptionSize,
                                              color: tokens.inkSecondary,
                                            ),
                                          ),
                                        ),
                                      ),
                                  ],
                                ),
                              ),
                            ),
                          );
                        },
                        ),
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

/// Presents [HugoCommandPalette] inside a tokenized modal respecting reduce-motion.
Future<T?> showHugoCommandPalette<T>({
  required BuildContext context,
  required List<HugoCommandItem> items,
  String placeholder = 'Search bots, commands, or settings...',
}) {
  return showHugoDialog<T>(
    context: context,
    builder: (BuildContext ctx) => HugoCommandPalette(
      items: items,
      placeholder: placeholder,
      onClose: () => Navigator.of(ctx).maybePop(),
    ),
  );
}
