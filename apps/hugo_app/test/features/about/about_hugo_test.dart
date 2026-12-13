// Ticket: CAP-UI-VERSION-FOOTER
import 'dart:async';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/features/about/about.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_app/platform/sidecar/supervisor.dart';

UiBuildInfo _stampedBuildInfoFromDefines() => UiBuildInfo.resolve(
      baseVersion: '0.1.0',
      build: '42',
      commit: '9d6463c87ba2689428e5228e939e458c44136826',
      buildDate: '2026-12-12T18:00:00Z',
    );

FleetReport _fleetReportAt(String version, {String status = 'ok'}) =>
    FleetReport(
      status: status,
      service: 'hugo-cloud-api',
      mode: 'live',
      checkedAt: '2026-12-12T18:05:00Z',
      version: version,
      allUp: status == 'ok',
      allVersionMatch: status == 'ok',
      totalServices: 1,
      upServices: status == 'ok' ? 1 : 0,
      matchedServices: status == 'ok' ? 1 : 0,
      services: const <FleetServiceRow>[],
      runnerd: const <FleetServiceRow>[],
    );

void main() {
  group('CAP-UI-VERSION-FOOTER Flutter Desktop and Mobile About & Footer', () {
    testWidgets(
      'TestAC2: Desktop Settings and footer render app-version-footer, ui-version, and about-dialog with version, commit, platform, copy, and /health navigation',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 800);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(tester.view.resetPhysicalSize);
        addTearDown(tester.view.resetDevicePixelRatio);

        final stamped = _stampedBuildInfoFromDefines();
        String? copiedClipboardText;
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
            .setMockMethodCallHandler(SystemChannels.platform, (call) async {
          if (call.method == 'Clipboard.setData') {
            final args = call.arguments as Map<dynamic, dynamic>;
            copiedClipboardText = args['text'] as String?;
          }
          return null;
        });
        addTearDown(() {
          TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
              .setMockMethodCallHandler(SystemChannels.platform, null);
        });

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              buildInfoProvider.overrideWithValue(stamped),
              connectedHugodVersionProvider.overrideWithValue(stamped.version),
              initialRouteLocationProvider
                  .overrideWithValue(HugoRoutes.settings),
              authStateProvider.overrideWith(
                () => _SignedInAuthNotifier(),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => ShellPermissions.fromPairs(
                  const <PermissionRequirement>[
                    PermissionRequirement('self', 'read'),
                    PermissionRequirement('bot', 'read'),
                  ],
                ),
              ),
              fleetVersionFetcherProvider.overrideWithValue(
                () async => _fleetReportAt(stamped.version),
              ),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('settings-page')), findsOneWidget);
        expect(find.byKey(const Key('app-version-footer')), findsOneWidget);
        expect(
          tester.widget<Text>(find.byKey(const Key('ui-version'))).data,
          equals('v${stamped.version}'),
        );
        expect(find.byKey(const Key('about-dialog-open')), findsOneWidget);

        // Open About HuGo dialog from the persistent footer.
        await tester.tap(find.byKey(const Key('about-dialog-open')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('about-dialog')), findsOneWidget);
        expect(
          tester
              .widget<Text>(find.byKey(const Key('about-dialog-version')))
              .data,
          equals(stamped.version),
        );
        expect(find.text('#${stamped.build}'), findsOneWidget);
        expect(find.text(stamped.shortHash), findsOneWidget);
        expect(
          tester
              .widget<Text>(find.byKey(const Key('about-dialog-platform')))
              .data,
          equals(resolveClientPlatformLabel()),
        );
        expect(find.text('MATCH'), findsOneWidget);

        // Copy diagnostics string.
        await tester.tap(find.byKey(const Key('about-version-copy')));
        await tester.pumpAndSettle();
        expect(copiedClipboardText, isNotNull);
        expect(copiedClipboardText, contains(stamped.version));
        expect(copiedClipboardText, contains(stamped.shortHash));
        expect(copiedClipboardText, contains('MATCH'));
        expect(find.text('Copied'), findsOneWidget);

        // Open /health from About dialog.
        await tester.tap(find.byKey(const Key('about-open-health')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('system-health-page')), findsOneWidget);
      },
    );

    testWidgets(
      'TestAC2_MobileAndDrift: Mobile viewport renders Settings About button and DRIFT parity when fleet differs',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(390, 844);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(tester.view.resetPhysicalSize);
        addTearDown(tester.view.resetDevicePixelRatio);

        final stamped = _stampedBuildInfoFromDefines();
        final driftedVersion = '${stamped.baseVersion}.99.abcdef123';

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              buildInfoProvider.overrideWithValue(stamped),
              initialRouteLocationProvider
                  .overrideWithValue(HugoRoutes.settings),
              authStateProvider.overrideWith(
                () => _SignedInAuthNotifier(),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => ShellPermissions.fromPairs(
                  const <PermissionRequirement>[
                    PermissionRequirement('self', 'read'),
                  ],
                ),
              ),
              fleetVersionFetcherProvider.overrideWithValue(
                () async => _fleetReportAt(driftedVersion),
              ),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('app-version-footer')), findsOneWidget);
        expect(find.byKey(const Key('ui-version-update')), findsOneWidget);

        // Open About HuGo from Settings screen button.
        await tester.tap(find.byKey(const Key('settings-about-open')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('about-dialog')), findsOneWidget);
        expect(find.text('DRIFT'), findsOneWidget);
        expect(find.text(driftedVersion), findsOneWidget);
      },
    );

    testWidgets(
      'TestAC2_CommandPaletteDismissedBeforeAboutDialog: selecting About HuGo from command palette dismisses palette cleanly before opening About dialog',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 800);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(tester.view.resetPhysicalSize);
        addTearDown(tester.view.resetDevicePixelRatio);

        final stamped = _stampedBuildInfoFromDefines();

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              buildInfoProvider.overrideWithValue(stamped),
              initialRouteLocationProvider.overrideWithValue(HugoRoutes.roster),
              authStateProvider.overrideWith(() => _SignedInAuthNotifier()),
              shellPermissionsProvider.overrideWith(
                (ref) async => ShellPermissions.fromPairs(
                  const <PermissionRequirement>[
                    PermissionRequirement('self', 'read'),
                    PermissionRequirement('bot', 'read'),
                  ],
                ),
              ),
              fleetVersionFetcherProvider.overrideWithValue(
                () async => _fleetReportAt(stamped.version),
              ),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();

        // Open command palette, then pick About HuGo.
        await tester.tap(find.byKey(const Key('cmdk-open')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('cmdk-input')), findsOneWidget);
        expect(find.byKey(const Key('cmdk-item-about-hugo')), findsOneWidget);

        await tester.tap(find.byKey(const Key('cmdk-item-about-hugo')));
        await tester.pumpAndSettle();

        // About dialog is open and command palette is completely dismissed.
        expect(find.byKey(const Key('about-dialog')), findsOneWidget);
        expect(find.byKey(const Key('cmdk-input')), findsNothing);
      },
    );

    testWidgets(
      'TestAC2_ConnectedHugodVersionFromSidecarState: About dialog derives local hugod version from sidecarStateProvider',
      (WidgetTester tester) async {
        final stamped = _stampedBuildInfoFromDefines();
        final daemonVersion = '${stamped.baseVersion}.77.deadbeef1';

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              buildInfoProvider.overrideWithValue(stamped),
              sidecarStateProvider.overrideWith(
                (ref) => Stream<SidecarState>.value(
                  SidecarState(
                    status: SidecarStatus.running,
                    ownership: SidecarOwnership.managed,
                    daemonVersion: daemonVersion,
                  ),
                ),
              ),
              initialRouteLocationProvider
                  .overrideWithValue(HugoRoutes.settings),
              authStateProvider.overrideWith(() => _SignedInAuthNotifier()),
              shellPermissionsProvider.overrideWith(
                (ref) async => ShellPermissions.fromPairs(
                  const <PermissionRequirement>[
                    PermissionRequirement('self', 'read'),
                  ],
                ),
              ),
              fleetVersionFetcherProvider.overrideWithValue(
                () async => _fleetReportAt(stamped.version),
              ),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('about-dialog-open')));
        await tester.pumpAndSettle();

        expect(
          tester
              .widget<Text>(find.byKey(const Key('about-dialog-hugod-version')))
              .data,
          equals(daemonVersion),
        );
      },
    );

    testWidgets(
      'TestAC2_AboutDialogReactivelyUpdatesFleetParity: open About dialog updates live as fleetVersionStateProvider resolves and changes',
      (WidgetTester tester) async {
        final stamped = _stampedBuildInfoFromDefines();
        final driftedVersion = '${stamped.baseVersion}.100.feedface9';
        final initialProbe = Completer<FleetReport>();
        var probeCall = 0;

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              buildInfoProvider.overrideWithValue(stamped),
              fleetVersionCheckIntervalProvider.overrideWithValue(
                const Duration(minutes: 5),
              ),
              initialRouteLocationProvider
                  .overrideWithValue(HugoRoutes.settings),
              authStateProvider.overrideWith(() => _SignedInAuthNotifier()),
              shellPermissionsProvider.overrideWith(
                (ref) async => ShellPermissions.fromPairs(
                  const <PermissionRequirement>[
                    PermissionRequirement('self', 'read'),
                  ],
                ),
              ),
              fleetVersionFetcherProvider.overrideWithValue(() {
                probeCall += 1;
                if (probeCall == 1) {
                  return initialProbe.future;
                }
                return Future<FleetReport>.value(
                  _fleetReportAt(driftedVersion),
                );
              }),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pump();

        // Open About dialog BEFORE initial fleet probe finishes.
        await tester.tap(find.byKey(const Key('about-dialog-open')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('about-dialog')), findsOneWidget);
        expect(find.text('UNREACHABLE'), findsOneWidget);
        expect(
          tester
              .widget<Text>(find.byKey(const Key('about-dialog-api-version')))
              .data,
          equals('unreachable'),
        );

        // Complete the initial probe while the dialog remains open -> updates to MATCH.
        initialProbe.complete(_fleetReportAt(stamped.version));
        await tester.pumpAndSettle();

        expect(find.text('MATCH'), findsOneWidget);
        expect(
          tester
              .widget<Text>(find.byKey(const Key('about-dialog-api-version')))
              .data,
          equals(stamped.version),
        );

        // Next 5-minute probe sees drift while dialog is STILL open -> updates to DRIFT.
        await tester.pump(const Duration(minutes: 5));
        await tester.pumpAndSettle();

        expect(find.text('DRIFT'), findsOneWidget);
        expect(
          tester
              .widget<Text>(find.byKey(const Key('about-dialog-api-version')))
              .data,
          equals(driftedVersion),
        );
      },
    );

    test(
      'TestAC2_ZeroHardcodedVersions: UiBuildInfo.fromEnvironment() and lib/features/about contain zero hardcoded version literals',
      () {
        final envInfo = UiBuildInfo.fromEnvironment();
        expect(envInfo.version.split('.').length, equals(5));

        expect(
          resolveClientPlatformLabel(TargetPlatform.macOS),
          equals('macos'),
        );
        expect(
          resolveClientPlatformLabel(TargetPlatform.windows),
          equals('windows'),
        );
        expect(
          resolveClientPlatformLabel(TargetPlatform.linux),
          equals('linux'),
        );
        expect(resolveClientPlatformLabel(TargetPlatform.iOS), equals('ios'));
        expect(
          resolveClientPlatformLabel(TargetPlatform.android),
          equals('android'),
        );

        final appDir = Directory.current.path.endsWith('hugo_app')
            ? Directory.current
            : Directory('${Directory.current.path}/apps/hugo_app');
        final aboutDir = Directory('${appDir.path}/lib/features/about');
        final files = aboutDir
            .listSync(recursive: true)
            .whereType<File>()
            .where((f) => f.path.endsWith('.dart'))
            .toList(growable: false);
        expect(files, isNotEmpty);

        final hardcoded = RegExp(r'''['"]v?\d+\.\d+\.\d+\.\d+\.[0-9a-f]{7,}['"]''');
        for (final file in files) {
          expect(
            hardcoded.hasMatch(file.readAsStringSync()),
            isFalse,
            reason: '${file.path} must not hardcode a version literal',
          );
        }
      },
    );
  });
}

class _SignedInAuthNotifier extends AuthStateController {
  @override
  AuthState build() => const AuthState.signedIn(
        accountId: 'acct_acme',
        userId: 'usr_owner',
        displayName: 'Acme Owner',
      );
}
