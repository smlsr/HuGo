//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_user_invite.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_user_invite_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformUserInviteList {
  /// Returns a new [PlatformUserInviteList] instance.
  PlatformUserInviteList({

    required  this.items,

    required  this.total,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<PlatformUserInvite> items;



          // minimum: 0
  @JsonKey(
    
    name: r'total',
    required: true,
    includeIfNull: false,
  )


  final int total;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformUserInviteList &&
      other.items == items &&
      other.total == total;

    @override
    int get hashCode =>
        items.hashCode +
        total.hashCode;

  factory PlatformUserInviteList.fromJson(Map<String, dynamic> json) => _$PlatformUserInviteListFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformUserInviteListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

