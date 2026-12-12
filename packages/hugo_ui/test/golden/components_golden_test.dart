import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _ThemeVariant {
  const _ThemeVariant(this.slug, this.mode);

  final String slug;
  final HugoThemeMode mode;
}

const List<_ThemeVariant> _themes = <_ThemeVariant>[
  _ThemeVariant('dark', HugoThemeMode.dark),
  _ThemeVariant('light', HugoThemeMode.light),
  _ThemeVariant('high_contrast', HugoThemeMode.highContrast),
];

class _ComponentSpecimen {
  const _ComponentSpecimen({
    required this.name,
    required this.size,
    required this.builder,
  });

  final String name;
  final Size size;
  final WidgetBuilder builder;
}

final List<_ComponentSpecimen> _specimens = <_ComponentSpecimen>[
  _ComponentSpecimen(
    name: 'button',
    size: const Size(440, 140),
    builder: (_) => Wrap(
      spacing: 8,
      runSpacing: 8,
      children: <Widget>[
        HugoButton(
          label: 'Allow once',
          variant: HugoButtonVariant.primary,
          onPressed: () {},
        ),
        HugoButton(
          label: 'Details',
          variant: HugoButtonVariant.secondary,
          onPressed: () {},
        ),
        HugoButton(
          label: 'Cancel',
          variant: HugoButtonVariant.ghost,
          onPressed: () {},
        ),
        HugoButton(
          label: 'Deny',
          variant: HugoButtonVariant.danger,
          onPressed: () {},
        ),
        const HugoButton(
          label: 'Disabled',
          onPressed: null,
        ),
      ],
    ),
  ),
  _ComponentSpecimen(
    name: 'text_field',
    size: const Size(440, 240),
    builder: (_) => const Column(
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        HugoTextField(
          label: 'Bot name',
          hintText: 'Atlas',
          helperText: 'Visible in roster',
        ),
        SizedBox(height: 12),
        HugoTextField(
          label: 'API endpoint',
          hintText: 'https://...',
          errorText: 'Must use HTTPS',
        ),
      ],
    ),
  ),
  _ComponentSpecimen(
    name: 'chip',
    size: const Size(400, 100),
    builder: (_) => Wrap(
      spacing: 8,
      runSpacing: 8,
      children: <Widget>[
        HugoChip(label: 'Running', selected: true, onTap: () {}),
        HugoChip(label: 'Idle', selected: false, onTap: () {}),
        HugoChip(label: 'Browser', onTap: () {}, onDeleted: () {}),
        const HugoChip(label: 'Disabled', enabled: false),
      ],
    ),
  ),
  _ComponentSpecimen(
    name: 'status_pill',
    size: const Size(440, 100),
    builder: (_) => Wrap(
      spacing: 8,
      runSpacing: 8,
      children: <Widget>[
        HugoStatusPill(kind: HugoStatusKind.ok, label: 'Running'),
        HugoStatusPill(kind: HugoStatusKind.warn, label: 'Needs approval'),
        HugoStatusPill(kind: HugoStatusKind.error, label: 'Offline'),
        HugoStatusPill(kind: HugoStatusKind.info, label: 'Syncing'),
        HugoStatusPill(kind: HugoStatusKind.idle, label: 'Sleeping'),
      ],
    ),
  ),
  _ComponentSpecimen(
    name: 'list_row',
    size: const Size(440, 160),
    builder: (_) => Column(
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        HugoListRow(
          title: 'Atlas',
          subtitle: 'Reading the CRM export',
          selected: true,
          trailing: HugoStatusPill(kind: HugoStatusKind.ok, label: 'Working'),
          onTap: () {},
        ),
        const SizedBox(height: 8),
        HugoListRow(
          title: 'Sentinel',
          subtitle: 'Waiting for next routine',
          trailing: HugoStatusPill(kind: HugoStatusKind.idle, label: 'Idle'),
          onTap: () {},
        ),
      ],
    ),
  ),
  _ComponentSpecimen(
    name: 'dialog',
    size: const Size(480, 240),
    builder: (_) => HugoDialog(
      title: 'Destroy companion?',
      description: 'Companion data not synced to cloud will be removed.',
      actions: <Widget>[
        HugoButton(
          label: 'Cancel',
          variant: HugoButtonVariant.secondary,
          onPressed: () {},
        ),
        HugoButton(
          label: 'Destroy',
          variant: HugoButtonVariant.danger,
          onPressed: () {},
        ),
      ],
    ),
  ),
  _ComponentSpecimen(
    name: 'sheet',
    size: const Size(480, 290),
    builder: (_) => HugoSheet(
      title: 'Bot placement',
      subtitle: 'Choose where Atlas runs browser steps',
      onClose: () {},
      footer: Row(
        mainAxisAlignment: MainAxisAlignment.end,
        children: <Widget>[
          HugoButton(label: 'Save placement', onPressed: () {}),
        ],
      ),
      child: HugoListRow(
        title: 'Cloud companion',
        subtitle: 'Always-on Chrome sandbox',
        selected: true,
        onTap: () {},
      ),
    ),
  ),
  _ComponentSpecimen(
    name: 'tabs',
    size: const Size(560, 100),
    builder: (_) => HugoTabs(
      selectedIndex: 0,
      onSelected: (_) {},
      items: const <HugoTabItem>[
        HugoTabItem(id: 'overview', label: 'Overview'),
        HugoTabItem(id: 'approvals', label: 'Approvals', badgeCount: 3),
        HugoTabItem(id: 'routines', label: 'Routines', badgeCount: 1),
      ],
    ),
  ),
  _ComponentSpecimen(
    name: 'skeleton',
    size: const Size(400, 120),
    builder: (_) => const Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.start,
      children: <Widget>[
        HugoSkeleton(width: 220, height: 18, animate: false),
        SizedBox(height: 10),
        HugoSkeleton(width: 340, height: 14, animate: false),
        SizedBox(height: 8),
        HugoSkeleton(width: 280, height: 14, animate: false),
      ],
    ),
  ),
  _ComponentSpecimen(
    name: 'toast',
    size: const Size(480, 100),
    builder: (_) => HugoToast(
      kind: HugoStatusKind.ok,
      statusLabel: 'Saved',
      message: 'Approval rule added for Atlas.',
      actionLabel: 'Undo',
      onAction: () {},
      onDismiss: () {},
    ),
  ),
  _ComponentSpecimen(
    name: 'command_palette',
    size: const Size(520, 340),
    builder: (_) => HugoCommandPalette(
      items: <HugoCommandItem>[
        HugoCommandItem(
          id: 'open-atlas',
          title: 'Open Atlas chat',
          category: 'Bots',
          shortcut: 'G A',
          onSelect: () {},
        ),
        HugoCommandItem(
          id: 'approvals-inbox',
          title: 'Approvals inbox',
          category: 'Navigation',
          shortcut: 'G I',
          onSelect: () {},
        ),
        HugoCommandItem(
          id: 'new-routine',
          title: 'Create routine',
          category: 'Actions',
          shortcut: 'N R',
          onSelect: () {},
        ),
      ],
    ),
  ),
];

