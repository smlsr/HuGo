//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/browser_backend_kind.dart';
import 'package:hugo_api/src/model/browser_routing_mode.dart';
import 'package:hugo_api/src/model/browser_screenshot_mode.dart';
import 'package:hugo_api/src/model/browser_offline_fallback.dart';
import 'package:hugo_api/src/model/browser_routing_rule.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'browser_routing_policy.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BrowserRoutingPolicy {
  /// Returns a new [BrowserRoutingPolicy] instance.
  BrowserRoutingPolicy({

    required  this.id,

    required  this.scope,

     this.botId,

    required  this.mode,

     this.backendOrder,

    required  this.offlineFallback,

    required  this.snapshotFirst,

    required  this.screenshotMode,

    required  this.rules,

     this.inheritsOrgDefault,

    required  this.version,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'scope',
    required: true,
    includeIfNull: false,
  )


  final BrowserRoutingPolicyScopeEnum scope;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'mode',
    required: true,
    includeIfNull: false,
  )


  final BrowserRoutingMode mode;



  @JsonKey(
    
    name: r'backend_order',
    required: false,
    includeIfNull: false,
  )


  final List<BrowserBackendKind>? backendOrder;



  @JsonKey(
    
    name: r'offline_fallback',
    required: true,
    includeIfNull: false,
  )


  final BrowserOfflineFallback offlineFallback;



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
    
    name: r'rules',
    required: true,
    includeIfNull: false,
  )


  final List<BrowserRoutingRule> rules;



  @JsonKey(
    
    name: r'inherits_org_default',
    required: false,
    includeIfNull: false,
  )


  final bool? inheritsOrgDefault;



  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BrowserRoutingPolicy &&
      other.id == id &&
      other.scope == scope &&
      other.botId == botId &&
      other.mode == mode &&
      other.backendOrder == backendOrder &&
      other.offlineFallback == offlineFallback &&
      other.snapshotFirst == snapshotFirst &&
      other.screenshotMode == screenshotMode &&
      other.rules == rules &&
      other.inheritsOrgDefault == inheritsOrgDefault &&
      other.version == version &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        scope.hashCode +
        botId.hashCode +
        mode.hashCode +
        backendOrder.hashCode +
        offlineFallback.hashCode +
        snapshotFirst.hashCode +
        screenshotMode.hashCode +
        rules.hashCode +
        inheritsOrgDefault.hashCode +
        version.hashCode +
        updatedAt.hashCode;

  factory BrowserRoutingPolicy.fromJson(Map<String, dynamic> json) => _$BrowserRoutingPolicyFromJson(json);

  Map<String, dynamic> toJson() => _$BrowserRoutingPolicyToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum BrowserRoutingPolicyScopeEnum {
@JsonValue(r'org')
org(r'org'),
@JsonValue(r'bot')
bot(r'bot');

const BrowserRoutingPolicyScopeEnum(this.value);

final String value;

@override
String toString() => value;
}


