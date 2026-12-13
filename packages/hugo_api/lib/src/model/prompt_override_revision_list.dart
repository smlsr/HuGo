//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_override_revision.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_override_revision_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptOverrideRevisionList {
  /// Returns a new [PromptOverrideRevisionList] instance.
  PromptOverrideRevisionList({

    required  this.items,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<PromptOverrideRevision> items;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptOverrideRevisionList &&
      other.items == items &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        nextCursor.hashCode;

  factory PromptOverrideRevisionList.fromJson(Map<String, dynamic> json) => _$PromptOverrideRevisionListFromJson(json);

  Map<String, dynamic> toJson() => _$PromptOverrideRevisionListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

