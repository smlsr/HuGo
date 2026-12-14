//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/team_byok_key.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'team_byok_key_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeamByokKeyList {
  /// Returns a new [TeamByokKeyList] instance.
  TeamByokKeyList({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<TeamByokKey> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeamByokKeyList &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory TeamByokKeyList.fromJson(Map<String, dynamic> json) => _$TeamByokKeyListFromJson(json);

  Map<String, dynamic> toJson() => _$TeamByokKeyListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

