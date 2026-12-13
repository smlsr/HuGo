import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/features/plugins/controller.dart';
import 'package:material_ui/material_ui.dart';

class _SeededPluginsGateway implements PluginsGateway {
  final List<PluginInstall> _installed = <PluginInstall>[];
  final List<RegistryPlugin> _registry = <RegistryPlugin>[
    RegistryPlugin(
      name: 'acme/crm-sync',
      namespace: 'acme',
      version: '1.0.0',
      latestVersion: '1.0.0',
      description: 'CRM plugin',
      verified: true,
      digest: 'sha256:crm100',
      signature: 'sig_crm_sync',
      permissions: const <String, Object?>{
        'actionKinds': <String>['crm.read'],
      },
    ),
  ];

  @override
  Future<List<PluginInstall>> listInstalledPlugins() async =>
      List<PluginInstall>.unmodifiable(_installed);

  @override
  Future<PluginInstall> getInstalledPlugin(String name) async =>
      _installed.firstWhere((p) => p.name == name);

  @override
  Future<PluginInstall> installPlugin(
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    final item = PluginInstall(
      name: body['name'] as String?,
      version: body['version'] as String?,
      publisher: body['publisher'] as String?,
      signatureOk: true,
    );
    _installed.add(item);
    return item;
  }

  @override
  Future<PluginInstall> updatePlugin(
    String name,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async =>
      _installed.first;

  @override
  Future<void> uninstallPlugin(String name, {String? idempotencyKey}) async {
    _installed.removeWhere((p) => p.name == name);
  }

  @override
  Future<List<RegistryPlugin>> searchRegistry({
    String? query,
    RegistryListing? listing,
  }) async =>
      List<RegistryPlugin>.unmodifiable(_registry);

  @override
  Future<RegistryPlugin> getRegistryPlugin(String name) async =>
      _registry.firstWhere((p) => p.name == name);

  @override
  Future<List<RegistryPlugin>> listRegistryVersions(String name) async =>
      List<RegistryPlugin>.unmodifiable(_registry);
}

void main() {
  testWidgets(
    'FL-PLUGINS integration AC1: signed-in owner@acme.test routes to /plugins and installs via consent card',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.plugins),
            authStateProvider.overrideWith(() => _SignedInAuthController()),
            shellPermissionsProvider.overrideWith(
              (ref) async => ShellPermissions.fromPairs(
                const <PermissionRequirement>[
                  PermissionRequirement('plugin', 'read'),
                  PermissionRequirement('registry', 'read'),
                  PermissionRequirement('plugin', 'admin'),
                ],
              ),
            ),
            pluginsGatewayProvider.overrideWithValue(_SeededPluginsGateway()),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('plugins-page')), findsOneWidget);
      await tester.tap(find.byKey(const Key('plugin-install')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('install-consent')));
      await tester.pumpAndSettle();
      expect(
        find.byKey(const Key('installed-plugin-crm-sync')),
        findsOneWidget,
      );
    },
  );
}

class _SignedInAuthController extends AuthStateController {
  @override
  AuthState build() => const AuthState.signedIn(
        accountId: 'acme',
        userId: 'usr_owner',
        displayName: 'owner@acme.test',
      );
}
