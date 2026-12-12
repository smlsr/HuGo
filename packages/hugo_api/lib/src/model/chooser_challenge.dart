//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/chooser_account.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'chooser_challenge.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ChooserChallenge {
  /// Returns a new [ChooserChallenge] instance.
  ChooserChallenge({

    required  this.chooserTicket,

    required  this.expiresIn,

    required  this.expiresAt,

    required  this.accounts,
  });

      /// Signed 5-minute EdDSA chooser ticket consumed by `POST /api/v1/auth/choose-account`.
  @JsonKey(
    
    name: r'chooser_ticket',
    required: true,
    includeIfNull: false,
  )


  final String chooserTicket;



      /// Chooser ticket lifetime in seconds (`300`).
  @JsonKey(
    
    name: r'expires_in',
    required: true,
    includeIfNull: false,
  )


  final int expiresIn;



      /// UTC RFC 3339 timestamp when `chooser_ticket` expires.
  @JsonKey(
    
    name: r'expires_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime expiresAt;



      /// Active tenant accounts the signed-in user may choose from.
  @JsonKey(
    
    name: r'accounts',
    required: true,
    includeIfNull: false,
  )


  final List<ChooserAccount> accounts;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ChooserChallenge &&
      other.chooserTicket == chooserTicket &&
      other.expiresIn == expiresIn &&
      other.expiresAt == expiresAt &&
      other.accounts == accounts;

    @override
    int get hashCode =>
        chooserTicket.hashCode +
        expiresIn.hashCode +
        expiresAt.hashCode +
        accounts.hashCode;

  factory ChooserChallenge.fromJson(Map<String, dynamic> json) => _$ChooserChallengeFromJson(json);

  Map<String, dynamic> toJson() => _$ChooserChallengeToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

