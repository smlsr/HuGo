import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';
import 'package:uuid/uuid.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/api_provider.dart';
import '../../data/repos/repo_result.dart';

/// Generated [StorageApi] client sourced from [hugoApiProvider].
final storageApiProvider = Provider<StorageApi>((ref) {
  return ref.watch(hugoApiProvider).getStorageApi();
});

const int kBytesPerGigabyte = 1024 * 1024 * 1024;

@immutable
class StorageState {
  const StorageState({
    this.status = HugoScreenStatus.loading,
    this.summary,
    this.objects = const <StorageObject>[],
    this.selectedCategory,
    this.draftDefaultTier = StorageTier.cloud,
    this.draftCacheCapGb = 10,
    this.lastClearResult,
    this.statusMessage,
    this.errorMessage,
    this.isMutating = false,
  });

  final HugoScreenStatus status;
  final StorageSummary? summary;
  final List<StorageObject> objects;
  final StorageCategory? selectedCategory;
  final StorageTier draftDefaultTier;
  final int draftCacheCapGb;
  final ClearLocalCacheResult? lastClearResult;
  final String? statusMessage;
  final String? errorMessage;
  final bool isMutating;

  String? get activeDeviceId {
    final fromSummary = summary?.deviceId.trim();
    if (fromSummary != null && fromSummary.isNotEmpty) return fromSummary;
    return null;
  }

  List<StorageObject> get filteredObjects {
    final cat = selectedCategory;
    if (cat == null) return objects;
    return objects.where((o) => o.category == cat).toList(growable: false);
  }

  StorageState copyWith({
    HugoScreenStatus? status,
    StorageSummary? summary,
    List<StorageObject>? objects,
    StorageCategory? selectedCategory,
    bool clearCategory = false,
    StorageTier? draftDefaultTier,
    int? draftCacheCapGb,
    ClearLocalCacheResult? lastClearResult,
    String? statusMessage,
    bool clearStatusMessage = false,
    String? errorMessage,
    bool clearError = false,
    bool? isMutating,
  }) {
    return StorageState(
      status: status ?? this.status,
      summary: summary ?? this.summary,
      objects: objects ?? this.objects,
      selectedCategory:
          clearCategory ? null : (selectedCategory ?? this.selectedCategory),
      draftDefaultTier: draftDefaultTier ?? this.draftDefaultTier,
      draftCacheCapGb: draftCacheCapGb ?? this.draftCacheCapGb,
      lastClearResult: lastClearResult ?? this.lastClearResult,
      statusMessage:
          clearStatusMessage ? null : (statusMessage ?? this.statusMessage),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      isMutating: isMutating ?? this.isMutating,
    );
  }
}

class StorageController extends Notifier<StorageState> {
  static const Uuid _uuid = Uuid();
  int _generation = 0;

  @override
  StorageState build() {
    final activeAccountId = ref.watch(activeAccountIdProvider);
    final auth = ref.watch(authStateProvider);
    final buildGen = ++_generation;

    ref.listen<ConnectivityStatus>(connectivityStatusProvider, (prev, next) {
      if (!ref.mounted || _generation != buildGen) return;
      if (next == ConnectivityStatus.offline) {
        state = state.copyWith(status: HugoScreenStatus.offline);
      } else if (prev == ConnectivityStatus.offline &&
          next == ConnectivityStatus.online) {
        Future<void>.microtask(load);
      }
    });

    final initialOffline =
        ref.read(connectivityStatusProvider) == ConnectivityStatus.offline;
    if (auth.isSignedIn || activeAccountId.isEmpty) {
      Future<void>.microtask(load);
    }
    return StorageState(
      status:
          initialOffline ? HugoScreenStatus.offline : HugoScreenStatus.loading,
    );
  }

