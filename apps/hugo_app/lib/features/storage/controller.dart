import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';
import 'package:uuid/uuid.dart';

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

  @override
  StorageState build() {
    final connectivity = ref.watch(connectivityStatusProvider);
    Future<void>.microtask(load);
    return StorageState(
      status: connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : HugoScreenStatus.loading,
    );
  }

  Future<void> load({String? deviceId}) async {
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
      if (!ref.mounted) return;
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
      if (!ref.mounted) return;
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
    state = state.copyWith(draftDefaultTier: tier, clearStatusMessage: true);
  }

  Future<void> savePolicy({required int cacheCapGb}) async {
    final api = ref.read(storageApiProvider);
    final clampedGb = cacheCapGb.clamp(1, 1024);
    final deviceId = state.summary?.deviceId ?? 'dev_local';
    state = state.copyWith(isMutating: true, clearStatusMessage: true);
    try {
      final resp = await api.putStoragePolicy(
        idempotencyKey: _uuid.v4(),
        putStoragePolicyRequest: PutStoragePolicyRequest(
          deviceId: deviceId,
          defaultTier: state.draftDefaultTier,
          cacheCapBytes: clampedGb * kBytesPerGigabyte,
          evictionPolicy: PutStoragePolicyRequestEvictionPolicyEnum.lruUnpinned,
          protectAuthProfiles: true,
        ),
      );
      if (!ref.mounted) return;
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
      if (!ref.mounted) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

  Future<void> togglePin(StorageObject obj) async {
    final api = ref.read(storageApiProvider);
    state = state.copyWith(isMutating: true, clearStatusMessage: true);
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
      if (!ref.mounted) return;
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
      if (!ref.mounted) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

  Future<void> clearLocalCache({List<StorageCategory>? categories}) async {
    final api = ref.read(storageApiProvider);
    final deviceId = state.summary?.deviceId ?? 'dev_local';
    state = state.copyWith(isMutating: true, clearStatusMessage: true);
    try {
      final resp = await api.clearLocalCache(
        idempotencyKey: _uuid.v4(),
        clearLocalCacheRequest: ClearLocalCacheRequest(
          deviceId: deviceId,
          categories: categories?.map((c) => c.value).toList(growable: false),
        ),
      );
      if (!ref.mounted) return;
      final result = resp.data;
      final evictedCats = categories?.toSet();
      final remaining = state.objects.where((o) {
        if (o.pinned || !o.cloudSynced) return true;
        if (evictedCats != null && !evictedCats.contains(o.category)) {
          return true;
        }
        return false;
      }).toList(growable: false);
      state = state.copyWith(
        objects: remaining,
        lastClearResult: result,
        statusMessage: result != null
            ? 'Cleared ${result.evictedCount} unpinned objects (${formatBytes(result.freedBytes)} freed); browser_auth_profiles protected.'
            : 'Local cache cleared; browser_auth_profiles protected.',
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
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
    NotifierProvider<StorageController, StorageState>(
  StorageController.new,
);
