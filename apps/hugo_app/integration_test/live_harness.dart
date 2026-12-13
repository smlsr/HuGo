import 'dart:io'
    show HttpClient, HttpOverrides, Platform, SecurityContext, X509Certificate;

import 'package:flutter/foundation.dart' show BindingBase;
import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:integration_test/integration_test.dart';

const bool _defineLiveStackIntegration =
    bool.fromEnvironment('INTEGRATION_LIVE', defaultValue: false);

const String _defineLiveStackBaseUrl = String.fromEnvironment(
  'HUGO_BASE_URL',
  defaultValue: '',
);

const String _defineLiveStackBearerToken = String.fromEnvironment(
  'HUGO_BEARER_TOKEN',
  defaultValue: '',
);

const String _defineLiveStackAccessToken = String.fromEnvironment(
  'HUGO_ACCESS_TOKEN',
  defaultValue: '',
);

String _readEnvVar(String name) {
  final raw = Platform.environment[name];
  return raw == null ? '' : raw.trim();
}

/// Set via `--dart-define=INTEGRATION_LIVE=true` or `INTEGRATION_LIVE=1|true`
/// in the process environment to run against the live seeded stack
/// (`https://hugo.localtest.me`) with zero mocked API/repository overrides.
bool get isLiveStackIntegration {
  if (_defineLiveStackIntegration) {
    return true;
  }
  final envVal = _readEnvVar('INTEGRATION_LIVE').toLowerCase();
  return envVal == '1' || envVal == 'true';
}

/// Ingress base URL used when [isLiveStackIntegration] is `true`.
String get liveStackBaseUrl {
  if (_defineLiveStackBaseUrl.isNotEmpty) {
    return _defineLiveStackBaseUrl;
  }
  final envVal = _readEnvVar('HUGO_BASE_URL');
  if (envVal.isNotEmpty) {
    return envVal;
  }
  return 'https://hugo.localtest.me';
}

/// Bearer token minted via `hugo dev token --user owner@acme.test --account acme`
/// for live-stack runs. Accepts `--dart-define` or process environment variables
/// `HUGO_BEARER_TOKEN` and `HUGO_ACCESS_TOKEN`.
String get liveStackBearerToken {
  for (final candidate in <String>[
    _defineLiveStackBearerToken.trim(),
    _defineLiveStackAccessToken.trim(),
    _readEnvVar('HUGO_BEARER_TOKEN'),
    _readEnvVar('HUGO_ACCESS_TOKEN'),
  ]) {
    if (candidate.isNotEmpty) {
      return candidate;
    }
  }
  return '';
}

/// Seeded tenant account ULID (`seed/manifests/020-accounts.yaml`: `acme`).
const String seedAccountId = String.fromEnvironment(
  'HUGO_ACCOUNT_ID',
  defaultValue: '01J0000000000000000000ACME',
);

String get _resolvedAccountId {
  final envVal = _readEnvVar('HUGO_ACCOUNT_ID');
  return envVal.isNotEmpty ? envVal : seedAccountId;
}

/// Seeded primary bot ULID (`seed/manifests/110-bots.yaml`: `atlas`).
const String seedBotId = String.fromEnvironment(
  'HUGO_BOT_ID',
  defaultValue: '01J0SEED0000000000000B0T01',
);

/// Seeded primary conversation ULID (`seed/manifests/120-conversations.yaml`:
/// `Weekly CRM lead export`).
const String seedConversationId = String.fromEnvironment(
  'HUGO_CONVERSATION_ID',
  defaultValue: '01J0SEED000000000000C0NV01',
);

/// Ensures [IntegrationTestWidgetsFlutterBinding] is initialized when invoked
/// standalone (`flutter test integration_test/...`), while cleanly preserving
/// [TestWidgetsFlutterBinding] when aggregated inside `flutter test` via
/// `test/features/integration_flows_test.dart`.
void ensureIntegrationBinding() {
  if (BindingBase.debugBindingType() == null) {
    IntegrationTestWidgetsFlutterBinding.ensureInitialized();
  }
  if (isLiveStackIntegration) {
    final host = Uri.tryParse(liveStackBaseUrl)?.host.toLowerCase() ?? '';
    if (_isLocalDevHost(host)) {
      HttpOverrides.global = _LocalDevHttpOverrides(host);
    }
  }
}

