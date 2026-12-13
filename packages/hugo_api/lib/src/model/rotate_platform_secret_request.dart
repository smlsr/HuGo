//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'rotate_platform_secret_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RotatePlatformSecretRequest {
  /// Returns a new [RotatePlatformSecretRequest] instance.
  RotatePlatformSecretRequest({

     this.plane,

     this.secretValue,

     this.secretRef,

     this.reason,
  });

      /// Optional guard; if provided must be `platform_managed`.
  @JsonKey(
    
    name: r'plane',
    required: false,
    includeIfNull: false,
  )


  final String? plane;



  @JsonKey(
    
    name: r'secret_value',
    required: false,
    includeIfNull: false,
  )


  final String? secretValue;



  @JsonKey(
    
    name: r'secret_ref',
    required: false,
    includeIfNull: false,
  )


  final String? secretRef;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RotatePlatformSecretRequest &&
      other.plane == plane &&
      other.secretValue == secretValue &&
      other.secretRef == secretRef &&
      other.reason == reason;

    @override
    int get hashCode =>
        plane.hashCode +
        secretValue.hashCode +
        secretRef.hashCode +
        reason.hashCode;

  factory RotatePlatformSecretRequest.fromJson(Map<String, dynamic> json) => _$RotatePlatformSecretRequestFromJson(json);

  Map<String, dynamic> toJson() => _$RotatePlatformSecretRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

