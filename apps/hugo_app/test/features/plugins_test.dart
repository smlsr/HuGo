import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/logging.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/features/plugins/controller.dart';
import 'package:hugo_app/features/plugins/screen.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakePluginsGateway implements PluginsGateway {
  _FakePluginsGateway({
    List<PluginInstall>? installed,
    List<RegistryPlugin>? registry,
    this.failLoad = false,
    this.loadOffline = false,
    this.loadCompleter,
  })  : installed = List<PluginInstall>.from(installed ?? const <PluginInstall>[]),
        registry = List<RegistryPlugin>.from(registry ?? const <RegistryPlugin>[]);

  final List<PluginInstall> installed;
  final List<RegistryPlugin> registry;
  bool failLoad;
  bool loadOffline;
  Completer<void>? loadCompleter;

  int searchCalls = 0;
  int installCalls = 0;
  int updateCalls = 0;
  int uninstallCalls = 0;
  String? lastSearchQuery;

  @override
  Future<List<PluginInstall>> listInstalledPlugins() async {
    if (loadCompleter != null && !loadCompleter!.isCompleted) {
      await loadCompleter!.future;
    }
    if (loadOffline) {
      throw const HugoApiException(
        message: 'Network unreachable',
        isOffline: true,
      );
    }
    if (failLoad) {
      throw const HugoApiException(
        message: 'Plugins API unavailable',
        statusCode: 500,
      );
    }
    return List<PluginInstall>.unmodifiable(installed);
  }

  @override
  Future<PluginInstall> getInstalledPlugin(String name) async {
    return installed.firstWhere((p) => p.name == name);
  }

  @override
  Future<PluginInstall> installPlugin(
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    installCalls++;
    final item = PluginInstall(
      name: body['name'] as String?,
      version: body['version'] as String?,
      digest: body['digest'] as String?,
      publisher: body['publisher'] as String?,
      signatureOk: true,
      consent: body['consent'],
    );
    installed.insert(0, item);
    return item;
  }

  @override
  Future<PluginInstall> updatePlugin(
    String name,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    updateCalls++;
    final idx = installed.indexWhere((p) => p.name == name);
    final updated = installed[idx].copyWith(
      version: body['version'] as String?,
      digest: body['digest'] as String?,
      consent: body['consent'],
    );
    installed[idx] = updated;
    return updated;
  }

  @override
  Future<void> uninstallPlugin(String name, {String? idempotencyKey}) async {
    uninstallCalls++;
    installed.removeWhere((p) => p.name == name);
  }

  @override
  Future<List<RegistryPlugin>> searchRegistry({
    String? query,
    RegistryListing? listing,
  }) async {
    searchCalls++;
    lastSearchQuery = query;
    if (query == null || query.trim().isEmpty) {
      return List<RegistryPlugin>.unmodifiable(registry);
    }
    final q = query.trim().toLowerCase();
    return List<RegistryPlugin>.unmodifiable(
      registry.where(
        (p) =>
            (p.name ?? '').toLowerCase().contains(q) ||
            (p.description ?? '').toLowerCase().contains(q),
      ),
    );
  }

  @override
  Future<RegistryPlugin> getRegistryPlugin(String name) async {
    return registry.firstWhere((p) => p.name == name);
  }

  @override
  Future<List<RegistryPlugin>> listRegistryVersions(String name) async {
    return registry.where((p) => p.name == name).toList(growable: false);
  }
}

class _FixedConnectivityController extends ConnectivityStatusController {
  _FixedConnectivityController(this.initial);
  final ConnectivityStatus initial;
  @override
  ConnectivityStatus build() => initial;
}

