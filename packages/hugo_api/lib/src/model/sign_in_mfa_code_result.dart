//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'sign_in_mfa_code_result.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SignInMFACodeResult {
  /// Returns a new [SignInMFACodeResult] instance.
  SignInMFACodeResult({

    required  this.requestId,

    required  this.strategy,

    required  this.accepted,

    required  this.attempt,

    required  this.attemptsRemaining,

    required  this.expiresAt,
  });

  @JsonKey(
    
    name: r'request_id',
    required: true,
    includeIfNull: false,
  )


  final String requestId;



      /// MFA resolution strategy applied (`hitl_quick_entry`).
  @JsonKey(
    
    name: r'strategy',
    required: true,
    includeIfNull: false,
  )


  final String strategy;



  @JsonKey(
    
    name: r'accepted',
    required: true,
    includeIfNull: false,
  )


  final bool accepted;



          // minimum: 1
  @JsonKey(
    
    name: r'attempt',
    required: true,
    includeIfNull: false,
  )


  final int attempt;



          // minimum: 0
  @JsonKey(
    
    name: r'attempts_remaining',
    required: true,
    includeIfNull: false,
  )


  final int attemptsRemaining;



  @JsonKey(
    
    name: r'expires_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime expiresAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SignInMFACodeResult &&
      other.requestId == requestId &&
      other.strategy == strategy &&
      other.accepted == accepted &&
      other.attempt == attempt &&
      other.attemptsRemaining == attemptsRemaining &&
      other.expiresAt == expiresAt;

    @override
    int get hashCode =>
        requestId.hashCode +
        strategy.hashCode +
        accepted.hashCode +
        attempt.hashCode +
        attemptsRemaining.hashCode +
        expiresAt.hashCode;

  factory SignInMFACodeResult.fromJson(Map<String, dynamic> json) => _$SignInMFACodeResultFromJson(json);

  Map<String, dynamic> toJson() => _$SignInMFACodeResultToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

