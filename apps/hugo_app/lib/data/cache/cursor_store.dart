import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';

import 'db.dart';

/// Tracks monotonic WebSocket event cursors per `(streamKey, deviceId)` with
/// synchronous in-memory visibility for immediate reconnect resume and
/// durable persistence in [HugoCacheDb].
class EventCursorStore {
  EventCursorStore(this._db);

  final HugoCacheDb _db;

  final Map<String, int> _streamMaxSeq = <String, int>{};
  final Map<String, Map<String, int>> _deviceMaxSeq =
      <String, Map<String, int>>{};
  final Map<String, Set<String>> _seenKeys = <String, Set<String>>{};
  final Map<String, int> _deviceCompactedFloor = <String, int>{};
  final Set<String> _loadedStreams = <String>{};

  static const int _maxSeenKeysPerStream = 4096;

  /// Loads the persisted `since` cursor for [streamKey] from [HugoCacheDb]
  /// (cached after the first load) and returns the highest known `seq`.
  Future<int> loadSince(String streamKey) async {
    if (!_loadedStreams.contains(streamKey)) {
      final rows = await _db.listCursorsForStream(streamKey);
      final perDevice =
          _deviceMaxSeq.putIfAbsent(streamKey, () => <String, int>{});
      var maxSeq = _streamMaxSeq[streamKey] ?? 0;
      for (final row in rows) {
        final existing = perDevice[row.deviceId] ?? 0;
        if (row.lastSeq > existing) {
          perDevice[row.deviceId] = row.lastSeq;
        }
        final floorKey = '$streamKey|${row.deviceId}';
        final prevFloor = _deviceCompactedFloor[floorKey] ?? -1;
        if (row.lastSeq > prevFloor) {
          _deviceCompactedFloor[floorKey] = row.lastSeq;
        }
        if (row.lastSeq > maxSeq) {
          maxSeq = row.lastSeq;
        }
      }
      _streamMaxSeq[streamKey] = maxSeq;
      _loadedStreams.add(streamKey);
    }
    return _streamMaxSeq[streamKey] ?? 0;
  }

  /// Synchronously returns the latest known `since` cursor for [streamKey].
  int peekSince(String streamKey) => _streamMaxSeq[streamKey] ?? 0;

  /// Synchronously checks whether `(deviceId, seq)` has already been seen on
  /// [streamKey], records it in memory if new, and schedules durable cursor
  /// advancement in [HugoCacheDb].
  ///
  /// Returns `true` when the event is new and should be fanned out; returns
  /// `false` when it is a duplicate replay.
  bool acceptAndRecord({
    required String streamKey,
    required String accountId,
    required String deviceId,
    required int seq,
    required int fence,
  }) {
    final seen = _seenKeys.putIfAbsent(streamKey, () => <String>{});
    final dedupKey = '$deviceId:$seq';
    final floorKey = '$streamKey|$deviceId';
    final floor = _deviceCompactedFloor[floorKey] ?? -1;

    if (seen.contains(dedupKey) || seq <= floor) {
      return false;
    }

    final perDevice =
        _deviceMaxSeq.putIfAbsent(streamKey, () => <String, int>{});
    final persistedHighWater = perDevice[deviceId];

    seen.add(dedupKey);
    if (seen.length > _maxSeenKeysPerStream) {
      _compactSeen(streamKey, deviceId, perDevice[deviceId] ?? seq);
    }

    if (persistedHighWater == null || seq > persistedHighWater) {
      perDevice[deviceId] = seq;
    }
    final currentMax = _streamMaxSeq[streamKey] ?? 0;
    if (seq > currentMax) {
      _streamMaxSeq[streamKey] = seq;
    }

    unawaited(
      _db.advanceCursor(
        streamKey: streamKey,
        accountId: accountId,
        deviceId: deviceId,
        seq: seq,
        fence: fence,
      ),
    );
    return true;
  }

  /// Clears in-memory cursor state (e.g. on logout or account switch).
  void clearMemory() {
    _streamMaxSeq.clear();
    _deviceMaxSeq.clear();
    _seenKeys.clear();
    _deviceCompactedFloor.clear();
    _loadedStreams.clear();
  }

  void _compactSeen(String streamKey, String deviceId, int highWater) {
    final seen = _seenKeys[streamKey];
    if (seen == null) return;
    final prefix = '$deviceId:';
    final newFloor = highWater - (_maxSeenKeysPerStream ~/ 4);
    if (newFloor <= 0) return;
    seen.removeWhere((entry) {
      if (!entry.startsWith(prefix)) return false;
      final parsed = int.tryParse(entry.substring(prefix.length));
      return parsed != null && parsed <= newFloor;
    });
    final floorKey = '$streamKey|$deviceId';
    final prev = _deviceCompactedFloor[floorKey] ?? -1;
    if (newFloor > prev) {
      _deviceCompactedFloor[floorKey] = newFloor;
    }
  }
}

final eventCursorStoreProvider = Provider<EventCursorStore>(
  (ref) => EventCursorStore(ref.watch(hugoCacheDbProvider)),
);