bool _isLocalDevHost(String host) {
  return host == 'localhost' ||
      host == '127.0.0.1' ||
      host == '10.0.2.2' ||
      host == 'localtest.me' ||
      host.endsWith('.localtest.me');
}

class _LocalDevHttpOverrides extends HttpOverrides {
  _LocalDevHttpOverrides(this.allowedHost);

  final String allowedHost;

  @override
  HttpClient createHttpClient(SecurityContext? context) {
    final client = super.createHttpClient(context);
    client.badCertificateCallback =
        (X509Certificate cert, String host, int port) {
      final normalized = host.toLowerCase();
      return normalized == allowedHost || _isLocalDevHost(normalized);
    };
    return client;
  }
}

/// Builds live-stack [ProviderScope] overrides when [isLiveStackIntegration] is
/// `true` (zero mocked repositories, APIs, permissions, or auto-load flags).
List<dynamic> buildLiveStackOverrides({
  required String initialLocation,
  required InMemoryAuthTokenStore tokenStore,
  required HugoCacheDb cacheDb,
}) {
  return <dynamic>[
    hugoEndpointProvider.overrideWith(
      () => _FixedEndpointController(
        HugoEndpoint.cloud(Uri.parse(liveStackBaseUrl)),
      ),
    ),
    initialRouteLocationProvider.overrideWithValue(initialLocation),
    authTokenStoreProvider.overrideWithValue(tokenStore),
    hugoCacheDbProvider.overrideWithValue(cacheDb),
    buildInfoProvider.overrideWithValue(
      const UiBuildInfo(
        version: '0.1.0.80.123456789',
        baseVersion: '0.1.0',
        build: '80',
        commit: '1234567890abcdef1234567890abcdef12345678',
        shortHash: '123456789',
        buildDate: '2026-12-12T12:00:00Z',
      ),
    ),
  ];
}

class _FixedEndpointController extends HugoEndpointController {
  _FixedEndpointController(this._endpoint);

  final HugoEndpoint _endpoint;

  @override
  HugoEndpoint build() => _endpoint;
}

/// Seeds an [InMemoryAuthTokenStore] for live-stack or hermetic runs.
/// Fails fast when `INTEGRATION_LIVE=true` is run without `HUGO_BEARER_TOKEN`.
InMemoryAuthTokenStore createIntegrationTokenStore({bool signedIn = true}) {
  if (!signedIn) {
    return InMemoryAuthTokenStore();
  }
  final accountId = _resolvedAccountId;
  if (isLiveStackIntegration) {
    final token = liveStackBearerToken;
    if (token.isEmpty) {
      throw StateError(
        'INTEGRATION_LIVE=true requires --dart-define=HUGO_BEARER_TOKEN '
        'or HUGO_BEARER_TOKEN / HUGO_ACCESS_TOKEN env var '
        '(hugo dev token --user owner@acme.test --account acme).',
      );
    }
    return InMemoryAuthTokenStore(
      AuthSessionTokens(
        accessToken: token,
        accountId: accountId,
      ),
    );
  }
  return InMemoryAuthTokenStore(
    AuthSessionTokens(
      accessToken: 'tok_owner_acme',
      refreshToken: 'ref_owner_acme',
      accountId: accountId,
    ),
  );
}

/// Pumps frames in bounded increments until [finder] matches at least one
/// widget, avoiding bare `pumpAndSettle()` timeouts against live realtime
/// streams or animations.
Future<void> pumpUntilFound(
  WidgetTester tester,
  Finder finder, {
  Duration timeout = const Duration(seconds: 20),
  Duration step = const Duration(milliseconds: 100),
}) async {
  final deadline = DateTime.now().add(timeout);
  while (DateTime.now().isBefore(deadline)) {
    await tester.pump(step);
    if (finder.evaluate().isNotEmpty) {
      return;
    }
  }
  expect(finder, findsWidgets);
}

/// Asserts that the current screen settled into `ready` (never `error` or
/// `offline`).
void expectScreenReady(WidgetTester tester) {
  expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
  expect(find.byKey(const Key('screen-state-error')), findsNothing);
  expect(find.byKey(const Key('screen-state-offline')), findsNothing);
}

/// Configures a consistent desktop viewport for integration widget tests.
void configureIntegrationViewport(
  WidgetTester tester, {
  Size size = const Size(1280, 900),
}) {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1.0;
  addTearDown(() {
    tester.view.resetPhysicalSize();
    tester.view.resetDevicePixelRatio();
  });
}
