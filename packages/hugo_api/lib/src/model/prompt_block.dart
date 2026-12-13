//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_placement.dart';
import 'package:hugo_api/src/model/prompt_layer.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_block.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptBlock {
  /// Returns a new [PromptBlock] instance.
  PromptBlock({

    required  this.slotId,

    required  this.placement,

     this.text,

     this.bytes,

     this.estimatedTokens,

     this.truncated,

     this.redactions,

     this.checksum,

     this.layers,
  });

  @JsonKey(
    
    name: r'slot_id',
    required: true,
    includeIfNull: false,
  )


  final String slotId;



  @JsonKey(
    
    name: r'placement',
    required: true,
    includeIfNull: false,
  )


  final PromptPlacement placement;



      /// Rendered text; secrets as `[secret:<name>]`.
  @JsonKey(
    
    name: r'text',
    required: false,
    includeIfNull: false,
  )


  final String? text;



  @JsonKey(
    
    name: r'bytes',
    required: false,
    includeIfNull: false,
  )


  final int? bytes;



  @JsonKey(
    
    name: r'estimated_tokens',
    required: false,
    includeIfNull: false,
  )


  final int? estimatedTokens;



  @JsonKey(
    
    name: r'truncated',
    required: false,
    includeIfNull: false,
  )


  final bool? truncated;



  @JsonKey(
    
    name: r'redactions',
    required: false,
    includeIfNull: false,
  )


  final int? redactions;



  @JsonKey(
    
    name: r'checksum',
    required: false,
    includeIfNull: false,
  )


  final String? checksum;



  @JsonKey(
    
    name: r'layers',
    required: false,
    includeIfNull: false,
  )


  final List<PromptLayer>? layers;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptBlock &&
      other.slotId == slotId &&
      other.placement == placement &&
      other.text == text &&
      other.bytes == bytes &&
      other.estimatedTokens == estimatedTokens &&
      other.truncated == truncated &&
      other.redactions == redactions &&
      other.checksum == checksum &&
      other.layers == layers;

    @override
    int get hashCode =>
        slotId.hashCode +
        placement.hashCode +
        text.hashCode +
        bytes.hashCode +
        estimatedTokens.hashCode +
        truncated.hashCode +
        redactions.hashCode +
        checksum.hashCode +
        layers.hashCode;

  factory PromptBlock.fromJson(Map<String, dynamic> json) => _$PromptBlockFromJson(json);

  Map<String, dynamic> toJson() => _$PromptBlockToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