  Future<void> load({String? deviceId}) async {
    final gen = _generation;
    final api = ref.read(storageApiProvider);
    final connectivity = ref.read(connectivityStatusProvider);
    if (state.summary == null && state.objects.isEmpty) {
      state = state.copyWith(status: HugoScreenStatus.loading, clearError: true);
    }
    try {
      final summaryResp = await api.getStorageSummary(deviceId: deviceId);
      final objectsResp = await api.listStorageObjects(
        deviceId: deviceId,
        limit: 100,
      );
      if (!ref.mounted || _generation != gen) return;
      final summary = summaryResp.data;
      final items = objectsResp.data?.items ?? const <StorageObject>[];
      final isEmpty =
          summary == null || (summary.totalBytes == 0 && items.isEmpty);
      final nextStatus = connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : (isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready);
      final capGb = summary != null && summary.cacheCapBytes > 0
          ? (summary.cacheCapBytes / kBytesPerGigabyte).round().clamp(1, 1024)
          : state.draftCacheCapGb;
      state = state.copyWith(
        status: nextStatus,
        summary: summary,
        objects: items,
        draftDefaultTier: summary?.defaultTier ?? state.draftDefaultTier,
        draftCacheCapGb: capGb,
        clearError: true,
      );
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      if (_isOfflineError(err)) {
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          errorMessage: 'Offline — showing cached storage breakdown.',
        );
      } else {
        state = state.copyWith(
          status: HugoScreenStatus.error,
          errorMessage: _describeError(err),
        );
      }
    }
  }

  void toggleCategoryFilter(StorageCategory category) {
    if (state.selectedCategory == category) {
      state = state.copyWith(clearCategory: true);
    } else {
      state = state.copyWith(selectedCategory: category);
    }
  }

  void setDraftDefaultTier(StorageTier tier) {
    state = state.copyWith(
      draftDefaultTier: tier,
      clearStatusMessage: true,
      clearError: true,
    );
  }

  Future<void> savePolicy({required int cacheCapGb}) async {
    final deviceId = state.activeDeviceId;
    if (deviceId == null || deviceId.isEmpty) {
      state = state.copyWith(
        errorMessage:
            'No host device connected — storage policy requires an active device.',
      );
      return;
    }

    final gen = _generation;
    final api = ref.read(storageApiProvider);
    final clampedGb = cacheCapGb.clamp(1, 1024);
    state = state.copyWith(
      isMutating: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.putStoragePolicy(
        idempotencyKey: _uuid.v4(),
        putStoragePolicyRequest: PutStoragePolicyRequest(
          deviceId: deviceId,
          defaultTier: state.draftDefaultTier,
          cacheCapBytes: clampedGb * kBytesPerGigabyte,
          evictionPolicy: PutStoragePolicyRequestEvictionPolicyEnum.lruUnpinned,
          protectAuthProfiles: state.summary?.protectAuthProfiles ?? true,
        ),
      );
      if (!ref.mounted || _generation != gen) return;
      final saved = resp.data;
      final nextSummary = state.summary?.copyWith(
        defaultTier: saved?.defaultTier ?? state.draftDefaultTier,
        cacheCapBytes: saved?.cacheCapBytes ?? (clampedGb * kBytesPerGigabyte),
      );
      state = state.copyWith(
        summary: nextSummary,
        draftDefaultTier: saved?.defaultTier ?? state.draftDefaultTier,
        draftCacheCapGb: clampedGb,
        statusMessage:
            'Saved storage policy: default tier ${state.draftDefaultTier.value}, cap $clampedGb GB',
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

  Future<void> togglePin(StorageObject obj) async {
    final gen = _generation;
    final api = ref.read(storageApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = obj.pinned
          ? await api.unpinStorageObject(
              sha: obj.blobSha,
              idempotencyKey: _uuid.v4(),
              pinStorageObjectRequest:
                  PinStorageObjectRequest(deviceId: obj.deviceId),
            )
          : await api.pinStorageObject(
              sha: obj.blobSha,
              idempotencyKey: _uuid.v4(),
              pinStorageObjectRequest:
                  PinStorageObjectRequest(deviceId: obj.deviceId),
            );
      if (!ref.mounted || _generation != gen) return;
      final updated = resp.data ?? obj.copyWith(pinned: !obj.pinned);
      state = state.copyWith(
        objects: state.objects
            .map((o) => o.blobSha == updated.blobSha ? updated : o)
            .toList(growable: false),
        statusMessage: updated.pinned
            ? 'Pinned ${updated.blobSha} against LRU eviction'
            : 'Unpinned ${updated.blobSha}',
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

  Future<void> clearLocalCache({List<StorageCategory>? categories}) async {
    final gen = _generation;
    final api = ref.read(storageApiProvider);
    final targetDeviceId = state.activeDeviceId;
    state = state.copyWith(
      isMutating: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.clearLocalCache(
        idempotencyKey: _uuid.v4(),
        clearLocalCacheRequest: ClearLocalCacheRequest(
          deviceId: targetDeviceId,
          categories: categories?.map((c) => c.value).toList(growable: false),
        ),
      );
      if (!ref.mounted || _generation != gen) return;
      final result = resp.data;
      final resolvedDeviceId =
          (result?.deviceId.trim().isNotEmpty == true)
              ? result!.deviceId.trim()
              : targetDeviceId;
      // Authoritatively refresh summary and objects from backend so quota and
      // category usage stay in sync with server eviction accounting.
      StorageSummary? refreshedSummary = state.summary;
      List<StorageObject> refreshedObjects;
      try {
        final summaryResp =
            await api.getStorageSummary(deviceId: resolvedDeviceId);
        final objectsResp = await api.listStorageObjects(
          deviceId: resolvedDeviceId,
          limit: 100,
        );
        if (!ref.mounted || _generation != gen) return;
        refreshedSummary = summaryResp.data ?? state.summary;
        refreshedObjects = objectsResp.data?.items ??
            _filterClearedLocalCache(
              state.objects,
              deviceId: resolvedDeviceId,
              categories: categories,
            );
      } catch (_) {
        refreshedObjects = _filterClearedLocalCache(
          state.objects,
          deviceId: resolvedDeviceId,
          categories: categories,
        );
        if (result != null && refreshedSummary != null) {
          refreshedSummary = refreshedSummary.copyWith(
            localCacheBytes: result.remainingBytes,
          );
        }
      }
      state = state.copyWith(
        summary: refreshedSummary,
        objects: refreshedObjects,
        lastClearResult: result,
        statusMessage: result != null
            ? 'Cleared ${result.evictedCount} unpinned objects (${formatBytes(result.freedBytes)} freed; ${formatBytes(result.remainingBytes)} remaining); browser_auth_profiles protected.'
            : 'Local cache cleared; browser_auth_profiles protected.',
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

  static List<StorageObject> _filterClearedLocalCache(
    List<StorageObject> current, {
    String? deviceId,
    List<StorageCategory>? categories,
  }) {
    final evictedCats = categories?.toSet();
    return current.where((o) {
      if (o.tier != StorageTier.localCache) return true;
      if (deviceId != null &&
          deviceId.isNotEmpty &&
          o.deviceId.isNotEmpty &&
          o.deviceId != deviceId) {
        return true;
      }
      if (o.pinned || !o.cloudSynced) return true;
      if (evictedCats != null && !evictedCats.contains(o.category)) {
        return true;
      }
      return false;
    }).toList(growable: false);
  }

  static bool _isOfflineError(Object err) {
    if (err is SocketException) return true;
    if (err is DioException) {
      return err.type == DioExceptionType.connectionError ||
          err.type == DioExceptionType.connectionTimeout ||
          err.error is SocketException;
    }
    return false;
  }

  static String _describeError(Object err) {
    if (err is DioException) {
      return err.message ?? 'Storage API error (${err.response?.statusCode})';
    }
    return err.toString();
  }
}

String formatBytes(int bytes) {
  if (bytes >= kBytesPerGigabyte) {
    return '${(bytes / kBytesPerGigabyte).toStringAsFixed(1)} GB';
  }
  const mb = 1024 * 1024;
  if (bytes >= mb) {
    return '${(bytes / mb).toStringAsFixed(1)} MB';
  }
  if (bytes >= 1024) {
    return '${(bytes / 1024).toStringAsFixed(1)} KB';
  }
  return '$bytes B';
}

final storageControllerProvider =
    NotifierProvider.autoDispose<StorageController, StorageState>(
  StorageController.new,
);
