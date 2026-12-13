//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_prerequisite.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcasePrerequisite {
  /// Returns a new [ShowcasePrerequisite] instance.
  ShowcasePrerequisite({

    required  this.kind,

    required  this.ref,

    required  this.note,
  });

  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final ShowcasePrerequisiteKindEnum kind;



  @JsonKey(
    
    name: r'ref',
    required: true,
    includeIfNull: false,
  )


  final String ref;



  @JsonKey(
    
    name: r'note',
    required: true,
    includeIfNull: false,
  )


  final String note;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcasePrerequisite &&
      other.kind == kind &&
      other.ref == ref &&
      other.note == note;

    @override
    int get hashCode =>
        kind.hashCode +
        ref.hashCode +
        note.hashCode;

  factory ShowcasePrerequisite.fromJson(Map<String, dynamic> json) => _$ShowcasePrerequisiteFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcasePrerequisiteToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum ShowcasePrerequisiteKindEnum {
@JsonValue(r'integration')
integration(r'integration'),
@JsonValue(r'credential')
credential(r'credential'),
@JsonValue(r'skill')
skill(r'skill'),
@JsonValue(r'plugin')
plugin(r'plugin'),
@JsonValue(r'model')
model(r'model'),
@JsonValue(r'workspace')
workspace(r'workspace');

const ShowcasePrerequisiteKindEnum(this.value);

final String value;

@override
String toString() => value;
}