void main() {
  group('UIF-FL-UI AC1: component goldens in dark, light, and high-contrast', () {
    for (final specimen in _specimens) {
      for (final variant in _themes) {
        testWidgets(
          'UIF-FL-UI AC1: ${specimen.name} golden matches in ${variant.slug}',
          (WidgetTester tester) async {
            tester.view.physicalSize = specimen.size;
            tester.view.devicePixelRatio = 1.0;
            addTearDown(tester.view.resetPhysicalSize);
            addTearDown(tester.view.resetDevicePixelRatio);

            final boundaryKey = GlobalKey();
            final theme = HugoTheme.build(
              mode: variant.mode,
              botAccent: HugoBotAccent.teal,
            );

            await tester.pumpWidget(
              MaterialApp(
                debugShowCheckedModeBanner: false,
                theme: theme,
                home: RepaintBoundary(
                  key: boundaryKey,
                  child: Scaffold(
                    body: Center(
                      child: Padding(
                        padding: const EdgeInsets.all(16),
                        child: Builder(builder: specimen.builder),
                      ),
                    ),
                  ),
                ),
              ),
            );
            await tester.pump();

            await expectLater(
              find.byKey(boundaryKey),
              matchesGoldenFile('goldens/${specimen.name}_${variant.slug}.png'),
            );
          },
        );
      }
    }
  });
}
