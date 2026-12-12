//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'scim_email.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ScimEmail {
  /// Returns a new [ScimEmail] instance.
  ScimEmail({

    required  this.value,

     this.type,

     this.primary,
  });

  @JsonKey(
    
    name: r'value',
    required: true,
    includeIfNull: false,
  )


  final String value;



  @JsonKey(
    
    name: r'type',
    required: false,
    includeIfNull: false,
  )


  final String? type;



  @JsonKey(
    
    name: r'primary',
    required: false,
    includeIfNull: false,
  )


  final bool? primary;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ScimEmail &&
      other.value == value &&
      other.type == type &&
      other.primary == primary;

    @override
    int get hashCode =>
        value.hashCode +
        type.hashCode +
        primary.hashCode;

  factory ScimEmail.fromJson(Map<String, dynamic> json) => _$ScimEmailFromJson(json);

  Map<String, dynamic> toJson() => _$ScimEmailToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

