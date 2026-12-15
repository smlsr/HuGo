//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'signup_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SignupRequest {
  /// Returns a new [SignupRequest] instance.
  SignupRequest({

    required  this.email,

    required  this.password,

     this.signupSecret,

     this.username,

     this.displayName,

     this.firstName,

     this.lastName,

     this.age,

     this.phoneNumber,
  });

      /// Canonical email address for the new user (lowercased and deduplicated case-insensitively).
  @JsonKey(
    
    name: r'email',
    required: true,
    includeIfNull: false,
  )


  final String email;



      /// Account password (12 to 128 characters; hashed with Argon2id and never logged).
  @JsonKey(
    
    name: r'password',
    required: true,
    includeIfNull: false,
  )


  final String password;



      /// Shared sign-up secret verified in constant time against GCP Secret Manager `hugo-signup-secret` (may alternatively be passed via the `X-Hugo-Signup-Secret` HTTP header).
  @JsonKey(
    
    name: r'signupSecret',
    required: false,
    includeIfNull: false,
  )


  final String? signupSecret;



      /// Optional case-insensitive unique login username (`[a-z0-9._-]`); derived uniquely from the email local-part when omitted.
  @JsonKey(
    
    name: r'username',
    required: false,
    includeIfNull: false,
  )


  final String? username;



      /// Optional human-readable display name for the new user; defaults to the username or email local-part when omitted.
  @JsonKey(
    
    name: r'displayName',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



      /// Optional first name collected at sign-up (`CR-049`).
  @JsonKey(
    
    name: r'firstName',
    required: false,
    includeIfNull: false,
  )


  final String? firstName;



      /// Optional last name collected at sign-up (`CR-049`).
  @JsonKey(
    
    name: r'lastName',
    required: false,
    includeIfNull: false,
  )


  final String? lastName;



      /// Optional user age (`13..150`) collected at sign-up (`CR-049`).
          // minimum: 13
          // maximum: 150
  @JsonKey(
    
    name: r'age',
    required: false,
    includeIfNull: false,
  )


  final int? age;



      /// Optional phone number (E.164 or standard phone format) collected at sign-up (`CR-049`).
  @JsonKey(
    
    name: r'phoneNumber',
    required: false,
    includeIfNull: false,
  )


  final String? phoneNumber;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SignupRequest &&
      other.email == email &&
      other.password == password &&
      other.signupSecret == signupSecret &&
      other.username == username &&
      other.displayName == displayName &&
      other.firstName == firstName &&
      other.lastName == lastName &&
      other.age == age &&
      other.phoneNumber == phoneNumber;

    @override
    int get hashCode =>
        email.hashCode +
        password.hashCode +
        signupSecret.hashCode +
        username.hashCode +
        displayName.hashCode +
        firstName.hashCode +
        lastName.hashCode +
        age.hashCode +
        phoneNumber.hashCode;

  factory SignupRequest.fromJson(Map<String, dynamic> json) => _$SignupRequestFromJson(json);

  Map<String, dynamic> toJson() => _$SignupRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

