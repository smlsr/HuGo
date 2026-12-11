import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../platform/build_info.dart';
import 'version_footer.dart';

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

class _HugoAppView extends ConsumerStatefulWidget {
  const _HugoAppView();

  @override
  ConsumerState<_HugoAppView> createState() => _HugoAppViewState();
}

class _HugoAppViewState extends ConsumerState<_HugoAppView> {
  late final GoRouter _router;

  @override
  void initState() {
    super.initState();
    _router = GoRouter(
      initialLocation: '/',
      routes: <RouteBase>[
        ShellRoute(
          builder: (BuildContext context, GoRouterState state, Widget child) {
            return Scaffold(
              appBar: AppBar(title: const Text('HUGO')),
              body: child,
              bottomNavigationBar: const VersionFooter(),
            );
          },
          routes: <RouteBase>[
            GoRoute(
              path: '/',
              builder: (BuildContext context, GoRouterState state) {
                return const Center(
                  child: Text('HUGO — Ready'),
                );
              },
            ),
            GoRoute(
              path: '/health',
              builder: (BuildContext context, GoRouterState state) {
                return const _HealthPlaceholderView();
              },
            ),
          ],
        ),
      ],
    );
  }

  @override
  void dispose() {
    _router.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return MaterialApp.router(
      title: 'HUGO',
      theme: ThemeData(
        colorScheme: ColorScheme.fromSeed(seedColor: Colors.indigo),
        useMaterial3: true,
      ),
      routerConfig: _router,
    );
  }
}

class _HealthPlaceholderView extends ConsumerWidget {
  const _HealthPlaceholderView();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final info = ref.watch(buildInfoProvider);
    return Center(
      key: const Key('system-health-page'),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          const Text('System Health & Build Versions'),
          const SizedBox(height: 8),
          Text('Build #${info.build} · Commit ${info.shortHash}'),
        ],
      ),
    );
  }
}
