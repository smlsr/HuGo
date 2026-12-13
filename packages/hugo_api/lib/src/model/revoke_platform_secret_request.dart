//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'revoke_platform_secret_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RevokePlatformSecretRequest {
  /// Returns a new [RevokePlatformSecretRequest] instance.
  RevokePlatformSecretRequest({

     this.plane,

     this.reason,
  });

      /// Optional guard; if provided must be `platform_managed`.
  @JsonKey(
    
    name: r'plane',
    required: false,
    includeIfNull: false,
  )


  final String? plane;



      /// Optional audit reason for revoking the secret.
  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RevokePlatformSecretRequest &&
      other.plane == plane &&
      other.reason == reason;

    @override
    int get hashCode =>
        plane.hashCode +
        reason.hashCode;

  factory RevokePlatformSecretRequest.fromJson(Map<String, dynamic> json) => _$RevokePlatformSecretRequestFromJson(json);

  Map<String, dynamic> toJson() => _$RevokePlatformSecretRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

