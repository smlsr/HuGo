//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_var_trust.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_slot_var.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptSlotVar {
  /// Returns a new [PromptSlotVar] instance.
  PromptSlotVar({

    required  this.name,

    required  this.type,

    required  this.trust,

     this.required_,

     this.example,
  });

  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



      /// Variable type.
  @JsonKey(
    
    name: r'type',
    required: true,
    includeIfNull: false,
  )


  final PromptSlotVarTypeEnum type;



  @JsonKey(
    
    name: r'trust',
    required: true,
    includeIfNull: false,
  )


  final PromptVarTrust trust;



  @JsonKey(
    
    name: r'required',
    required: false,
    includeIfNull: false,
  )


  final bool? required_;



  @JsonKey(
    
    name: r'example',
    required: false,
    includeIfNull: false,
  )


  final String? example;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptSlotVar &&
      other.name == name &&
      other.type == type &&
      other.trust == trust &&
      other.required_ == required_ &&
      other.example == example;

    @override
    int get hashCode =>
        name.hashCode +
        type.hashCode +
        trust.hashCode +
        required_.hashCode +
        example.hashCode;

  factory PromptSlotVar.fromJson(Map<String, dynamic> json) => _$PromptSlotVarFromJson(json);

  Map<String, dynamic> toJson() => _$PromptSlotVarToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Variable type.
enum PromptSlotVarTypeEnum {
@JsonValue(r'string')
string(r'string'),
@JsonValue(r'int')
int_(r'int'),
@JsonValue(r'bool')
bool_(r'bool'),
@JsonValue(r'datetime')
datetime(r'datetime'),
@JsonValue(r'list')
list(r'list'),
@JsonValue(r'object')
object(r'object');

const PromptSlotVarTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


