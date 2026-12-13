//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_variable.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseVariable {
  /// Returns a new [ShowcaseVariable] instance.
  ShowcaseVariable({

    required  this.key,

    required  this.type,

    required  this.description,

    required  this.default_,
  });

  @JsonKey(
    
    name: r'key',
    required: true,
    includeIfNull: false,
  )


  final String key;



  @JsonKey(
    
    name: r'type',
    required: true,
    includeIfNull: false,
  )


  final ShowcaseVariableTypeEnum type;



  @JsonKey(
    
    name: r'description',
    required: true,
    includeIfNull: false,
  )


  final String description;



      /// Default value of the declared type.
  @JsonKey(
    
    name: r'default',
    required: true,
    includeIfNull: true,
  )


  final Object? default_;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseVariable &&
      other.key == key &&
      other.type == type &&
      other.description == description &&
      other.default_ == default_;

    @override
    int get hashCode =>
        key.hashCode +
        type.hashCode +
        description.hashCode +
        (default_ == null ? 0 : default_.hashCode);

  factory ShowcaseVariable.fromJson(Map<String, dynamic> json) => _$ShowcaseVariableFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseVariableToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum ShowcaseVariableTypeEnum {
@JsonValue(r'string')
string(r'string'),
@JsonValue(r'int')
int_(r'int'),
@JsonValue(r'number')
number(r'number'),
@JsonValue(r'bool')
bool_(r'bool');

const ShowcaseVariableTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


