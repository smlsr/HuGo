//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/jev_prompt_complexity_tier.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'jev_prompt_signals.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class JevPromptSignals {
  /// Returns a new [JevPromptSignals] instance.
  JevPromptSignals({

    required  this.charCount,

    required  this.estimatedTokens,

    required  this.complexityTier,

    required  this.cues,
  });

  @JsonKey(
    
    name: r'char_count',
    required: true,
    includeIfNull: false,
  )


  final int charCount;



  @JsonKey(
    
    name: r'estimated_tokens',
    required: true,
    includeIfNull: false,
  )


  final int estimatedTokens;



  @JsonKey(
    
    name: r'complexity_tier',
    required: true,
    includeIfNull: false,
  )


  final JevPromptComplexityTier complexityTier;



  @JsonKey(
    
    name: r'cues',
    required: true,
    includeIfNull: false,
  )


  final List<String> cues;





    @override
    bool operator ==(Object other) => identical(this, other) || other is JevPromptSignals &&
      other.charCount == charCount &&
      other.estimatedTokens == estimatedTokens &&
      other.complexityTier == complexityTier &&
      other.cues == cues;

    @override
    int get hashCode =>
        charCount.hashCode +
        estimatedTokens.hashCode +
        complexityTier.hashCode +
        cues.hashCode;

  factory JevPromptSignals.fromJson(Map<String, dynamic> json) => _$JevPromptSignalsFromJson(json);

  Map<String, dynamic> toJson() => _$JevPromptSignalsToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

