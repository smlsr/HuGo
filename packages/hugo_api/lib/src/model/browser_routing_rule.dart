//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/browser_backend_kind.dart';
import 'package:hugo_api/src/model/browser_routing_mode.dart';
import 'package:hugo_api/src/model/browser_offline_fallback.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'browser_routing_rule.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BrowserRoutingRule {
  /// Returns a new [BrowserRoutingRule] instance.
  BrowserRoutingRule({

     this.id,

    required  this.priority,

    required  this.domainPattern,

    required  this.mode,

     this.backendOrder,

    required  this.offlineFallback,

     this.stickyProxy,

     this.proxyCountry,

     this.persistentContext,

     this.locked,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'priority',
    required: true,
    includeIfNull: false,
  )


  final int priority;



  @JsonKey(
    
    name: r'domain_pattern',
    required: true,
    includeIfNull: false,
  )


  final String domainPattern;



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
    
    name: r'locked',
    required: false,
    includeIfNull: false,
  )


  final bool? locked;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BrowserRoutingRule &&
      other.id == id &&
      other.priority == priority &&
      other.domainPattern == domainPattern &&
      other.mode == mode &&
      other.backendOrder == backendOrder &&
      other.offlineFallback == offlineFallback &&
      other.stickyProxy == stickyProxy &&
      other.proxyCountry == proxyCountry &&
      other.persistentContext == persistentContext &&
      other.locked == locked &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        priority.hashCode +
        domainPattern.hashCode +
        mode.hashCode +
        backendOrder.hashCode +
        offlineFallback.hashCode +
        stickyProxy.hashCode +
        proxyCountry.hashCode +
        persistentContext.hashCode +
        locked.hashCode +
        createdAt.hashCode;

  factory BrowserRoutingRule.fromJson(Map<String, dynamic> json) => _$BrowserRoutingRuleFromJson(json);

  Map<String, dynamic> toJson() => _$BrowserRoutingRuleToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

