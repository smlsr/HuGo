//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/user_byok_key.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'user_byok_key_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UserByokKeyList {
  /// Returns a new [UserByokKeyList] instance.
  UserByokKeyList({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<UserByokKey> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UserByokKeyList &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory UserByokKeyList.fromJson(Map<String, dynamic> json) => _$UserByokKeyListFromJson(json);

  Map<String, dynamic> toJson() => _$UserByokKeyListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

