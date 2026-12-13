//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_trigger.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseTrigger {
  /// Returns a new [ShowcaseTrigger] instance.
  ShowcaseTrigger({

    required  this.kind,

    required  this.spec,
  });

  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final String kind;



  @JsonKey(
    
    name: r'spec',
    required: true,
    includeIfNull: false,
  )


  final Map<String, Object?> spec;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseTrigger &&
      other.kind == kind &&
      other.spec == spec;

    @override
    int get hashCode =>
        kind.hashCode +
        spec.hashCode;

  factory ShowcaseTrigger.fromJson(Map<String, dynamic> json) => _$ShowcaseTriggerFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseTriggerToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

