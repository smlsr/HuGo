//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/model_provider_scope.dart';
import 'package:hugo_api/src/model/model_cost_tier.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'selection_candidate.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SelectionCandidate {
  /// Returns a new [SelectionCandidate] instance.
  SelectionCandidate({

    required  this.modelRef,

    required  this.providerScope,

    required  this.provider,

    required  this.modelId,

     this.displayName,

     this.aliases,

    required  this.costTier,

     this.supportsReasoningEffort,

     this.supportsTools,

     this.supportsVision,

     this.contextWindow,

     this.routerEligible,
  });

  @JsonKey(
    
    name: r'model_ref',
    required: true,
    includeIfNull: false,
  )


  final String modelRef;



  @JsonKey(
    
    name: r'provider_scope',
    required: true,
    includeIfNull: false,
  )


  final ModelProviderScope providerScope;



  @JsonKey(
    
    name: r'provider',
    required: true,
    includeIfNull: false,
  )


  final String provider;



  @JsonKey(
    
    name: r'model_id',
    required: true,
    includeIfNull: false,
  )


  final String modelId;



  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



  @JsonKey(
    
    name: r'aliases',
    required: false,
    includeIfNull: false,
  )


  final List<String>? aliases;



  @JsonKey(
    
    name: r'cost_tier',
    required: true,
    includeIfNull: false,
  )


  final ModelCostTier costTier;



  @JsonKey(
    
    name: r'supports_reasoning_effort',
    required: false,
    includeIfNull: false,
  )


  final bool? supportsReasoningEffort;



  @JsonKey(
    
    name: r'supports_tools',
    required: false,
    includeIfNull: false,
  )


  final bool? supportsTools;



  @JsonKey(
    
    name: r'supports_vision',
    required: false,
    includeIfNull: false,
  )


  final bool? supportsVision;



  @JsonKey(
    
    name: r'context_window',
    required: false,
    includeIfNull: false,
  )


  final int? contextWindow;



  @JsonKey(
    
    name: r'router_eligible',
    required: false,
    includeIfNull: false,
  )


  final bool? routerEligible;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SelectionCandidate &&
      other.modelRef == modelRef &&
      other.providerScope == providerScope &&
      other.provider == provider &&
      other.modelId == modelId &&
      other.displayName == displayName &&
      other.aliases == aliases &&
      other.costTier == costTier &&
      other.supportsReasoningEffort == supportsReasoningEffort &&
      other.supportsTools == supportsTools &&
      other.supportsVision == supportsVision &&
      other.contextWindow == contextWindow &&
      other.routerEligible == routerEligible;

    @override
    int get hashCode =>
        modelRef.hashCode +
        providerScope.hashCode +
        provider.hashCode +
        modelId.hashCode +
        displayName.hashCode +
        aliases.hashCode +
        costTier.hashCode +
        supportsReasoningEffort.hashCode +
        supportsTools.hashCode +
        supportsVision.hashCode +
        contextWindow.hashCode +
        routerEligible.hashCode;

  factory SelectionCandidate.fromJson(Map<String, dynamic> json) => _$SelectionCandidateFromJson(json);

  Map<String, dynamic> toJson() => _$SelectionCandidateToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

