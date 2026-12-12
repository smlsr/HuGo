//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/member_allocation.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_entitlement_overrides_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutEntitlementOverridesRequest {
  /// Returns a new [PutEntitlementOverridesRequest] instance.
  PutEntitlementOverridesRequest({

     this.reason,

     this.overrides,

     this.clear,

     this.memberAllocations,
  });

      /// Mandatory non-empty audit reason explaining why the operator is changing this account's overrides.
  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



      /// Map of canonical entitlement key to override JSON value; setting a key to `null` clears that override.
  @JsonKey(
    
    name: r'overrides',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? overrides;



      /// Optional list of entitlement override keys to remove and revert to plan defaults.
  @JsonKey(
    
    name: r'clear',
    required: false,
    includeIfNull: false,
  )


  final List<String>? clear;



      /// Optional organization per-member sub-allocations persisted under the `member_allocations` override key.
  @JsonKey(
    
    name: r'member_allocations',
    required: false,
    includeIfNull: false,
  )


  final List<MemberAllocation>? memberAllocations;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutEntitlementOverridesRequest &&
      other.reason == reason &&
      other.overrides == overrides &&
      other.clear == clear &&
      other.memberAllocations == memberAllocations;

    @override
    int get hashCode =>
        reason.hashCode +
        overrides.hashCode +
        clear.hashCode +
        memberAllocations.hashCode;

  factory PutEntitlementOverridesRequest.fromJson(Map<String, dynamic> json) => _$PutEntitlementOverridesRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutEntitlementOverridesRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

