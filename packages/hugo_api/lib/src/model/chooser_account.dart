//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'chooser_account.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ChooserAccount {
  /// Returns a new [ChooserAccount] instance.
  ChooserAccount({

    required  this.accountId,

     this.accountSlug,

    required  this.userId,

     this.email,

     this.displayName,
  });

      /// Canonical tenant account ULID.
  @JsonKey(
    
    name: r'account_id',
    required: true,
    includeIfNull: false,
  )


  final String accountId;



      /// Tenant account slug (e.g. `acme`).
  @JsonKey(
    
    name: r'account_slug',
    required: false,
    includeIfNull: false,
  )


  final String? accountSlug;



      /// Canonical user ULID.
  @JsonKey(
    
    name: r'user_id',
    required: true,
    includeIfNull: false,
  )


  final String userId;



      /// Authenticated user e-mail address.
  @JsonKey(
    
    name: r'email',
    required: false,
    includeIfNull: false,
  )


  final String? email;



      /// Optional human-readable display name.
  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ChooserAccount &&
      other.accountId == accountId &&
      other.accountSlug == accountSlug &&
      other.userId == userId &&
      other.email == email &&
      other.displayName == displayName;

    @override
    int get hashCode =>
        accountId.hashCode +
        accountSlug.hashCode +
        userId.hashCode +
        email.hashCode +
        displayName.hashCode;

  factory ChooserAccount.fromJson(Map<String, dynamic> json) => _$ChooserAccountFromJson(json);

  Map<String, dynamic> toJson() => _$ChooserAccountToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

