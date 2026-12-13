// Ticket: CAP-A2A-FL
import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:integration_test/integration_test.dart';
import 'package:material_ui/material_ui.dart';

const UiBuildInfo _buildInfo = UiBuildInfo(
  version: '0.1.0.80.123456789',
  baseVersion: '0.1.0',
  build: '80',
  commit: '1234567890abcdef1234567890abcdef12345678',
  shortHash: '123456789',
  buildDate: '2026-12-12T12:00:00Z',
);

Uri? _resolveLiveBaseUrl(Uri? override) {
  if (override != null) return override;
  const fromDefine = String.fromEnvironment('HUGO_BASE_URL');
  if (fromDefine.trim().isNotEmpty) return Uri.parse(fromDefine.trim());
  final fromEnv = Platform.environment['HUGO_BASE_URL']?.trim() ?? '';
  if (fromEnv.isNotEmpty) return Uri.parse(fromEnv);
  final liveFlag = Platform.environment['INTEGRATION_LIVE']?.trim() ?? '';
  if (liveFlag == '1' || liveFlag.toLowerCase() == 'true') {
    return Uri.parse('https://hugo.localtest.me');
  }
  return null;
}

class _AssignmentsWireAdapter implements HttpClientAdapter {
  _AssignmentsWireAdapter(this.items);

  final List<Assignment> items;
  final List<String> cancelledIds = <String>[];
  final List<String?> seenRootIds = <String?>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    final path = options.uri.path;
    final method = options.method.toUpperCase();

    if (method == 'GET' && path == '/api/v1/assignments') {
      final statusFilter = options.queryParameters['status']?.toString();
      final rootId = options.queryParameters['root_id']?.toString();
      if (rootId != null && rootId.isNotEmpty) {
        seenRootIds.add(rootId);
      }
      final filtered = items.where((a) {
        if (rootId != null && rootId.isNotEmpty && a.rootId != rootId) {
          return false;
        }
        if (statusFilter != null &&
            statusFilter.isNotEmpty &&
            a.status.value != statusFilter) {
          return false;
        }
        return true;
      }).toList(growable: false);

      final response = AssignmentListResponse(
        items: filtered,
        columns: AssignmentBoardColumns(
          open: filtered
              .where((a) => a.status == AssignmentStatusEnum.open)
              .toList(),
          working: filtered
              .where((a) => a.status == AssignmentStatusEnum.working)
              .toList(),
          waiting: filtered
              .where((a) => a.status == AssignmentStatusEnum.waiting)
              .toList(),
          done: filtered
              .where((a) => a.status == AssignmentStatusEnum.done)
              .toList(),
          failed: filtered
              .where((a) => a.status == AssignmentStatusEnum.failed)
              .toList(),
          cancelled: filtered
              .where((a) => a.status == AssignmentStatusEnum.cancelled)
              .toList(),
        ),
      );
      return _json(200, response.toJson());
    }

    if (method == 'GET' && path.startsWith('/api/v1/assignments/')) {
      final id = path.split('/').last;
      final found = items.firstWhere((a) => a.id == id);
      return _json(200, found.toJson());
    }

    if (method == 'POST' && path.endsWith('/cancel')) {
      final segments = path.split('/');
      final id = segments[segments.length - 2];
      cancelledIds.add(id);
      final idx = items.indexWhere((a) => a.id == id);
      items[idx] = items[idx].copyWith(
        status: AssignmentStatusEnum.cancelled,
      );
      return _json(200, items[idx].toJson());
    }

    return ResponseBody.fromString('{}', 404);
  }

  ResponseBody _json(int status, Map<String, Object?> payload) =>
      ResponseBody.fromString(
        jsonEncode(payload),
        status,
        headers: const <String, List<String>>{
          Headers.contentTypeHeader: <String>[Headers.jsonContentType],
        },
      );

  @override
  void close({bool force = false}) {}
}

