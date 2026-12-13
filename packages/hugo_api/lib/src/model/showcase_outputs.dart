//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_outputs.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseOutputs {
  /// Returns a new [ShowcaseOutputs] instance.
  ShowcaseOutputs({

    required  this.deliver,

     this.formats,

    required  this.description,
  });

  @JsonKey(
    
    name: r'deliver',
    required: true,
    includeIfNull: false,
  )


  final String deliver;



  @JsonKey(
    
    name: r'formats',
    required: false,
    includeIfNull: false,
  )


  final List<String>? formats;



  @JsonKey(
    
    name: r'description',
    required: true,
    includeIfNull: false,
  )


  final String description;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseOutputs &&
      other.deliver == deliver &&
      other.formats == formats &&
      other.description == description;

    @override
    int get hashCode =>
        deliver.hashCode +
        formats.hashCode +
        description.hashCode;

  factory ShowcaseOutputs.fromJson(Map<String, dynamic> json) => _$ShowcaseOutputsFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseOutputsToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

