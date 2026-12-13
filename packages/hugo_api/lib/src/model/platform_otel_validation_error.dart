//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_otel_validation_error.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformOtelValidationError {
  /// Returns a new [PlatformOtelValidationError] instance.
  PlatformOtelValidationError({

    required  this.code,

    required  this.path,

    required  this.message,
  });

      /// Deterministic machine-readable validation error code.
  @JsonKey(
    
    name: r'code',
    required: true,
    includeIfNull: false,
  )


  final String code;



      /// YAML or JSON field path that failed validation.
  @JsonKey(
    
    name: r'path',
    required: true,
    includeIfNull: false,
  )


  final String path;



      /// Sanitized human-readable explanation (never echoes secret values).
  @JsonKey(
    
    name: r'message',
    required: true,
    includeIfNull: false,
  )


  final String message;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformOtelValidationError &&
      other.code == code &&
      other.path == path &&
      other.message == message;

    @override
    int get hashCode =>
        code.hashCode +
        path.hashCode +
        message.hashCode;

  factory PlatformOtelValidationError.fromJson(Map<String, dynamic> json) => _$PlatformOtelValidationErrorFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformOtelValidationErrorToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

