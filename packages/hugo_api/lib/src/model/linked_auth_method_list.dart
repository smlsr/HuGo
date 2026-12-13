//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/linked_auth_method.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'linked_auth_method_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class LinkedAuthMethodList {
  /// Returns a new [LinkedAuthMethodList] instance.
  LinkedAuthMethodList({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<LinkedAuthMethod> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is LinkedAuthMethodList &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory LinkedAuthMethodList.fromJson(Map<String, dynamic> json) => _$LinkedAuthMethodListFromJson(json);

  Map<String, dynamic> toJson() => _$LinkedAuthMethodListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

