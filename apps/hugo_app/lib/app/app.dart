import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../platform/build_info.dart';
import 'router.dart';
import 'version_footer.dart';

/// Controls the active HUGO theme mode (`dark` by default per `DESIGN.md` §18.7).
class AppThemeModeController extends Notifier<HugoThemeMode> {
  @override
  HugoThemeMode build() => HugoThemeMode.dark;

  void setMode(HugoThemeMode mode) {
    state = mode;
  }
}

final appThemeModeProvider =
    NotifierProvider<AppThemeModeController, HugoThemeMode>(
  AppThemeModeController.new,
);

/// Controls the active per-bot identity accent hue (`DESIGN.md` §18.7).
class ActiveBotAccentController extends Notifier<HugoBotAccent> {
  @override
  HugoBotAccent build() => HugoBotAccent.teal;

  void setAccent(HugoBotAccent accent) {
    state = accent;
  }
}

final activeBotAccentProvider =
    NotifierProvider<ActiveBotAccentController, HugoBotAccent>(
  ActiveBotAccentController.new,
);

/// Root HUGO Flutter application widget.
class HugoApp extends StatelessWidget {
  const HugoApp({super.key, this.buildInfo});

  final UiBuildInfo? buildInfo;

  @override
  Widget build(BuildContext context) {
    if (buildInfo != null) {
      return ProviderScope(
        overrides: [
          buildInfoProvider.overrideWithValue(buildInfo!),
        ],
        child: const _HugoAppView(),
      );
    }
    return const _HugoAppView();
  }
}

class _HugoAppView extends ConsumerWidget {
  const _HugoAppView();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final router = ref.watch(hugoRouterProvider);
    final selectedMode = ref.watch(appThemeModeProvider);
    final botAccent = ref.watch(activeBotAccentProvider);
    final reloadEpoch = ref.watch(shellReloadCounterProvider);

    final platformHighContrast = MediaQuery.maybeHighContrastOf(context) ?? false;
    final effectiveMode = platformHighContrast
        ? HugoThemeMode.highContrast
        : selectedMode;

    return KeyedSubtree(
      key: ValueKey<int>(reloadEpoch),
      child: MaterialApp.router(
        title: 'HUGO',
        theme: HugoTheme.build(
          mode: effectiveMode,
          botAccent: botAccent,
        ),
        routerConfig: router,
      ),
    );
  }
}
