//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_placement.dart';
import 'package:hugo_api/src/model/prompt_scope_kind.dart';
import 'package:hugo_api/src/model/prompt_model_role.dart';
import 'package:hugo_api/src/model/prompt_stage.dart';
import 'package:hugo_api/src/model/prompt_slot_group.dart';
import 'package:hugo_api/src/model/prompt_slot_var.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_slot.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptSlot {
  /// Returns a new [PromptSlot] instance.
  PromptSlot({

    required  this.id,

    required  this.stage,

    required  this.group,

    required  this.placement,

     this.order,

     this.modelRole,

    required  this.levels,

    required  this.locked,

     this.maxBytes,

     this.defaultTemplate,

     this.vars,

     this.outputSchema,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'stage',
    required: true,
    includeIfNull: false,
  )


  final PromptStage stage;



  @JsonKey(
    
    name: r'group',
    required: true,
    includeIfNull: false,
  )


  final PromptSlotGroup group;



  @JsonKey(
    
    name: r'placement',
    required: true,
    includeIfNull: false,
  )


  final PromptPlacement placement;



  @JsonKey(
    
    name: r'order',
    required: false,
    includeIfNull: false,
  )


  final int? order;



  @JsonKey(
    
    name: r'model_role',
    required: false,
    includeIfNull: false,
  )


  final PromptModelRole? modelRole;



  @JsonKey(
    
    name: r'levels',
    required: true,
    includeIfNull: false,
  )


  final List<PromptScopeKind> levels;



      /// Only platform may replace or disable; lower levels may append where `levels` allows.
  @JsonKey(
    
    name: r'locked',
    required: true,
    includeIfNull: false,
  )


  final bool locked;



  @JsonKey(
    
    name: r'max_bytes',
    required: false,
    includeIfNull: false,
  )


  final int? maxBytes;



  @JsonKey(
    
    name: r'default_template',
    required: false,
    includeIfNull: false,
  )


  final String? defaultTemplate;



  @JsonKey(
    
    name: r'vars',
    required: false,
    includeIfNull: false,
  )


  final List<PromptSlotVar>? vars;



      /// Side-call slots: strict JSON Schema of the output (one repair, then fail closed).
  @JsonKey(
    
    name: r'output_schema',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? outputSchema;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptSlot &&
      other.id == id &&
      other.stage == stage &&
      other.group == group &&
      other.placement == placement &&
      other.order == order &&
      other.modelRole == modelRole &&
      other.levels == levels &&
      other.locked == locked &&
      other.maxBytes == maxBytes &&
      other.defaultTemplate == defaultTemplate &&
      other.vars == vars &&
      other.outputSchema == outputSchema;

    @override
    int get hashCode =>
        id.hashCode +
        stage.hashCode +
        group.hashCode +
        placement.hashCode +
        order.hashCode +
        modelRole.hashCode +
        levels.hashCode +
        locked.hashCode +
        maxBytes.hashCode +
        defaultTemplate.hashCode +
        vars.hashCode +
        outputSchema.hashCode;

  factory PromptSlot.fromJson(Map<String, dynamic> json) => _$PromptSlotFromJson(json);

  Map<String, dynamic> toJson() => _$PromptSlotToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

