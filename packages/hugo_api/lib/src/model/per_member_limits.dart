//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'per_member_limits.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PerMemberLimits {
  /// Returns a new [PerMemberLimits] instance.
  PerMemberLimits({

    required  this.enabled,

    required  this.monthlyTokensLimit,

    required  this.maxBotsPerMember,

    required  this.maxCompanionsPerMember,

    required  this.monthlyRunsLimit,

    required  this.monthlySpendCentsLimit,
  });

  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



      /// Monthly token allowance per member (0 means unlimited while enabled).
          // minimum: 0
  @JsonKey(
    
    name: r'monthly_tokens_limit',
    required: true,
    includeIfNull: false,
  )


  final int monthlyTokensLimit;



      /// Maximum bots owned/created per member (0 means unlimited while enabled).
          // minimum: 0
  @JsonKey(
    
    name: r'max_bots_per_member',
    required: true,
    includeIfNull: false,
  )


  final int maxBotsPerMember;



      /// Maximum companions/bot servers per member (0 means unlimited while enabled).
          // minimum: 0
  @JsonKey(
    
    name: r'max_companions_per_member',
    required: true,
    includeIfNull: false,
  )


  final int maxCompanionsPerMember;



      /// Monthly metered runs per member (0 means unlimited while enabled).
          // minimum: 0
  @JsonKey(
    
    name: r'monthly_runs_limit',
    required: true,
    includeIfNull: false,
  )


  final int monthlyRunsLimit;



      /// Monthly cloud spend cap in cents per member (0 means unlimited while enabled).
          // minimum: 0
  @JsonKey(
    
    name: r'monthly_spend_cents_limit',
    required: true,
    includeIfNull: false,
  )


  final int monthlySpendCentsLimit;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PerMemberLimits &&
      other.enabled == enabled &&
      other.monthlyTokensLimit == monthlyTokensLimit &&
      other.maxBotsPerMember == maxBotsPerMember &&
      other.maxCompanionsPerMember == maxCompanionsPerMember &&
      other.monthlyRunsLimit == monthlyRunsLimit &&
      other.monthlySpendCentsLimit == monthlySpendCentsLimit;

    @override
    int get hashCode =>
        enabled.hashCode +
        monthlyTokensLimit.hashCode +
        maxBotsPerMember.hashCode +
        maxCompanionsPerMember.hashCode +
        monthlyRunsLimit.hashCode +
        monthlySpendCentsLimit.hashCode;

  factory PerMemberLimits.fromJson(Map<String, dynamic> json) => _$PerMemberLimitsFromJson(json);

  Map<String, dynamic> toJson() => _$PerMemberLimitsToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

