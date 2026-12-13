//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_user.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_user_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformUserList {
  /// Returns a new [PlatformUserList] instance.
  PlatformUserList({

    required  this.items,

    required  this.total,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<PlatformUser> items;



          // minimum: 0
  @JsonKey(
    
    name: r'total',
    required: true,
    includeIfNull: false,
  )


  final int total;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformUserList &&
      other.items == items &&
      other.total == total;

    @override
    int get hashCode =>
        items.hashCode +
        total.hashCode;

  factory PlatformUserList.fromJson(Map<String, dynamic> json) => _$PlatformUserListFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformUserListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

