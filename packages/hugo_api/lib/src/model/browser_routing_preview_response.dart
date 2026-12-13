//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/browser_backend_kind.dart';
import 'package:hugo_api/src/model/browser_routing_mode.dart';
import 'package:hugo_api/src/model/browser_screenshot_mode.dart';
import 'package:hugo_api/src/model/browser_tier.dart';
import 'package:hugo_api/src/model/browser_offline_fallback.dart';
import 'package:hugo_api/src/model/browser_runs_on.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'browser_routing_preview_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BrowserRoutingPreviewResponse {
  /// Returns a new [BrowserRoutingPreviewResponse] instance.
  BrowserRoutingPreviewResponse({

    required  this.tier,

    required  this.mode,

    required  this.backendKind,

     this.backendId,

     this.fallbackOrder,

    required  this.runsOn,

     this.offlineAction,

     this.matchedRuleId,

     this.matchedScope,

     this.locked,

    required  this.snapshotFirst,

    required  this.screenshotMode,

     this.stickyProxy,

     this.proxyCountry,

     this.persistentContext,

     this.reason,
  });

  @JsonKey(
    
    name: r'tier',
    required: true,
    includeIfNull: false,
  )


  final BrowserTier tier;



  @JsonKey(
    
    name: r'mode',
    required: true,
    includeIfNull: false,
  )


  final BrowserRoutingMode mode;



  @JsonKey(
    
    name: r'backend_kind',
    required: true,
    includeIfNull: false,
  )


  final BrowserBackendKind backendKind;



  @JsonKey(
    
    name: r'backend_id',
    required: false,
    includeIfNull: false,
  )


  final String? backendId;



  @JsonKey(
    
    name: r'fallback_order',
    required: false,
    includeIfNull: false,
  )


  final List<BrowserBackendKind>? fallbackOrder;



  @JsonKey(
    
    name: r'runs_on',
    required: true,
    includeIfNull: false,
  )


  final BrowserRunsOn runsOn;



  @JsonKey(
    
    name: r'offline_action',
    required: false,
    includeIfNull: false,
  )


  final BrowserOfflineFallback? offlineAction;



  @JsonKey(
    
    name: r'matched_rule_id',
    required: false,
    includeIfNull: false,
  )


  final String? matchedRuleId;



  @JsonKey(
    
    name: r'matched_scope',
    required: false,
    includeIfNull: false,
  )


  final String? matchedScope;



  @JsonKey(
    
    name: r'locked',
    required: false,
    includeIfNull: false,
  )


  final bool? locked;



  @JsonKey(
    
    name: r'snapshot_first',
    required: true,
    includeIfNull: false,
  )


  final bool snapshotFirst;



  @JsonKey(
    
    name: r'screenshot_mode',
    required: true,
    includeIfNull: false,
  )


  final BrowserScreenshotMode screenshotMode;



  @JsonKey(
    
    name: r'sticky_proxy',
    required: false,
    includeIfNull: false,
  )


  final bool? stickyProxy;



  @JsonKey(
    
    name: r'proxy_country',
    required: false,
    includeIfNull: false,
  )


  final String? proxyCountry;



  @JsonKey(
    
    name: r'persistent_context',
    required: false,
    includeIfNull: false,
  )


  final bool? persistentContext;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BrowserRoutingPreviewResponse &&
      other.tier == tier &&
      other.mode == mode &&
      other.backendKind == backendKind &&
      other.backendId == backendId &&
      other.fallbackOrder == fallbackOrder &&
      other.runsOn == runsOn &&
      other.offlineAction == offlineAction &&
      other.matchedRuleId == matchedRuleId &&
      other.matchedScope == matchedScope &&
      other.locked == locked &&
      other.snapshotFirst == snapshotFirst &&
      other.screenshotMode == screenshotMode &&
      other.stickyProxy == stickyProxy &&
      other.proxyCountry == proxyCountry &&
      other.persistentContext == persistentContext &&
      other.reason == reason;

    @override
    int get hashCode =>
        tier.hashCode +
        mode.hashCode +
        backendKind.hashCode +
        backendId.hashCode +
        fallbackOrder.hashCode +
        runsOn.hashCode +
        offlineAction.hashCode +
        matchedRuleId.hashCode +
        matchedScope.hashCode +
        locked.hashCode +
        snapshotFirst.hashCode +
        screenshotMode.hashCode +
        stickyProxy.hashCode +
        proxyCountry.hashCode +
        persistentContext.hashCode +
        reason.hashCode;

  factory BrowserRoutingPreviewResponse.fromJson(Map<String, dynamic> json) => _$BrowserRoutingPreviewResponseFromJson(json);

  Map<String, dynamic> toJson() => _$BrowserRoutingPreviewResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

