//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_scope_kind.dart';
import 'package:hugo_api/src/model/prompt_merge_mode.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_override_create_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptOverrideCreateRequest {
  /// Returns a new [PromptOverrideCreateRequest] instance.
  PromptOverrideCreateRequest({

    required  this.scopeKind,

    required  this.scopeId,

    required  this.slotId,

    required  this.mode,

    required  this.template,

     this.varsDefault,

     this.note,
  });

  @JsonKey(
    
    name: r'scope_kind',
    required: true,
    includeIfNull: false,
  )


  final PromptScopeKind scopeKind;



  @JsonKey(
    
    name: r'scope_id',
    required: true,
    includeIfNull: false,
  )


  final String scopeId;



  @JsonKey(
    
    name: r'slot_id',
    required: true,
    includeIfNull: false,
  )


  final String slotId;



  @JsonKey(
    
    name: r'mode',
    required: true,
    includeIfNull: false,
  )


  final PromptMergeMode mode;



  @JsonKey(
    
    name: r'template',
    required: true,
    includeIfNull: false,
  )


  final String template;



  @JsonKey(
    
    name: r'vars_default',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? varsDefault;



  @JsonKey(
    
    name: r'note',
    required: false,
    includeIfNull: false,
  )


  final String? note;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptOverrideCreateRequest &&
      other.scopeKind == scopeKind &&
      other.scopeId == scopeId &&
      other.slotId == slotId &&
      other.mode == mode &&
      other.template == template &&
      other.varsDefault == varsDefault &&
      other.note == note;

    @override
    int get hashCode =>
        scopeKind.hashCode +
        scopeId.hashCode +
        slotId.hashCode +
        mode.hashCode +
        template.hashCode +
        varsDefault.hashCode +
        note.hashCode;

  factory PromptOverrideCreateRequest.fromJson(Map<String, dynamic> json) => _$PromptOverrideCreateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PromptOverrideCreateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

