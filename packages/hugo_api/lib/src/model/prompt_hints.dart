//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_hints.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptHints {
  /// Returns a new [PromptHints] instance.
  PromptHints({

     this.approxTokens,

     this.attachmentCount,

     this.hasImages,

     this.requiresTools,

     this.requiresVision,

     this.recentTurnCount,
  });

          // minimum: 0
  @JsonKey(
    
    name: r'approx_tokens',
    required: false,
    includeIfNull: false,
  )


  final int? approxTokens;



          // minimum: 0
  @JsonKey(
    
    name: r'attachment_count',
    required: false,
    includeIfNull: false,
  )


  final int? attachmentCount;



  @JsonKey(
    
    name: r'has_images',
    required: false,
    includeIfNull: false,
  )


  final bool? hasImages;



  @JsonKey(
    
    name: r'requires_tools',
    required: false,
    includeIfNull: false,
  )


  final bool? requiresTools;



  @JsonKey(
    
    name: r'requires_vision',
    required: false,
    includeIfNull: false,
  )


  final bool? requiresVision;



          // minimum: 0
  @JsonKey(
    
    name: r'recent_turn_count',
    required: false,
    includeIfNull: false,
  )


  final int? recentTurnCount;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptHints &&
      other.approxTokens == approxTokens &&
      other.attachmentCount == attachmentCount &&
      other.hasImages == hasImages &&
      other.requiresTools == requiresTools &&
      other.requiresVision == requiresVision &&
      other.recentTurnCount == recentTurnCount;

    @override
    int get hashCode =>
        approxTokens.hashCode +
        attachmentCount.hashCode +
        hasImages.hashCode +
        requiresTools.hashCode +
        requiresVision.hashCode +
        recentTurnCount.hashCode;

  factory PromptHints.fromJson(Map<String, dynamic> json) => _$PromptHintsFromJson(json);

  Map<String, dynamic> toJson() => _$PromptHintsToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

