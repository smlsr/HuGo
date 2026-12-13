// Ticket: CAP-CACHE-FL
import 'dart:async';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/features/storage/storage.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeStorageApi implements StorageApi {
  _FakeStorageApi({
    this.summary,
    List<StorageObject>? initialObjects,
    this.summaryCompleter,
    this.failWith,
  }) : objects = List<StorageObject>.from(initialObjects ?? <StorageObject>[]);

  StorageSummary? summary;
  final List<StorageObject> objects;
  final Completer<StorageSummary>? summaryCompleter;
  Object? failWith;
  List<String>? lastClearedCategories;
  ClearLocalCacheRequest? lastClearRequest;
  PutStoragePolicyRequest? lastPutPolicyRequest;

  Response<T> _ok<T>(T data, String path) => Response<T>(
        data: data,
        statusCode: 200,
        requestOptions: RequestOptions(path: path),
      );

  @override
  Future<Response<StorageSummary>> getStorageSummary({
    String? deviceId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    if (summaryCompleter != null) {
      return _ok(await summaryCompleter!.future, '/api/v1/storage/summary');
    }
    if (failWith != null) throw failWith!;
    return _ok(
      summary ??
          StorageSummary(
            deviceId: 'dev_laptop_1',
            defaultTier: StorageTier.cloud,
            cacheCapBytes: 10 * kBytesPerGigabyte,
            totalBytes: 0,
            localCacheBytes: 0,
            pinnedBytes: 0,
            evictableBytes: 0,
            protectAuthProfiles: true,
            categories: const <StorageCategoryUsage>[],
            updatedAt: DateTime.utc(2026, 12, 12, 12, 0),
          ),
      '/api/v1/storage/summary',
    );
  }

  @override
  Future<Response<StorageObjectList>> listStorageObjects({
    String? deviceId,
    StorageCategory? category,
    StorageTier? tier,
    bool? pinned,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    if (failWith != null) throw failWith!;
    return _ok(
      StorageObjectList(items: List<StorageObject>.from(objects)),
      '/api/v1/storage/objects',
    );
  }

  @override
  Future<Response<StoragePolicy>> putStoragePolicy({
    required PutStoragePolicyRequest putStoragePolicyRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    lastPutPolicyRequest = putStoragePolicyRequest;
    return _ok(
      StoragePolicy(
        id: 'sp_1',
        deviceId: putStoragePolicyRequest.deviceId,
        defaultTier: putStoragePolicyRequest.defaultTier ?? StorageTier.cloud,
        cacheCapBytes: putStoragePolicyRequest.cacheCapBytes,
        evictionPolicy: StoragePolicyEvictionPolicyEnum.lruUnpinned,
        protectAuthProfiles: true,
        updatedAt: DateTime.utc(2026, 12, 12, 12, 5),
      ),
      '/api/v1/storage/policy',
    );
  }

  @override
  Future<Response<StorageObject>> pinStorageObject({
    required String sha,
    String? idempotencyKey,
    PinStorageObjectRequest? pinStorageObjectRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final idx = objects.indexWhere((o) => o.blobSha == sha);
    objects[idx] = objects[idx].copyWith(pinned: true);
    return _ok(objects[idx], '/api/v1/storage/objects/$sha/pin');
  }

  @override
  Future<Response<StorageObject>> unpinStorageObject({
    required String sha,
    String? idempotencyKey,
    PinStorageObjectRequest? pinStorageObjectRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final idx = objects.indexWhere((o) => o.blobSha == sha);
    objects[idx] = objects[idx].copyWith(pinned: false);
    return _ok(objects[idx], '/api/v1/storage/objects/$sha/pin');
  }

  @override
  Future<Response<ClearLocalCacheResult>> clearLocalCache({
    String? idempotencyKey,
    ClearLocalCacheRequest? clearLocalCacheRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    lastClearRequest = clearLocalCacheRequest;
    lastClearedCategories = clearLocalCacheRequest?.categories;
    return _ok(
      ClearLocalCacheResult(
        deviceId: clearLocalCacheRequest?.deviceId ?? 'dev_laptop_1',
        evictedCount: 1,
        freedBytes: 512 * 1024 * 1024,
        remainingBytes: 128 * 1024 * 1024,
        skippedPinned: 1,
        skippedUnsynced: 0,
        protectedAuthProfilesKept: true,
      ),
      '/api/v1/storage/cache/clear',
    );
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

StorageSummary _seededSummary() => StorageSummary(
      deviceId: 'dev_laptop_1',
      defaultTier: StorageTier.cloud,
      cacheCapBytes: 10 * kBytesPerGigabyte,
      totalBytes: 2 * kBytesPerGigabyte,
      localCacheBytes: 1 * kBytesPerGigabyte,
      pinnedBytes: 256 * 1024 * 1024,
      evictableBytes: 768 * 1024 * 1024,
      protectAuthProfiles: true,
      categories: <StorageCategoryUsage>[
        for (final cat in StorageCategory.values)
          StorageCategoryUsage(
            category: cat,
            objectCount: 2,
            totalBytes: 128 * 1024 * 1024,
            pinnedBytes: 0,
            evictableBytes: 128 * 1024 * 1024,
          ),
      ],
      updatedAt: DateTime.utc(2026, 12, 12, 12, 0),
    );

List<StorageObject> _seededObjects() {
  final now = DateTime.utc(2026, 12, 12, 12, 0);
  return <StorageObject>[
    StorageObject(
      id: 'obj_1',
      deviceId: 'dev_laptop_1',
      blobSha: 'sha_art_001',
      category: StorageCategory.artifacts,
      tier: StorageTier.localCache,
      sizeBytes: 256 * 1024 * 1024,
      pinned: false,
      cloudSynced: true,
      lastAccessedAt: now,
    ),
    StorageObject(
      id: 'obj_2',
      deviceId: 'dev_laptop_1',
      blobSha: 'sha_log_002',
      category: StorageCategory.logsTemp,
      tier: StorageTier.localCache,
      sizeBytes: 128 * 1024 * 1024,
      pinned: false,
      cloudSynced: true,
      lastAccessedAt: now,
    ),
  ];
}

ShellPermissions _ownerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'storage:read',
          'storage:write',
          'storage:admin',
        ],
      },
    );

ShellPermissions _memberPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'storage:read',
          'storage:write',
        ],
      },
    );

Future<void> _pumpStorage(
  WidgetTester tester, {
  required _FakeStorageApi api,
  required ShellPermissions perms,
}) async {
  tester.view.physicalSize = const Size(1280, 1800);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(() {
    tester.view.resetPhysicalSize();
    tester.view.resetDevicePixelRatio();
  });

  await tester.pumpWidget(
    ProviderScope(
      key: UniqueKey(),
      overrides: [
        storageApiProvider.overrideWithValue(api),
        shellPermissionsProvider.overrideWith((ref) async => perms),
      ],
      child: MaterialApp(
        theme: HugoTheme.dark(),
        home: const Scaffold(body: StorageScreen()),
      ),
    ),
  );
}

void main() {
  testWidgets(
    'CAP-CACHE-FL AC1 renders all 5 states, 6 categories, protected auth badge, and exercises all S36 clickables',
    (WidgetTester tester) async {
      final completer = Completer<StorageSummary>();
      await _pumpStorage(
        tester,
        api: _FakeStorageApi(
          summaryCompleter: completer,
          initialObjects: _seededObjects(),
        ),
        perms: _ownerPerms(),
      );
      await tester.pump();
      expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
      completer.complete(_seededSummary());
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);

      // Empty
      await _pumpStorage(
        tester,
        api: _FakeStorageApi(initialObjects: const <StorageObject>[]),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      // Error
      await _pumpStorage(
        tester,
        api: _FakeStorageApi(failWith: StateError('500')),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      // Offline
      await _pumpStorage(
        tester,
        api: _FakeStorageApi(failWith: const SocketException('offline')),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);

      // Ready + all 6 categories + Protected from Clear Cache + clickables
      final api = _FakeStorageApi(
        summary: _seededSummary(),
        initialObjects: _seededObjects(),
      );
      await _pumpStorage(tester, api: api, perms: _ownerPerms());
      await tester.pumpAndSettle();

      expect(find.text('Protected from Clear Cache'), findsOneWidget);
      for (final cat in StorageCategory.values) {
        expect(
          find.byKey(ValueKey<String>('storage-category-filter-${cat.value}')),
          findsOneWidget,
        );
      }

      // 1-3: tier select, cache cap input, save policy
      await tester.tap(
        find.byKey(const ValueKey<String>('storage-tier-default-select')),
      );
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const ValueKey<String>('storage-cache-cap-input')),
        '20',
      );
      await tester.tap(
        find.byKey(const ValueKey<String>('storage-cache-save-btn')),
      );
      await tester.pumpAndSettle();
      expect(find.textContaining('default tier host, cap 20 GB'), findsOneWidget);

      // 4: pin object
      await tester.tap(
        find.byKey(const ValueKey<String>('storage-object-pin-sha_art_001')),
      );
      await tester.pumpAndSettle();
      expect(find.text('Pinned'), findsOneWidget);

      // 5: filter category + clear category
      await tester.tap(
        find.byKey(const ValueKey<String>('storage-category-filter-logs_temp')),
      );
      await tester.pumpAndSettle();
      await tester.tap(
        find.byKey(const ValueKey<String>('storage-clear-category')),
      );
      await tester.pumpAndSettle();
      await tester.tap(
        find.byKey(const ValueKey<String>('storage-clear-confirm')),
      );
      await tester.pumpAndSettle();
      expect(api.lastClearedCategories, equals(<String>['logs_temp']));

      // 6: clear full cache
      await tester.tap(
        find.byKey(const ValueKey<String>('storage-clear-cache-btn')),
      );
      await tester.pumpAndSettle();
      await tester.tap(
        find.byKey(const ValueKey<String>('storage-clear-confirm')),
      );
      await tester.pumpAndSettle();
      expect(
        find.textContaining('browser_auth_profiles protected'),
        findsOneWidget,
      );
    },
  );

  testWidgets(
    'CAP-CACHE-FL AC2 hides admin-only tier and cache cap policy edits when storage:admin is absent',
    (WidgetTester tester) async {
      final api = _FakeStorageApi(
        summary: _seededSummary(),
        initialObjects: _seededObjects(),
      );
      await _pumpStorage(tester, api: api, perms: _memberPerms());
      await tester.pumpAndSettle();

      expect(
        find.byKey(const ValueKey<String>('storage-tier-default-select')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey<String>('storage-cache-cap-input')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey<String>('storage-cache-save-btn')),
        findsNothing,
      );
      // Member with storage:write can still pin and clear unpinned cache.
      expect(
        find.byKey(const ValueKey<String>('storage-clear-cache-btn')),
        findsOneWidget,
      );
    },
  );

  testWidgets(
    'CAP-CACHE-FL AC4 disables policy save when summary.deviceId is absent (never sends dev_local) and omits deviceId on clear cache',
    (WidgetTester tester) async {
      final now = DateTime.utc(2026, 12, 12, 12, 0);
      final noDeviceSummary = StorageSummary(
        deviceId: '',
        defaultTier: StorageTier.cloud,
        cacheCapBytes: 10 * kBytesPerGigabyte,
        totalBytes: 2 * kBytesPerGigabyte,
        localCacheBytes: 1 * kBytesPerGigabyte,
        pinnedBytes: 0,
        evictableBytes: 1 * kBytesPerGigabyte,
        protectAuthProfiles: true,
        categories: const <StorageCategoryUsage>[],
        updatedAt: now,
      );
      final cloudObj = StorageObject(
        id: 'obj_cloud',
        deviceId: '',
        blobSha: 'sha_cloud_001',
        category: StorageCategory.artifacts,
        tier: StorageTier.cloud,
        sizeBytes: 64 * 1024 * 1024,
        pinned: false,
        cloudSynced: true,
        lastAccessedAt: now,
      );
      final api = _FakeStorageApi(
        summary: noDeviceSummary,
        initialObjects: <StorageObject>[cloudObj],
      );
      await _pumpStorage(tester, api: api, perms: _ownerPerms());
      await tester.pumpAndSettle();

      final saveBtn = tester.widget<HugoButton>(
        find.byKey(const ValueKey<String>('storage-cache-save-btn')),
      );
      expect(saveBtn.onPressed, isNull);
      expect(api.lastPutPolicyRequest, isNull);

      await tester.tap(
        find.byKey(const ValueKey<String>('storage-clear-cache-btn')),
      );
      await tester.pumpAndSettle();
      await tester.tap(
        find.byKey(const ValueKey<String>('storage-clear-confirm')),
      );
      await tester.pumpAndSettle();
      expect(api.lastClearRequest?.deviceId, isNull);
      // Cloud-tier object remains visible after local cache clear.
      expect(find.textContaining('sha_cloud_001'), findsOneWidget);
    },
  );

  test(
    'CAP-CACHE-FL AC3 verifies feature isolation and NFR compliance',
    () {
      final dir = Directory('lib/features/storage');
      final files = dir
          .listSync(recursive: true)
          .whereType<File>()
          .where((f) => f.path.endsWith('.dart'))
          .toList();
      expect(files, isNotEmpty);
      final forbidden = RegExp(
        r'(\brole\s*==|\bisAdmin\b|\bisOwner\b|factory\s+\w+\.fromJson|package:http/|Dio\s*\(|features/(?!storage/))',
      );
      for (final file in files) {
        expect(forbidden.hasMatch(file.readAsStringSync()), isFalse);
      }
    },
  );
}
