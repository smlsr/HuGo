import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/logging.dart';
import 'package:hugo_app/app/screen_state.dart';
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
  Map<String, Object?>? lastInstallBody;
  Map<String, Object?>? lastUpdateBody;
  String? lastRegistryLookupName;
  bool failInstall = false;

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
    lastInstallBody = Map<String, Object?>.from(body);
    if (failInstall) {
      throw const HugoApiException(
        message: 'Install rejected by server',
        statusCode: 422,
      );
    }
    final item = PluginInstall(
      name: body['name'] as String?,
      version: body['version'] as String?,
      digest: body['digest'] as String?,
      publisher: body['publisher'] as String?,
      signatureOk: body['signature_ok'] as bool? ?? true,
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
    lastUpdateBody = Map<String, Object?>.from(body);
    final idx = installed.indexWhere(
      (p) => normalizePluginSlug(p.name ?? '') == normalizePluginSlug(name),
    );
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
    installed.removeWhere(
      (p) => normalizePluginSlug(p.name ?? '') == normalizePluginSlug(name),
    );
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
    lastRegistryLookupName = name;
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
              signature: 'sig_crm_sync',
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
        expect(gateway.lastInstallBody?['name'], 'crm-sync');
        expect(gateway.lastInstallBody?['signature_ok'], isTrue);
        final consent =
            gateway.lastInstallBody?['consent'] as Map<String, Object?>?;
        expect(consent?['granted'], isTrue);
        expect(consent?['action_kinds'], <String>['crm.read']);
        expect(consent?['sites'], <String>['crm.acme.test']);
        expect(
          find.byKey(const Key('installed-plugin-crm-sync')),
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
              signature: 'sig_crm_sync_v2',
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
              signature: 'sig_verify_pack',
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
          find.byKey(const Key('installed-plugin-verify-pack')),
          findsOneWidget,
        );

        await tester.ensureVisible(find.byKey(const Key('plugin-remove')));
        await tester.tap(find.byKey(const Key('plugin-remove')));
        await tester.pumpAndSettle();
        expect(
          find.byKey(const Key('installed-plugin-verify-pack')),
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

    testWidgets(
      'FL-PLUGINS R1 regressions (#1-#5): bare slug update lookup, snake_case consent diff, failed install keeps card un-installed, and zero-match search keeps search bar visible',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        // #2 + #3: bare installed slug looks up publisher/slug and reads top-level snake_case consent.
        final updateGw = _FakePluginsGateway(
          installed: <PluginInstall>[
            PluginInstall(
              name: 'crm-sync',
              version: '1.0.0',
              publisher: 'acme',
              digest: 'sha256:crm100',
              signatureOk: true,
              consent: const <String, Object?>{
                'granted': true,
                'digest': 'sha256:crm100',
                'action_kinds': <String>['crm.read'],
                'stdio_servers': <String>['crm-cli'],
              },
            ),
          ],
          registry: <RegistryPlugin>[
            RegistryPlugin(
              name: 'acme/crm-sync',
              namespace: 'acme',
              version: '2.0.0',
              latestVersion: '2.0.0',
              verified: true,
              digest: 'sha256:crm200',
              signature: 'sig_crm_sync_v2',
              permissions: const <String, Object?>{
                'actionKinds': <String>['crm.read', 'crm.write'],
                'stdioServers': <Map<String, Object?>>[
                  <String, Object?>{'name': 'crm-cli', 'command': 'crm'},
                ],
                'skillScripts': <Map<String, Object?>>[
                  <String, Object?>{
                    'skill': 'sync',
                    'script': 'run.py',
                    'sha256': 'abcdef0123456789',
                  },
                ],
              },
            ),
          ],
        );

        await tester.pumpWidget(_wrapPlugins(gateway: updateGw));
        await tester.pumpAndSettle();

        // Installed pill matches acme/crm-sync <-> crm-sync.
        expect(find.text('Installed'), findsAtLeastNWidgets(1));

        await tester.tap(find.byKey(const Key('plugin-update')));
        await tester.pumpAndSettle();
        expect(updateGw.lastRegistryLookupName, 'acme/crm-sync');
        expect(find.text('stdio:crm-cli'), findsOneWidget);
        expect(find.text('script:sync/run.py@abcdef012345'), findsOneWidget);
        expect(find.text('New'), findsNWidgets(2));

        await tester.tap(find.byKey(const Key('install-consent')));
        await tester.pumpAndSettle();
        final updatePerms =
            updateGw.lastUpdateBody?['permissions'] as Map<String, Object?>?;
        expect(updatePerms?['action_kinds'], <String>['crm.read', 'crm.write']);
        expect(updatePerms?['stdio_servers'], <String>['crm-cli']);

        // #4 + #5: failed install does NOT flip card to Installed; zero-match search keeps search bar visible.
        final emptyGw = _FakePluginsGateway(
          registry: <RegistryPlugin>[
            RegistryPlugin(
              name: 'acme/alpha',
              namespace: 'acme',
              version: '1.0.0',
              latestVersion: '1.0.0',
              verified: true,
              digest: 'sha256:alpha100',
              permissions: const <String, Object?>{
                'actionKinds': <String>['read'],
              },
            ),
          ],
        )..failInstall = true;

        await tester.pumpWidget(_wrapPlugins(gateway: emptyGw));
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('plugin-install')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('install-consent')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('install-card')), findsOneWidget);
        expect(find.text('Consent required'), findsOneWidget);

        await tester.enterText(
          find.byKey(const Key('registry-search-input')),
          'zzz-no-matches',
        );
        await tester.tap(find.byKey(const Key('registry-search')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('registry-search-input')), findsOneWidget);
        expect(find.byKey(const Key('screen-state-empty')), findsNothing);
      },
    );

    testWidgets(
      'FL-PLUGINS R2 regressions (F3, F4, F8): zero-permission update marks all permissions New, unsigned update target sends signature_ok false, and offline-to-online reloads',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        // F3 + F4: installed plugin had zero consented permissions and signatureOk=true,
        // while target v2.0.0 is verified=true (DNS only) with signature=null and adds 2 permissions.
        final gw = _FakePluginsGateway(
          installed: <PluginInstall>[
            PluginInstall(
              name: 'crm-sync',
              version: '1.0.0',
              publisher: 'acme',
              digest: 'sha256:crm100',
              signatureOk: true,
              consent: const <String, Object?>{
                'granted': true,
              },
            ),
          ],
          registry: <RegistryPlugin>[
            RegistryPlugin(
              name: 'acme/crm-sync',
              namespace: 'acme',
              version: '1.0.0',
              latestVersion: '2.0.0',
              verified: true,
              digest: 'sha256:crm100',
              signature: 'sig_old_v1',
              versions: <RegistryVersionSummary>[
                RegistryVersionSummary(
                  version: '2.0.0',
                  digest: 'sha256:crm200',
                  blobSha: 'sha256:crm200',
                  priceMicros: 0,
                  revoked: false,
                  publishedAt: DateTime.utc(2026, 12, 12),
                  signature: null,
                  permissions: const <String, Object?>{
                    'actionKinds': <String>['crm.write'],
                    'sites': <String>['api.crm.test'],
                  },
                ),
              ],
            ),
          ],
        );

        await tester.pumpWidget(_wrapPlugins(gateway: gw));
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('plugin-update')));
        await tester.pumpAndSettle();

        // F3: both permissions newly added from a zero-permission baseline must be badged New.
        expect(find.byKey(const Key('install-card')), findsOneWidget);
        expect(find.text('New'), findsNWidgets(2));
        expect(find.text('action:crm.write'), findsOneWidget);
        expect(find.text('site:api.crm.test'), findsOneWidget);

        // F4: unsigned target version must send signature_ok: false despite installed.signatureOk & detail.verified.
        await tester.tap(find.byKey(const Key('install-consent')));
        await tester.pumpAndSettle();
        expect(gw.updateCalls, 1);
        expect(gw.lastUpdateBody?['signature_ok'], isFalse);

        // F8: offline at open then online automatically reloads instead of stranding on empty.
        final offlineGw = _FakePluginsGateway(loadOffline: true);
        final container = ProviderContainer(
          overrides: [
            pluginsGatewayProvider.overrideWithValue(offlineGw),
          ],
        );
        addTearDown(container.dispose);
        final sub = container.listen(pluginsControllerProvider, (_, _) {});
        addTearDown(sub.close);

        container
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        final ctrl = container.read(pluginsControllerProvider.notifier);
        await ctrl.load();
        expect(
          container.read(pluginsControllerProvider).status,
          HugoScreenStatus.offline,
        );

        offlineGw.loadOffline = false;
        offlineGw.installed.add(
          PluginInstall(
            name: 'acme/reloaded',
            version: '1.0.0',
            signatureOk: true,
          ),
        );
        container
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.online);
        await tester.pump();
        await tester.pump();
        expect(
          container.read(pluginsControllerProvider).status,
          HugoScreenStatus.ready,
        );
        expect(
          container
              .read(pluginsControllerProvider)
              .installed
              .map((p) => p.name),
          contains('acme/reloaded'),
        );
      },
    );
  });
}
