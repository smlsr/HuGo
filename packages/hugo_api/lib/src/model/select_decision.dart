//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/model_decision_source.dart';
import 'package:hugo_api/src/model/model_routing_mode.dart';
import 'package:hugo_api/src/model/model_reasoning_effort.dart';
import 'package:hugo_api/src/model/model_provider_scope.dart';
import 'package:hugo_api/src/model/model_complexity.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'select_decision.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SelectDecision {
  /// Returns a new [SelectDecision] instance.
  SelectDecision({

    required  this.selectionId,

     this.conversationId,

    required  this.modeRequested,

     this.profileId,

    required  this.resolvedTarget,

    required  this.providerScope,

     this.provider,

     this.modelId,

    required  this.reasoningEffort,

     this.complexity,

     this.rationaleShort,

    required  this.decisionSource,

     this.routerLatencyMs,

    required  this.staged,

     this.stageExpiresAt,
  });

  @JsonKey(
    
    name: r'selection_id',
    required: true,
    includeIfNull: false,
  )


  final String selectionId;



  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



  @JsonKey(
    
    name: r'mode_requested',
    required: true,
    includeIfNull: false,
  )


  final ModelRoutingMode modeRequested;



  @JsonKey(
    
    name: r'profile_id',
    required: false,
    includeIfNull: false,
  )


  final String? profileId;



  @JsonKey(
    
    name: r'resolved_target',
    required: true,
    includeIfNull: false,
  )


  final String resolvedTarget;



  @JsonKey(
    
    name: r'provider_scope',
    required: true,
    includeIfNull: false,
  )


  final ModelProviderScope providerScope;



  @JsonKey(
    
    name: r'provider',
    required: false,
    includeIfNull: false,
  )


  final String? provider;



  @JsonKey(
    
    name: r'model_id',
    required: false,
    includeIfNull: false,
  )


  final String? modelId;



  @JsonKey(
    
    name: r'reasoning_effort',
    required: true,
    includeIfNull: false,
  )


  final ModelReasoningEffort reasoningEffort;



  @JsonKey(
    
    name: r'complexity',
    required: false,
    includeIfNull: false,
  )


  final ModelComplexity? complexity;



  @JsonKey(
    
    name: r'rationale_short',
    required: false,
    includeIfNull: false,
  )


  final String? rationaleShort;



  @JsonKey(
    
    name: r'decision_source',
    required: true,
    includeIfNull: false,
  )


  final ModelDecisionSource decisionSource;



  @JsonKey(
    
    name: r'router_latency_ms',
    required: false,
    includeIfNull: false,
  )


  final int? routerLatencyMs;



  @JsonKey(
    
    name: r'staged',
    required: true,
    includeIfNull: false,
  )


  final bool staged;



  @JsonKey(
    
    name: r'stage_expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? stageExpiresAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SelectDecision &&
      other.selectionId == selectionId &&
      other.conversationId == conversationId &&
      other.modeRequested == modeRequested &&
      other.profileId == profileId &&
      other.resolvedTarget == resolvedTarget &&
      other.providerScope == providerScope &&
      other.provider == provider &&
      other.modelId == modelId &&
      other.reasoningEffort == reasoningEffort &&
      other.complexity == complexity &&
      other.rationaleShort == rationaleShort &&
      other.decisionSource == decisionSource &&
      other.routerLatencyMs == routerLatencyMs &&
      other.staged == staged &&
      other.stageExpiresAt == stageExpiresAt;

    @override
    int get hashCode =>
        selectionId.hashCode +
        conversationId.hashCode +
        modeRequested.hashCode +
        profileId.hashCode +
        resolvedTarget.hashCode +
        providerScope.hashCode +
        provider.hashCode +
        modelId.hashCode +
        reasoningEffort.hashCode +
        complexity.hashCode +
        rationaleShort.hashCode +
        decisionSource.hashCode +
        routerLatencyMs.hashCode +
        staged.hashCode +
        stageExpiresAt.hashCode;

  factory SelectDecision.fromJson(Map<String, dynamic> json) => _$SelectDecisionFromJson(json);

  Map<String, dynamic> toJson() => _$SelectDecisionToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

