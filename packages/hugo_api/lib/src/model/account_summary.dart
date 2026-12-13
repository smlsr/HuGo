//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/account_resource_bot.dart';
import 'package:hugo_api/src/model/account_policy_rule_summary.dart';
import 'package:hugo_api/src/model/account.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'account_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AccountSummary {
  /// Returns a new [AccountSummary] instance.
  AccountSummary({

    required  this.account,

    required  this.accountKind,

    required  this.membershipType,

    required  this.memberCount,

    required  this.botCount,

    required  this.channelCount,

    required  this.connectorCount,

    required  this.ruleCount,

    required  this.sharedBots,

    required  this.policyRules,
  });

  @JsonKey(
    
    name: r'account',
    required: true,
    includeIfNull: false,
  )


  final Account account;



  @JsonKey(
    
    name: r'account_kind',
    required: true,
    includeIfNull: false,
  )


  final AccountSummaryAccountKindEnum accountKind;



  @JsonKey(
    
    name: r'membership_type',
    required: true,
    includeIfNull: false,
  )


  final AccountSummaryMembershipTypeEnum membershipType;



          // minimum: 0
  @JsonKey(
    
    name: r'member_count',
    required: true,
    includeIfNull: false,
  )


  final int memberCount;



          // minimum: 0
  @JsonKey(
    
    name: r'bot_count',
    required: true,
    includeIfNull: false,
  )


  final int botCount;



          // minimum: 0
  @JsonKey(
    
    name: r'channel_count',
    required: true,
    includeIfNull: false,
  )


  final int channelCount;



          // minimum: 0
  @JsonKey(
    
    name: r'connector_count',
    required: true,
    includeIfNull: false,
  )


  final int connectorCount;



          // minimum: 0
  @JsonKey(
    
    name: r'rule_count',
    required: true,
    includeIfNull: false,
  )


  final int ruleCount;



  @JsonKey(
    
    name: r'shared_bots',
    required: true,
    includeIfNull: false,
  )


  final List<AccountResourceBot> sharedBots;



  @JsonKey(
    
    name: r'policy_rules',
    required: true,
    includeIfNull: false,
  )


  final List<AccountPolicyRuleSummary> policyRules;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AccountSummary &&
      other.account == account &&
      other.accountKind == accountKind &&
      other.membershipType == membershipType &&
      other.memberCount == memberCount &&
      other.botCount == botCount &&
      other.channelCount == channelCount &&
      other.connectorCount == connectorCount &&
      other.ruleCount == ruleCount &&
      other.sharedBots == sharedBots &&
      other.policyRules == policyRules;

    @override
    int get hashCode =>
        account.hashCode +
        accountKind.hashCode +
        membershipType.hashCode +
        memberCount.hashCode +
        botCount.hashCode +
        channelCount.hashCode +
        connectorCount.hashCode +
        ruleCount.hashCode +
        sharedBots.hashCode +
        policyRules.hashCode;

  factory AccountSummary.fromJson(Map<String, dynamic> json) => _$AccountSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$AccountSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum AccountSummaryAccountKindEnum {
@JsonValue(r'personal')
personal(r'personal'),
@JsonValue(r'org')
org(r'org');

const AccountSummaryAccountKindEnum(this.value);

final String value;

@override
String toString() => value;
}


enum AccountSummaryMembershipTypeEnum {
@JsonValue(r'individual')
individual(r'individual'),
@JsonValue(r'member')
member(r'member');

const AccountSummaryMembershipTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


