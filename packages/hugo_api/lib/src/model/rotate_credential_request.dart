//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'rotate_credential_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RotateCredentialRequest {
  /// Returns a new [RotateCredentialRequest] instance.
  RotateCredentialRequest({

    required  this.expectedVersion,

     this.payload,

     this.sitePatterns,

     this.usernameHint,

     this.allowedTools,
  });

          // minimum: 1
  @JsonKey(
    
    name: r'expected_version',
    required: true,
    includeIfNull: false,
  )


  final int expectedVersion;



      /// Optional write-only replacement secret key/value pairs; omit to perform a zero-downtime KEK re-wrap.
  @JsonKey(
    
    name: r'payload',
    required: false,
    includeIfNull: false,
  )


  final Map<String, String>? payload;



  @JsonKey(
    
    name: r'site_patterns',
    required: false,
    includeIfNull: false,
  )


  final List<String>? sitePatterns;



  @JsonKey(
    
    name: r'username_hint',
    required: false,
    includeIfNull: false,
  )


  final String? usernameHint;



  @JsonKey(
    
    name: r'allowed_tools',
    required: false,
    includeIfNull: false,
  )


  final List<String>? allowedTools;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RotateCredentialRequest &&
      other.expectedVersion == expectedVersion &&
      other.payload == payload &&
      other.sitePatterns == sitePatterns &&
      other.usernameHint == usernameHint &&
      other.allowedTools == allowedTools;

    @override
    int get hashCode =>
        expectedVersion.hashCode +
        payload.hashCode +
        sitePatterns.hashCode +
        usernameHint.hashCode +
        allowedTools.hashCode;

  factory RotateCredentialRequest.fromJson(Map<String, dynamic> json) => _$RotateCredentialRequestFromJson(json);

  Map<String, dynamic> toJson() => _$RotateCredentialRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

