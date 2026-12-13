//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'sign_in_mfa_code_input.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SignInMFACodeInput {
  /// Returns a new [SignInMFACodeInput] instance.
  SignInMFACodeInput({

    required  this.code,

     this.challengeId,

     this.domain,
  });

      /// One-time verification code (typically 6 digits). Never persisted, logged, or echoed.
  @JsonKey(
    
    name: r'code',
    required: true,
    includeIfNull: false,
  )


  final String code;



      /// Optional MFA challenge identifier (defaults to `requestId`).
  @JsonKey(
    
    name: r'challenge_id',
    required: false,
    includeIfNull: false,
  )


  final String? challengeId;



      /// Optional site hostname override (defaults to the sign-in request `site`).
  @JsonKey(
    
    name: r'domain',
    required: false,
    includeIfNull: false,
  )


  final String? domain;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SignInMFACodeInput &&
      other.code == code &&
      other.challengeId == challengeId &&
      other.domain == domain;

    @override
    int get hashCode =>
        code.hashCode +
        challengeId.hashCode +
        domain.hashCode;

  factory SignInMFACodeInput.fromJson(Map<String, dynamic> json) => _$SignInMFACodeInputFromJson(json);

  Map<String, dynamic> toJson() => _$SignInMFACodeInputToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

