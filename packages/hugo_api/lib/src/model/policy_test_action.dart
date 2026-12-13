//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'policy_test_action.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PolicyTestAction {
  /// Returns a new [PolicyTestAction] instance.
  PolicyTestAction({

     this.kind,

     this.tool,

     this.site,

     this.target,

     this.recipients,

     this.amountUsd,

     this.bot,

     this.origin,

     this.tainted,

     this.browserBackend,

     this.browserTier,

     this.routingMode,

     this.args,
  });

      /// Action kind (`read`, `change`, `exec`, `pay`, `send`, `publish`, `delete`, `share`, `credential_change`, `account_setting`).
  @JsonKey(
    
    name: r'kind',
    required: false,
    includeIfNull: false,
  )


  final String? kind;



      /// Tool name being evaluated (e.g. `browser_navigate`, `email_send`).
  @JsonKey(
    
    name: r'tool',
    required: false,
    includeIfNull: false,
  )


  final String? tool;



      /// Target site hostname or URL.
  @JsonKey(
    
    name: r'site',
    required: false,
    includeIfNull: false,
  )


  final String? site;



      /// Optional target resource identifier.
  @JsonKey(
    
    name: r'target',
    required: false,
    includeIfNull: false,
  )


  final String? target;



      /// Optional outbound message/share recipients.
  @JsonKey(
    
    name: r'recipients',
    required: false,
    includeIfNull: false,
  )


  final List<String>? recipients;



      /// Optional monetary amount in USD for `pay` actions.
  @JsonKey(
    
    name: r'amount_usd',
    required: false,
    includeIfNull: false,
  )


  final double? amountUsd;



      /// Bot identifier or slug performing the action.
  @JsonKey(
    
    name: r'bot',
    required: false,
    includeIfNull: false,
  )


  final String? bot;



      /// Run origin (`person`, `routine`, `delegation`, `webhook`, `email`, `other`).
  @JsonKey(
    
    name: r'origin',
    required: false,
    includeIfNull: false,
  )


  final String? origin;



      /// Whether the simulated run has ingested untrusted content.
  @JsonKey(
    
    name: r'tainted',
    required: false,
    includeIfNull: false,
  )


  final bool? tainted;



      /// Optional browser backend identifier (`playwright-mcp`, `browserbase-mcp`, etc.).
  @JsonKey(
    
    name: r'browser_backend',
    required: false,
    includeIfNull: false,
  )


  final String? browserBackend;



      /// Optional browser tier (`cloud_stateless`, `local_only`, `cloud_stealth`).
  @JsonKey(
    
    name: r'browser_tier',
    required: false,
    includeIfNull: false,
  )


  final String? browserTier;



      /// Optional browser routing mode (`auto`, `local_only`, `cloud_stateless`, `cloud_stealth`).
  @JsonKey(
    
    name: r'routing_mode',
    required: false,
    includeIfNull: false,
  )


  final String? routingMode;



      /// Optional tool argument map checked by hard-block detectors.
  @JsonKey(
    
    name: r'args',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? args;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PolicyTestAction &&
      other.kind == kind &&
      other.tool == tool &&
      other.site == site &&
      other.target == target &&
      other.recipients == recipients &&
      other.amountUsd == amountUsd &&
      other.bot == bot &&
      other.origin == origin &&
      other.tainted == tainted &&
      other.browserBackend == browserBackend &&
      other.browserTier == browserTier &&
      other.routingMode == routingMode &&
      other.args == args;

    @override
    int get hashCode =>
        kind.hashCode +
        tool.hashCode +
        site.hashCode +
        target.hashCode +
        recipients.hashCode +
        amountUsd.hashCode +
        bot.hashCode +
        origin.hashCode +
        tainted.hashCode +
        browserBackend.hashCode +
        browserTier.hashCode +
        routingMode.hashCode +
        args.hashCode;

  factory PolicyTestAction.fromJson(Map<String, dynamic> json) => _$PolicyTestActionFromJson(json);

  Map<String, dynamic> toJson() => _$PolicyTestActionToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

