//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/token_policy.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'token_policy_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TokenPolicyList {
  /// Returns a new [TokenPolicyList] instance.
  TokenPolicyList({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<TokenPolicy> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TokenPolicyList &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory TokenPolicyList.fromJson(Map<String, dynamic> json) => _$TokenPolicyListFromJson(json);

  Map<String, dynamic> toJson() => _$TokenPolicyListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

