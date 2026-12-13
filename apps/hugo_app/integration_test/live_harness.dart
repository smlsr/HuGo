import 'package:flutter/foundation.dart' show BindingBase;
import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:integration_test/integration_test.dart';

/// Set via `--dart-define=INTEGRATION_LIVE=true` to run against the live seeded
/// stack (`https://hugo.localtest.me`) with zero mocked API/repository overrides.
const bool isLiveStackIntegration =
    bool.fromEnvironment('INTEGRATION_LIVE', defaultValue: false);

/// Ingress base URL used when [isLiveStackIntegration] is `true`.
const String liveStackBaseUrl = String.fromEnvironment(
  'HUGO_BASE_URL',
  defaultValue: 'https://hugo.localtest.me',
);

/// Bearer token minted via `hugo dev token --user owner@acme.test --account acme`
/// for live-stack runs while `/api/v1/auth/login` remains `501 planned` on main.
const String liveStackBearerToken = String.fromEnvironment(
  'HUGO_BEARER_TOKEN',
  defaultValue: '',
);

/// Seeded tenant account slug/ID for live-stack runs (`owner@acme.test` / `acme`).
const String liveStackAccountId = String.fromEnvironment(
  'HUGO_ACCOUNT_ID',
  defaultValue: 'acme',
);

/// Ensures [IntegrationTestWidgetsFlutterBinding] is initialized when invoked
/// standalone (`flutter test integration_test/...`), while cleanly preserving
/// [TestWidgetsFlutterBinding] when aggregated inside `flutter test` via
/// `test/features/integration_flows_test.dart`.
void ensureIntegrationBinding() {
  if (BindingBase.debugBindingType() == null) {
    IntegrationTestWidgetsFlutterBinding.ensureInitialized();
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
InMemoryAuthTokenStore createIntegrationTokenStore({bool signedIn = true}) {
  if (!signedIn) {
    return InMemoryAuthTokenStore();
  }
  final token = isLiveStackIntegration && liveStackBearerToken.isNotEmpty
      ? liveStackBearerToken
      : 'tok_owner_acme';
  final accountId = isLiveStackIntegration ? liveStackAccountId : 'acct_acme';
  return InMemoryAuthTokenStore(
    AuthSessionTokens(
      accessToken: token,
      refreshToken: 'ref_owner_acme',
      accountId: accountId,
    ),
  );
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
