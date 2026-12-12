//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_config_validation_result.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformConfigValidationResult {
  /// Returns a new [PlatformConfigValidationResult] instance.
  PlatformConfigValidationResult({

     this.ok,

     this.messages,
  });

  @JsonKey(
    
    name: r'ok',
    required: false,
    includeIfNull: false,
  )


  final bool? ok;



  @JsonKey(
    
    name: r'messages',
    required: false,
    includeIfNull: false,
  )


  final List<String>? messages;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformConfigValidationResult &&
      other.ok == ok &&
      other.messages == messages;

    @override
    int get hashCode =>
        ok.hashCode +
        messages.hashCode;

  factory PlatformConfigValidationResult.fromJson(Map<String, dynamic> json) => _$PlatformConfigValidationResultFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformConfigValidationResultToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

