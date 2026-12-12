import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';

import '../api_provider.dart';
import '../cache/db.dart';
import '../logging.dart';
import 'repo_result.dart';

/// Cache-first-then-network repository for approvals backed by generated
/// [ApprovalsApi] and [HugoCacheDb].
class ApprovalRepository {
  ApprovalRepository({
    required HugoApi api,
    required this.cacheDb,
    required this.readAccountId,
    this.onConnectivityChanged,
    this.eventEmitter,
    DateTime Function()? clock,
  })  : _approvalsApi = api.getApprovalsApi(),
        _clock = clock ?? DateTime.now;

  final ApprovalsApi _approvalsApi;
  final HugoCacheDb cacheDb;
  final String Function() readAccountId;
  final void Function(ConnectivityStatus status)? onConnectivityChanged;
  final HugoDataEventEmitter? eventEmitter;
  final DateTime Function() _clock;

  static const String _listScopeKey = 'approvals:list';

  Stream<CachedSnapshot<List<Approval>>> watchApprovals({
    String? cursor,
    int? limit,
    String? status,
  }) {
    final accountId = readAccountId();
    return cacheThenNetworkStream<List<Approval>>(
      readCache: () =>
          cacheDb.listApprovals(accountId: accountId, status: status),
      readLastSynced: () async => (await cacheDb.getSyncMeta(
        accountId: accountId,
        scopeKey: _listScopeKey,
      ))
          ?.lastSyncedAt,
      fetchNetwork: () async {
        final resp = await _approvalsApi.listApprovals(
          cursor: cursor,
          limit: limit,
        );
        final items = resp.data?.items ?? const <Approval>[];
        final filtered = (status != null && status.isNotEmpty)
            ? items.where((a) => a.status == status).toList(growable: false)
            : List<Approval>.unmodifiable(items);
        return NetworkPage<List<Approval>>(
          filtered,
          nextCursor: resp.data?.nextCursor,
        );
      },
      writeCache: (fresh, syncedAt, nextCursor) async {
        await cacheDb.upsertApprovals(
          fresh,
          accountId: accountId,
          cachedAt: syncedAt,
        );
        await cacheDb.setSyncMeta(
          accountId: accountId,
          scopeKey: _listScopeKey,
          lastSyncedAt: syncedAt,
          nextCursor: nextCursor,
        );
      },
      onConnectivityChanged: onConnectivityChanged,
      eventEmitter: eventEmitter,
      accountId: accountId,
      clock: _clock,
    );
  }

  Stream<CachedSnapshot<Approval?>> watchApproval(String approvalId) {
    final accountId = readAccountId();
    final scopeKey = 'approvals:item:$approvalId';
    return cacheThenNetworkStream<Approval?>(
      readCache: () =>
          cacheDb.getApproval(approvalId, accountId: accountId),
      readLastSynced: () async => (await cacheDb.getSyncMeta(
        accountId: accountId,
        scopeKey: scopeKey,
      ))
          ?.lastSyncedAt,
      fetchNetwork: () async {
        final resp = await _approvalsApi.getApproval(approvalId: approvalId);
        return NetworkPage<Approval?>(resp.data);
      },
      writeCache: (fresh, syncedAt, nextCursor) async {
        if (fresh != null) {
          await cacheDb.upsertApproval(
            fresh,
            accountId: accountId,
            cachedAt: syncedAt,
          );
        }
        await cacheDb.setSyncMeta(
          accountId: accountId,
          scopeKey: scopeKey,
          lastSyncedAt: syncedAt,
          nextCursor: nextCursor,
        );
      },
      onConnectivityChanged: onConnectivityChanged,
      eventEmitter: eventEmitter,
      accountId: accountId,
      clock: _clock,
    );
  }

  Future<Approval> answerApproval(
    String approvalId,
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _approvalsApi.answerApproval(
        approvalId: approvalId,
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final approval = resp.data!;
      await cacheDb.upsertApproval(
        approval,
        accountId: readAccountId(),
        cachedAt: _clock().toUtc(),
      );
      return approval;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<void> applyEvent(HugoEvent event) async {
    switch (event) {
      case ApprovalRequestedEvent():
        await cacheDb.upsertApproval(
          Approval(
            id: event.data.id,
            runId: event.runId,
            toolCallId: event.data.toolCallId,
            kind: event.data.kind,
            summary: event.data.summary,
            detail: event.data.detail,
            status: 'pending',
            createdAt: event.at.toUtc(),
          ),
          accountId: event.accountId,
          cachedAt: _clock().toUtc(),
        );
      case ApprovalAnsweredEvent():
        final existing = await cacheDb.getApproval(
          event.data.id,
          accountId: event.accountId,
        );
        final answeredAt = event.data.answeredAt != null
            ? DateTime.tryParse(event.data.answeredAt!)?.toUtc()
            : event.at.toUtc();
        await cacheDb.upsertApproval(
          (existing ??
                  Approval(
                    id: event.data.id,
                    runId: event.runId,
                    kind: event.data.kind,
                    summary: event.data.summary,
                  ))
              .copyWith(
            status: 'answered',
            answer: event.data.answer,
            answeredBy: event.data.answeredBy,
            answeredAt: answeredAt,
          ),
          accountId: event.accountId,
          cachedAt: _clock().toUtc(),
        );
      default:
        break;
    }
  }
}

final approvalRepositoryProvider = Provider<ApprovalRepository>((ref) {
  return ApprovalRepository(
    api: ref.watch(hugoApiProvider),
    cacheDb: ref.watch(hugoCacheDbProvider),
    readAccountId: () => ref.read(activeAccountIdProvider),
    onConnectivityChanged: (status) {
      ref.read(connectivityStatusProvider.notifier).setStatus(status);
    },
    eventEmitter: ref.watch(hugoDataEventEmitterProvider),
  );
});

final approvalsSnapshotProvider =
    StreamProvider<CachedSnapshot<List<Approval>>>((ref) {
  return ref.watch(approvalRepositoryProvider).watchApprovals();
});

final approvalSnapshotProvider =
    StreamProvider.family<CachedSnapshot<Approval?>, String>((ref, approvalId) {
  return ref.watch(approvalRepositoryProvider).watchApproval(approvalId);
});
