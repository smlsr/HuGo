//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_placement.dart';
import 'package:hugo_api/src/model/prompt_layer.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_effective_slot.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptEffectiveSlot {
  /// Returns a new [PromptEffectiveSlot] instance.
  PromptEffectiveSlot({

    required  this.slotId,

     this.placement,

     this.locked,

    required  this.layers,

     this.template,

     this.checksum,
  });

  @JsonKey(
    
    name: r'slot_id',
    required: true,
    includeIfNull: false,
  )


  final String slotId;



  @JsonKey(
    
    name: r'placement',
    required: false,
    includeIfNull: false,
  )


  final PromptPlacement? placement;



  @JsonKey(
    
    name: r'locked',
    required: false,
    includeIfNull: false,
  )


  final bool? locked;



  @JsonKey(
    
    name: r'layers',
    required: true,
    includeIfNull: false,
  )


  final List<PromptLayer> layers;



  @JsonKey(
    
    name: r'template',
    required: false,
    includeIfNull: false,
  )


  final String? template;



  @JsonKey(
    
    name: r'checksum',
    required: false,
    includeIfNull: false,
  )


  final String? checksum;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptEffectiveSlot &&
      other.slotId == slotId &&
      other.placement == placement &&
      other.locked == locked &&
      other.layers == layers &&
      other.template == template &&
      other.checksum == checksum;

    @override
    int get hashCode =>
        slotId.hashCode +
        placement.hashCode +
        locked.hashCode +
        layers.hashCode +
        template.hashCode +
        checksum.hashCode;

  factory PromptEffectiveSlot.fromJson(Map<String, dynamic> json) => _$PromptEffectiveSlotFromJson(json);

  Map<String, dynamic> toJson() => _$PromptEffectiveSlotToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

