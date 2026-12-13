//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/discovered_integration.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'integration_discover_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class IntegrationDiscoverResponse {
  /// Returns a new [IntegrationDiscoverResponse] instance.
  IntegrationDiscoverResponse({

    required  this.domain,

    required  this.routingMode,

    required  this.autoInstall,

     this.policyReason,

    required  this.items,
  });

  @JsonKey(
    
    name: r'domain',
    required: true,
    includeIfNull: false,
  )


  final String domain;



  @JsonKey(
    
    name: r'routing_mode',
    required: true,
    includeIfNull: false,
  )


  final IntegrationDiscoverResponseRoutingModeEnum routingMode;



  @JsonKey(
    
    name: r'auto_install',
    required: true,
    includeIfNull: false,
  )


  final bool autoInstall;



  @JsonKey(
    
    name: r'policy_reason',
    required: false,
    includeIfNull: false,
  )


  final String? policyReason;



  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<DiscoveredIntegration> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is IntegrationDiscoverResponse &&
      other.domain == domain &&
      other.routingMode == routingMode &&
      other.autoInstall == autoInstall &&
      other.policyReason == policyReason &&
      other.items == items;

    @override
    int get hashCode =>
        domain.hashCode +
        routingMode.hashCode +
        autoInstall.hashCode +
        policyReason.hashCode +
        items.hashCode;

  factory IntegrationDiscoverResponse.fromJson(Map<String, dynamic> json) => _$IntegrationDiscoverResponseFromJson(json);

  Map<String, dynamic> toJson() => _$IntegrationDiscoverResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum IntegrationDiscoverResponseRoutingModeEnum {
@JsonValue(r'digital_preferred')
digitalPreferred(r'digital_preferred'),
@JsonValue(r'ask_on_discover')
askOnDiscover(r'ask_on_discover'),
@JsonValue(r'force_browser')
forceBrowser(r'force_browser'),
@JsonValue(r'digital_only')
digitalOnly(r'digital_only');

const IntegrationDiscoverResponseRoutingModeEnum(this.value);

final String value;

@override
String toString() => value;
}


