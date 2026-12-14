//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/jev_selection_mode.dart';
import 'package:hugo_api/src/model/jev_completion_billing_source.dart';
import 'package:hugo_api/src/model/jev_key_source.dart';
import 'package:hugo_api/src/model/jev_profile_scope.dart';
import 'package:hugo_api/src/model/jev_prompt_signals.dart';
import 'package:hugo_api/src/model/jev_reasoning_tier.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'jev_decide_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class JevDecideResponse {
  /// Returns a new [JevDecideResponse] instance.
  JevDecideResponse({

    required  this.decisionId,

    required  this.selectionMode,

    required  this.jevInvoked,

    required  this.classifierModel,

     this.profileId,

     this.profileName,

     this.profileScope,

    required  this.resolvedModel,

    required  this.resolvedModelDisplayName,

    required  this.resolvedProvider,

    required  this.reasoningTier,

    required  this.keySource,

    required  this.completionBillingSource,

    required  this.dipBilled,

    required  this.dipCostMicros,

    required  this.dipFeeMicros,

    required  this.classifierTokenCostMicros,

     this.usageLedgerId,

    required  this.promptSignals,

    required  this.rationale,
  });

  @JsonKey(
    
    name: r'decision_id',
    required: true,
    includeIfNull: false,
  )


  final String decisionId;



  @JsonKey(
    
    name: r'selection_mode',
    required: true,
    includeIfNull: false,
  )


  final JevSelectionMode selectionMode;



  @JsonKey(
    
    name: r'jev_invoked',
    required: true,
    includeIfNull: false,
  )


  final bool jevInvoked;



  @JsonKey(
    
    name: r'classifier_model',
    required: true,
    includeIfNull: false,
  )


  final String classifierModel;



  @JsonKey(
    
    name: r'profile_id',
    required: false,
    includeIfNull: false,
  )


  final String? profileId;



  @JsonKey(
    
    name: r'profile_name',
    required: false,
    includeIfNull: false,
  )


  final String? profileName;



  @JsonKey(
    
    name: r'profile_scope',
    required: false,
    includeIfNull: false,
  )


  final JevProfileScope? profileScope;



  @JsonKey(
    
    name: r'resolved_model',
    required: true,
    includeIfNull: false,
  )


  final String resolvedModel;



  @JsonKey(
    
    name: r'resolved_model_display_name',
    required: true,
    includeIfNull: false,
  )


  final String resolvedModelDisplayName;



  @JsonKey(
    
    name: r'resolved_provider',
    required: true,
    includeIfNull: false,
  )


  final String resolvedProvider;



  @JsonKey(
    
    name: r'reasoning_tier',
    required: true,
    includeIfNull: false,
  )


  final JevReasoningTier reasoningTier;



  @JsonKey(
    
    name: r'key_source',
    required: true,
    includeIfNull: false,
  )


  final JevKeySource keySource;



  @JsonKey(
    
    name: r'completion_billing_source',
    required: true,
    includeIfNull: false,
  )


  final JevCompletionBillingSource completionBillingSource;



  @JsonKey(
    
    name: r'dip_billed',
    required: true,
    includeIfNull: false,
  )


  final bool dipBilled;



  @JsonKey(
    
    name: r'dip_cost_micros',
    required: true,
    includeIfNull: false,
  )


  final int dipCostMicros;



  @JsonKey(
    
    name: r'dip_fee_micros',
    required: true,
    includeIfNull: false,
  )


  final int dipFeeMicros;



  @JsonKey(
    
    name: r'classifier_token_cost_micros',
    required: true,
    includeIfNull: false,
  )


  final int classifierTokenCostMicros;



  @JsonKey(
    
    name: r'usage_ledger_id',
    required: false,
    includeIfNull: false,
  )


  final String? usageLedgerId;



  @JsonKey(
    
    name: r'prompt_signals',
    required: true,
    includeIfNull: false,
  )


  final JevPromptSignals promptSignals;



  @JsonKey(
    
    name: r'rationale',
    required: true,
    includeIfNull: false,
  )


  final String rationale;





    @override
    bool operator ==(Object other) => identical(this, other) || other is JevDecideResponse &&
      other.decisionId == decisionId &&
      other.selectionMode == selectionMode &&
      other.jevInvoked == jevInvoked &&
      other.classifierModel == classifierModel &&
      other.profileId == profileId &&
      other.profileName == profileName &&
      other.profileScope == profileScope &&
      other.resolvedModel == resolvedModel &&
      other.resolvedModelDisplayName == resolvedModelDisplayName &&
      other.resolvedProvider == resolvedProvider &&
      other.reasoningTier == reasoningTier &&
      other.keySource == keySource &&
      other.completionBillingSource == completionBillingSource &&
      other.dipBilled == dipBilled &&
      other.dipCostMicros == dipCostMicros &&
      other.dipFeeMicros == dipFeeMicros &&
      other.classifierTokenCostMicros == classifierTokenCostMicros &&
      other.usageLedgerId == usageLedgerId &&
      other.promptSignals == promptSignals &&
      other.rationale == rationale;

    @override
    int get hashCode =>
        decisionId.hashCode +
        selectionMode.hashCode +
        jevInvoked.hashCode +
        classifierModel.hashCode +
        profileId.hashCode +
        profileName.hashCode +
        profileScope.hashCode +
        resolvedModel.hashCode +
        resolvedModelDisplayName.hashCode +
        resolvedProvider.hashCode +
        reasoningTier.hashCode +
        keySource.hashCode +
        completionBillingSource.hashCode +
        dipBilled.hashCode +
        dipCostMicros.hashCode +
        dipFeeMicros.hashCode +
        classifierTokenCostMicros.hashCode +
        usageLedgerId.hashCode +
        promptSignals.hashCode +
        rationale.hashCode;

  factory JevDecideResponse.fromJson(Map<String, dynamic> json) => _$JevDecideResponseFromJson(json);

  Map<String, dynamic> toJson() => _$JevDecideResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

