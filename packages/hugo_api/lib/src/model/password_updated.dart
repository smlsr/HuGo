//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'password_updated.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PasswordUpdated {
  /// Returns a new [PasswordUpdated] instance.
  PasswordUpdated({

    required  this.updated,

    required  this.mustChangePassword,

    required  this.updatedAt,
  });

      /// Always `true` when the password credential was created or rotated.
  @JsonKey(
    
    name: r'updated',
    required: true,
    includeIfNull: false,
  )


  final bool updated;



      /// Always `false` after self-service rotation clears any bootstrap password-change flag.
  @JsonKey(
    
    name: r'must_change_password',
    required: true,
    includeIfNull: false,
  )


  final bool mustChangePassword;



      /// UTC RFC 3339 timestamp when the password credential was last updated.
  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PasswordUpdated &&
      other.updated == updated &&
      other.mustChangePassword == mustChangePassword &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        updated.hashCode +
        mustChangePassword.hashCode +
        updatedAt.hashCode;

  factory PasswordUpdated.fromJson(Map<String, dynamic> json) => _$PasswordUpdatedFromJson(json);

  Map<String, dynamic> toJson() => _$PasswordUpdatedToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

