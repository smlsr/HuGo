//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'per_user_budget_member_status.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PerUserBudgetMemberStatus {
  /// Returns a new [PerUserBudgetMemberStatus] instance.
  PerUserBudgetMemberStatus({

    required  this.userId,

    required  this.displayName,

    required  this.email,

    required  this.role,

    required  this.spendCents,

    required  this.spendMicros,

    required  this.status,

     this.softAlertSentAt,

    required  this.softPct,

    required  this.hardPct,
  });

  @JsonKey(
    
    name: r'user_id',
    required: true,
    includeIfNull: false,
  )


  final String userId;



  @JsonKey(
    
    name: r'display_name',
    required: true,
    includeIfNull: false,
  )


  final String displayName;



  @JsonKey(
    
    name: r'email',
    required: true,
    includeIfNull: false,
  )


  final String email;



  @JsonKey(
    
    name: r'role',
    required: true,
    includeIfNull: false,
  )


  final String role;



          // minimum: 0
  @JsonKey(
    
    name: r'spend_cents',
    required: true,
    includeIfNull: false,
  )


  final int spendCents;



          // minimum: 0
  @JsonKey(
    
    name: r'spend_micros',
    required: true,
    includeIfNull: false,
  )


  final int spendMicros;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final PerUserBudgetMemberStatusStatusEnum status;



  @JsonKey(
    
    name: r'soft_alert_sent_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? softAlertSentAt;



          // minimum: 0
  @JsonKey(
    
    name: r'soft_pct',
    required: true,
    includeIfNull: false,
  )


  final int softPct;



          // minimum: 0
  @JsonKey(
    
    name: r'hard_pct',
    required: true,
    includeIfNull: false,
  )


  final int hardPct;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PerUserBudgetMemberStatus &&
      other.userId == userId &&
      other.displayName == displayName &&
      other.email == email &&
      other.role == role &&
      other.spendCents == spendCents &&
      other.spendMicros == spendMicros &&
      other.status == status &&
      other.softAlertSentAt == softAlertSentAt &&
      other.softPct == softPct &&
      other.hardPct == hardPct;

    @override
    int get hashCode =>
        userId.hashCode +
        displayName.hashCode +
        email.hashCode +
        role.hashCode +
        spendCents.hashCode +
        spendMicros.hashCode +
        status.hashCode +
        softAlertSentAt.hashCode +
        softPct.hashCode +
        hardPct.hashCode;

  factory PerUserBudgetMemberStatus.fromJson(Map<String, dynamic> json) => _$PerUserBudgetMemberStatusFromJson(json);

  Map<String, dynamic> toJson() => _$PerUserBudgetMemberStatusToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PerUserBudgetMemberStatusStatusEnum {
@JsonValue(r'ok')
ok(r'ok'),
@JsonValue(r'soft_alert_sent')
softAlertSent(r'soft_alert_sent'),
@JsonValue(r'hard_stopped')
hardStopped(r'hard_stopped');

const PerUserBudgetMemberStatusStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


