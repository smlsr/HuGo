//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'password_login_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PasswordLoginRequest {
  /// Returns a new [PasswordLoginRequest] instance.
  PasswordLoginRequest({

    required  this.identifier,

    required  this.password,
  });

      /// Case-insensitive username (e.g. `admin`) or email address (e.g. `owner@acme.test`).
  @JsonKey(
    
    name: r'identifier',
    required: true,
    includeIfNull: false,
  )


  final String identifier;



      /// Account password verified against Argon2id hash (never logged).
  @JsonKey(
    
    name: r'password',
    required: true,
    includeIfNull: false,
  )


  final String password;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PasswordLoginRequest &&
      other.identifier == identifier &&
      other.password == password;

    @override
    int get hashCode =>
        identifier.hashCode +
        password.hashCode;

  factory PasswordLoginRequest.fromJson(Map<String, dynamic> json) => _$PasswordLoginRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PasswordLoginRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

