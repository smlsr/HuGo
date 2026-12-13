//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/user_byok_model.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'user_byok_model_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UserByokModelList {
  /// Returns a new [UserByokModelList] instance.
  UserByokModelList({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<UserByokModel> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UserByokModelList &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory UserByokModelList.fromJson(Map<String, dynamic> json) => _$UserByokModelListFromJson(json);

  Map<String, dynamic> toJson() => _$UserByokModelListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

