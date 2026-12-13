import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:hugo_attention/hugo_attention.dart';

import '../../app/router.dart';
import '../native/links.dart';

/// Home-screen widget snapshot pushed to iOS WidgetKit and Android AppWidget.
@immutable
class HugoMobileWidgetData {
  const HugoMobileWidgetData({
    required this.attentionState,
    required this.statusLabel,
    required this.accessibleLabel,
    required this.pendingApprovals,
    required this.activeRuns,
    required this.badgeCount,
    required this.primaryRoute,
    this.badgeText,
  });

  final AttentionState attentionState;
  final String statusLabel;
  final String accessibleLabel;
  final int pendingApprovals;
  final int activeRuns;
  final int badgeCount;
  final String? badgeText;
  final String primaryRoute;

  Map<String, Object?> toJson() => <String, Object?>{
    'attention_state': attentionState.wireName,
    'status_label': statusLabel,
    'accessible_label': accessibleLabel,
    'pending_approvals': pendingApprovals,
    'active_runs': activeRuns,
    'badge_count': badgeCount,
    if (badgeText != null) 'badge_text': badgeText,
    'primary_route': primaryRoute,
  };
}

/// iOS ActivityKit Live Activity / Dynamic Island state for an active run.
/// Always carries an explicit text label alongside `attentionState` so color
/// is never the sole indicator (`D-052`).
@immutable
class HugoLiveActivityPayload {
  const HugoLiveActivityPayload({
    required this.runId,
    required this.botName,
    required this.stepTitle,
    required this.attentionState,
    required this.statusLabel,
    required this.progress,
    required this.deepLink,
    this.pendingApprovals = 0,
  });

  final String runId;
  final String botName;
  final String stepTitle;
  final AttentionState attentionState;
  final String statusLabel;
  final double progress;
  final String deepLink;
  final int pendingApprovals;

  Map<String, Object?> toJson() => <String, Object?>{
    'run_id': runId,
    'bot_name': botName,
    'step_title': stepTitle,
    'attention_state': attentionState.wireName,
    'status_label': statusLabel,
    'progress': progress.clamp(0.0, 1.0),
    'deep_link': deepLink,
    'pending_approvals': pendingApprovals,
  };
}

/// Platform adapter bridging WidgetKit / Android AppWidget and ActivityKit.
abstract interface class HugoMobileWidgetsAdapter {
  Future<void> updateHomeWidget(HugoMobileWidgetData data);
  Future<void> upsertLiveActivity(HugoLiveActivityPayload payload);
  Future<void> endLiveActivity(String runId);
}

class MethodChannelHugoMobileWidgetsAdapter
    implements HugoMobileWidgetsAdapter {
  MethodChannelHugoMobileWidgetsAdapter({MethodChannel? channel})
      : _channel = channel ?? const MethodChannel('ai.hugo.app/mobile_widgets');

  final MethodChannel _channel;

  @override
  Future<void> updateHomeWidget(HugoMobileWidgetData data) async {
    await _channel.invokeMethod<void>('updateHomeWidget', data.toJson());
  }

  @override
  Future<void> upsertLiveActivity(HugoLiveActivityPayload payload) async {
    await _channel.invokeMethod<void>('upsertLiveActivity', payload.toJson());
  }

  @override
  Future<void> endLiveActivity(String runId) async {
    await _channel.invokeMethod<void>('endLiveActivity', <String, Object?>{
      'run_id': runId,
    });
  }
}

class FakeHugoMobileWidgetsAdapter implements HugoMobileWidgetsAdapter {
  final List<HugoMobileWidgetData> widgetUpdates = <HugoMobileWidgetData>[];
  final Map<String, HugoLiveActivityPayload> activeLiveActivities =
      <String, HugoLiveActivityPayload>{};
  final List<String> endedRunIds = <String>[];

  @override
  Future<void> updateHomeWidget(HugoMobileWidgetData data) async {
    widgetUpdates.add(data);
  }

  @override
  Future<void> upsertLiveActivity(HugoLiveActivityPayload payload) async {
    activeLiveActivities[payload.runId] = payload;
  }

  @override
  Future<void> endLiveActivity(String runId) async {
    activeLiveActivities.remove(runId);
    endedRunIds.add(runId);
  }
}

/// Syncs iOS WidgetKit, Android AppWidget, and ActivityKit Live Activities
/// directly from `packages/hugo_attention` snapshots.
class HugoMobileWidgetsController {
  HugoMobileWidgetsController({required this.adapter});

  final HugoMobileWidgetsAdapter adapter;
  final Set<String> _liveRunIds = <String>{};

  Future<HugoMobileWidgetData> syncHomeWidget(AttentionSnapshot snapshot) async {
    final data = HugoMobileWidgetData(
      attentionState: snapshot.state,
      statusLabel: snapshot.shortLabel,
      accessibleLabel: snapshot.accessibleLabel,
      pendingApprovals: snapshot.totals.attentionNeeded,
      activeRuns: snapshot.totals.working,
      badgeCount: snapshot.badgeCount,
      badgeText: snapshot.badgeText,
      primaryRoute:
          sanitizeInternalAppRoute(snapshot.primaryTarget?.route) ??
          HugoRoutes.approvals,
    );
    await adapter.updateHomeWidget(data);
    return data;
  }

  Future<HugoLiveActivityPayload> updateRunLiveActivity({
    required String runId,
    required String botId,
    required String botName,
    required String conversationId,
    required String stepTitle,
    required AttentionSnapshot snapshot,
    double progress = 0.0,
  }) async {
    final payload = HugoLiveActivityPayload(
      runId: runId,
      botName: botName,
      stepTitle: stepTitle,
      attentionState: snapshot.state,
      statusLabel: snapshot.badgeText != null
          ? '${snapshot.shortLabel} (${snapshot.badgeText})'
          : snapshot.shortLabel,
      progress: progress.clamp(0.0, 1.0),
      deepLink: 'hugo://bots/$botId/c/$conversationId',
      pendingApprovals: snapshot.totals.attentionNeeded,
    );
    _liveRunIds.add(runId);
    await adapter.upsertLiveActivity(payload);
    return payload;
  }

  Future<void> finishRunLiveActivity(String runId) async {
    _liveRunIds.remove(runId);
    await adapter.endLiveActivity(runId);
  }

  Future<void> clearAllOnLogout() async {
    for (final runId in _liveRunIds.toList(growable: false)) {
      await adapter.endLiveActivity(runId);
    }
    _liveRunIds.clear();
    await syncHomeWidget(
      computeAttentionState(const AttentionSignals(online: true)),
    );
  }
}
