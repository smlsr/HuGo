//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/account_model_policy.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'account_model_policy_bundle.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AccountModelPolicyBundle {
  /// Returns a new [AccountModelPolicyBundle] instance.
  AccountModelPolicyBundle({

     this.defaultPolicy,

    required  this.items,
  });

  @JsonKey(
    
    name: r'default_policy',
    required: false,
    includeIfNull: false,
  )


  final AccountModelPolicy? defaultPolicy;



  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<AccountModelPolicy> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AccountModelPolicyBundle &&
      other.defaultPolicy == defaultPolicy &&
      other.items == items;

    @override
    int get hashCode =>
        defaultPolicy.hashCode +
        items.hashCode;

  factory AccountModelPolicyBundle.fromJson(Map<String, dynamic> json) => _$AccountModelPolicyBundleFromJson(json);

  Map<String, dynamic> toJson() => _$AccountModelPolicyBundleToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

