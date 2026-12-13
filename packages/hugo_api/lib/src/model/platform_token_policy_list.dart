//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_token_policy.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_token_policy_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformTokenPolicyList {
  /// Returns a new [PlatformTokenPolicyList] instance.
  PlatformTokenPolicyList({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<PlatformTokenPolicy> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformTokenPolicyList &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory PlatformTokenPolicyList.fromJson(Map<String, dynamic> json) => _$PlatformTokenPolicyListFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformTokenPolicyListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

