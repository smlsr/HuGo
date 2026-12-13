//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_block.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_preview_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptPreviewResponse {
  /// Returns a new [PromptPreviewResponse] instance.
  PromptPreviewResponse({

    required  this.packSha,

     this.renderedAt,

     this.timezone,

     this.totalEstimatedTokens,

     this.warnings,

    required  this.blocks,
  });

  @JsonKey(
    
    name: r'pack_sha',
    required: true,
    includeIfNull: false,
  )


  final String packSha;



  @JsonKey(
    
    name: r'rendered_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? renderedAt;



  @JsonKey(
    
    name: r'timezone',
    required: false,
    includeIfNull: false,
  )


  final String? timezone;



  @JsonKey(
    
    name: r'total_estimated_tokens',
    required: false,
    includeIfNull: false,
  )


  final int? totalEstimatedTokens;



  @JsonKey(
    
    name: r'warnings',
    required: false,
    includeIfNull: false,
  )


  final List<String>? warnings;



  @JsonKey(
    
    name: r'blocks',
    required: true,
    includeIfNull: false,
  )


  final List<PromptBlock> blocks;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptPreviewResponse &&
      other.packSha == packSha &&
      other.renderedAt == renderedAt &&
      other.timezone == timezone &&
      other.totalEstimatedTokens == totalEstimatedTokens &&
      other.warnings == warnings &&
      other.blocks == blocks;

    @override
    int get hashCode =>
        packSha.hashCode +
        renderedAt.hashCode +
        timezone.hashCode +
        totalEstimatedTokens.hashCode +
        warnings.hashCode +
        blocks.hashCode;

  factory PromptPreviewResponse.fromJson(Map<String, dynamic> json) => _$PromptPreviewResponseFromJson(json);

  Map<String, dynamic> toJson() => _$PromptPreviewResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