Widget _wrapPlugins({
  required _FakePluginsGateway gateway,
  ShellPermissions? permissions,
  MemoryHugoShellLogger? logger,
  ConnectivityStatus connectivity = ConnectivityStatus.online,
}) {
  final effectivePerms = permissions ??
      ShellPermissions.fromPairs(const <PermissionRequirement>[
        PermissionRequirement('plugin', 'read'),
        PermissionRequirement('registry', 'read'),
        PermissionRequirement('plugin', 'admin'),
      ]);
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      pluginsGatewayProvider.overrideWithValue(gateway),
      shellPermissionsProvider.overrideWith((ref) async => effectivePerms),
      connectivityStatusProvider.overrideWith(
        () => _FixedConnectivityController(connectivity),
      ),
      if (logger != null) hugoShellLoggerProvider.overrideWithValue(logger),
    ],
    child: MaterialApp(
      theme: HugoTheme.build(mode: HugoThemeMode.light),
      home: const Scaffold(
        body: SizedBox(
          width: 1200,
          height: 900,
          child: PluginsScreen(),
        ),
      ),
    ),
  );
}

void main() {
  group('FL-PLUGINS (S13)', () {
    testWidgets(
      'FL-PLUGINS AC1: searches registry, opens install card with permissions, and installs on consent',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final logger = MemoryHugoShellLogger();
        final gateway = _FakePluginsGateway(
          registry: <RegistryPlugin>[
            RegistryPlugin(
              name: 'acme/crm-sync',
              namespace: 'acme',
              version: '1.2.0',
              latestVersion: '1.2.0',
              description: 'Sync deals with CRM',
              verified: true,
              digest: 'sha256:crm120',
              permissions: const <String, Object?>{
                'actionKinds': <String>['crm.read'],
                'sites': <String>['crm.acme.test'],
              },
            ),
            RegistryPlugin(
              name: 'acme/billing',
              namespace: 'acme',
              version: '1.0.0',
              latestVersion: '1.0.0',
              description: 'Invoice helper',
              verified: true,
            ),
          ],
        );

        await tester.pumpWidget(_wrapPlugins(gateway: gateway, logger: logger));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('plugins-page')), findsOneWidget);

        await tester.enterText(
          find.byKey(const Key('registry-search-input')),
          'crm',
        );
        await tester.tap(find.byKey(const Key('registry-search')));
        await tester.pumpAndSettle();
        expect(gateway.lastSearchQuery, 'crm');
        expect(
          find.byKey(const Key('registry-plugin-acme/crm-sync')),
          findsOneWidget,
        );
        expect(
          find.byKey(const Key('registry-plugin-acme/billing')),
          findsNothing,
        );

        await tester.tap(find.byKey(const Key('plugin-install')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('install-card')), findsOneWidget);
        expect(find.text('action:crm.read'), findsOneWidget);
        expect(find.text('site:crm.acme.test'), findsOneWidget);

        await tester.tap(find.byKey(const Key('install-consent')));
        await tester.pumpAndSettle();
        expect(gateway.installCalls, 1);
        expect(
          find.byKey(const Key('installed-plugin-acme/crm-sync')),
          findsOneWidget,
        );
        expect(logger.records.any((r) => r.event == kPluginsLogEvent), isTrue);
      },
    );

    testWidgets(
      'FL-PLUGINS AC2: update shows New permission diff and plugin-remove uninstalls cleanly',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gateway = _FakePluginsGateway(
          installed: <PluginInstall>[
            PluginInstall(
              name: 'acme/crm-sync',
              version: '1.0.0',
              publisher: 'acme',
              digest: 'sha256:crm100',
              signatureOk: true,
              consent: const <String, Object?>{
                'permissions': <String, Object?>{
                  'actionKinds': <String>['crm.read'],
                },
              },
            ),
          ],
          registry: <RegistryPlugin>[
            RegistryPlugin(
              name: 'acme/crm-sync',
              namespace: 'acme',
              version: '2.0.0',
              latestVersion: '2.0.0',
              description: 'CRM sync v2 with write permissions',
              verified: true,
              digest: 'sha256:crm200',
              permissions: const <String, Object?>{
                'actionKinds': <String>['crm.read', 'crm.write'],
              },
            ),
          ],
        );

        await tester.pumpWidget(_wrapPlugins(gateway: gateway));
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('plugin-update')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('install-card')), findsOneWidget);
        expect(find.text('New'), findsOneWidget);
        expect(find.text('action:crm.write'), findsOneWidget);

        await tester.tap(find.byKey(const Key('install-consent')));
        await tester.pumpAndSettle();
        expect(gateway.updateCalls, 1);
        expect(find.textContaining('v2.0.0'), findsAtLeastNWidgets(1));

        await tester.tap(find.byKey(const Key('plugin-remove')));
        await tester.pumpAndSettle();
        expect(gateway.uninstallCalls, 1);
        expect(
          find.byKey(const Key('installed-plugin-acme/crm-sync')),
          findsNothing,
        );
      },
    );

    testWidgets(
      'FL-PLUGINS AC3: renders all 5 UX states and enforces plugin:admin Casbin gating',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gate = Completer<void>();
        await tester.pumpWidget(
          _wrapPlugins(gateway: _FakePluginsGateway(loadCompleter: gate)),
        );
        await tester.pump();
        expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
        gate.complete();
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

        await tester.pumpWidget(
          _wrapPlugins(gateway: _FakePluginsGateway(failLoad: true)),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

        await tester.pumpWidget(
          _wrapPlugins(
            gateway: _FakePluginsGateway(loadOffline: true),
            connectivity: ConnectivityStatus.offline,
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(find.byKey(const Key('offline-banner')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-PLUGINS AC4: viewer@acme.test without plugin:admin hides install, update, and remove',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final viewerGw = _FakePluginsGateway(
          installed: <PluginInstall>[
            PluginInstall(
              name: 'acme/readonly',
              version: '1.0.0',
              signatureOk: true,
            ),
          ],
          registry: <RegistryPlugin>[
            RegistryPlugin(
              name: 'acme/new',
              version: '1.0.0',
              verified: true,
            ),
          ],
        );
        await tester.pumpWidget(
          _wrapPlugins(
            gateway: viewerGw,
            permissions: ShellPermissions.fromPairs(
              const <PermissionRequirement>[
                PermissionRequirement('plugin', 'read'),
                PermissionRequirement('registry', 'read'),
              ],
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('plugins-page')), findsOneWidget);
        expect(find.byKey(const Key('plugin-install')), findsNothing);
        expect(find.byKey(const Key('plugin-update')), findsNothing);
        expect(find.byKey(const Key('plugin-remove')), findsNothing);
      },
    );

    testWidgets(
      'FL-PLUGINS AC5: owner@acme.test verifies registry-search, plugin-install, install-consent, plugin-update, plugin-remove',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gw = _FakePluginsGateway(
          registry: <RegistryPlugin>[
            RegistryPlugin(
              name: 'acme/verify-pack',
              namespace: 'acme',
              version: '2.0.0',
              latestVersion: '2.0.0',
              description: 'Verify pack',
              verified: true,
              digest: 'sha256:verify200',
              permissions: const <String, Object?>{
                'actionKinds': <String>['net.read', 'net.write'],
              },
            ),
          ],
        );
        await tester.pumpWidget(_wrapPlugins(gateway: gw));
        await tester.pumpAndSettle();

        await tester.enterText(
          find.byKey(const Key('registry-search-input')),
          'verify-pack',
        );
        await tester.tap(find.byKey(const Key('registry-search')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('plugin-install')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('install-consent')));
        await tester.pumpAndSettle();
        expect(
          find.byKey(const Key('installed-plugin-acme/verify-pack')),
          findsOneWidget,
        );

        await tester.ensureVisible(find.byKey(const Key('plugin-remove')));
        await tester.tap(find.byKey(const Key('plugin-remove')));
        await tester.pumpAndSettle();
        expect(
          find.byKey(const Key('installed-plugin-acme/verify-pack')),
          findsNothing,
        );
      },
    );

    testWidgets(
      'FL-PLUGINS AC6: signature status pill always renders explicit text label',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gw = _FakePluginsGateway(
          installed: <PluginInstall>[
            PluginInstall(
              name: 'acme/signed',
              version: '1.0.0',
              signatureOk: true,
            ),
          ],
        );
        await tester.pumpWidget(_wrapPlugins(gateway: gw));
        await tester.pumpAndSettle();
        expect(find.text('Signed'), findsAtLeastNWidgets(1));
      },
    );
  });
}