void registerAssignmentsIntegrationTests({Uri? liveBaseUrl}) {
  testWidgets(
    'CAP-A2A-FL integration: /assignments filters, inspects full root_id tree + detail pane, and cancels via real AssignmentsApi',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final resolvedLive = _resolveLiveBaseUrl(liveBaseUrl);
      if (resolvedLive != null) {
        final accessToken = Platform.environment['HUGO_ACCESS_TOKEN'] ?? '';
        final refreshToken = Platform.environment['HUGO_REFRESH_TOKEN'] ?? '';
        final accountId = Platform.environment['HUGO_ACCOUNT_ID'] ?? 'acct_acme';
        final tokenStore = InMemoryAuthTokenStore(
          accessToken.isNotEmpty
              ? AuthSessionTokens(
                  accessToken: accessToken,
                  refreshToken: refreshToken,
                  accountId: accountId,
                )
              : null,
        );
        addTearDown(tokenStore.dispose);
        final dio = Dio(
          BaseOptions(
            baseUrl: resolvedLive.toString(),
            headers: <String, Object?>{
              if (accessToken.isNotEmpty) 'Authorization': 'Bearer $accessToken',
              if (accountId.isNotEmpty) 'X-Hugo-Account': accountId,
            },
          ),
        );
        final api = HugoApi(dio: dio);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              authTokenStoreProvider.overrideWithValue(tokenStore),
              hugoApiProvider.overrideWithValue(api),
              initialRouteLocationProvider
                  .overrideWithValue(HugoRoutes.assignments),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('assignments-page')), findsOneWidget);
        return;
      }

      final wire = _AssignmentsWireAdapter(<Assignment>[
        Assignment(
          id: 'asgn_01',
          rootId: 'asgn_01',
          rootRunId: 'run_100',
          requester: AssignmentParty(
            kind: AssignmentPartyKindEnum.bot,
            id: 'bot_atlas',
            botId: 'bot_atlas',
          ),
          assignee: AssignmentParty(
            kind: AssignmentPartyKindEnum.bot,
            id: 'bot_scout',
            botId: 'bot_scout',
          ),
          origin: AssignmentOriginEnum.person,
          policyMode: AssignmentPolicyModeEnum.ask,
          tainted: false,
          depth: 1,
          mode: AssignmentModeEnum.work,
          status: AssignmentStatusEnum.working,
          brief: 'Audit release checksums',
          payload: const <String, Object?>{'repo': 'HuGo'},
          artifactRefs: <ArtifactRef>[
            ArtifactRef(
              blobId: 'blob_sha256_manifest',
              sha256:
                  'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
              mimeType: 'text/plain',
              filename: 'sha256-manifest.txt',
              sizeBytes: 512,
            ),
          ],
          delegatedByUserId: 'usr_owner',
        ),
      ]);

      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = wire;
      final api = HugoApi(dio: dio);

      final tokenStore = InMemoryAuthTokenStore(
        const AuthSessionTokens(
          accessToken: 'tok_int_a2a',
          refreshToken: 'ref_int_a2a',
          accountId: 'acct_acme',
        ),
      );
      addTearDown(tokenStore.dispose);

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            hugoApiProvider.overrideWithValue(api),
            initialRouteLocationProvider.overrideWithValue(
              HugoRoutes.assignments,
            ),
            fleetVersionCheckIntervalProvider.overrideWithValue(Duration.zero),
            fleetVersionFetcherProvider.overrideWithValue(
              () async => FleetReport(
                status: 'ok',
                service: 'hugo-cloud-api',
                mode: 'live',
                checkedAt: '2026-12-12T12:00:00Z',
                version: _buildInfo.version,
                allUp: true,
                allVersionMatch: true,
                totalServices: 1,
                upServices: 1,
                matchedServices: 1,
                services: const <FleetServiceRow>[],
                runnerd: const <FleetServiceRow>[],
              ),
            ),
            shellPermissionsProvider.overrideWith(
              (ref) async => ShellPermissions.fromPairs(
                const <PermissionRequirement>[
                  PermissionRequirement('assignment', 'read'),
                  PermissionRequirement('assignment', 'write'),
                  PermissionRequirement('self', 'read'),
                ],
              ),
            ),
            allEventsProvider.overrideWith(
              (ref) => const Stream<HugoEvent>.empty(),
            ),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('assignments-page')), findsOneWidget);
      expect(find.byKey(const Key('assignment-row')), findsOneWidget);

      await tester.tap(find.byKey(const Key('assignment-row')));
      await tester.pumpAndSettle();

      expect(wire.seenRootIds, contains('asgn_01'));
      expect(find.byKey(const Key('assignment-detail-pane')), findsOneWidget);
      expect(find.textContaining('sha256-manifest.txt'), findsOneWidget);

      await tester.tap(find.byKey(const Key('assignment-cancel')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('assignment-cancel-confirm')));
      await tester.pumpAndSettle();

      expect(wire.cancelledIds, <String>['asgn_01']);
      expect(find.byKey(const Key('assignment-cancel')), findsNothing);
    },
  );
}

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();
  registerAssignmentsIntegrationTests();
}
