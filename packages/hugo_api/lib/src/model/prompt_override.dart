//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_scope_kind.dart';
import 'package:hugo_api/src/model/prompt_merge_mode.dart';
import 'package:hugo_api/src/model/prompt_override_status.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_override.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptOverride {
  /// Returns a new [PromptOverride] instance.
  PromptOverride({

    required  this.id,

     this.accountId,

    required  this.scopeKind,

    required  this.scopeId,

    required  this.slotId,

    required  this.mode,

    required  this.status,

     this.template,

     this.varsDefault,

    required  this.version,

     this.checksum,

     this.note,

     this.createdBy,

     this.createdAt,

     this.updatedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



  @JsonKey(
    
    name: r'scope_kind',
    required: true,
    includeIfNull: false,
  )


  final PromptScopeKind scopeKind;



      /// Empty for platform/account; bot, channel, board or routine ULID; `<botId>/<task-slug>` for task.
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
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final PromptOverrideStatus status;



  @JsonKey(
    
    name: r'template',
    required: false,
    includeIfNull: false,
  )


  final String? template;



  @JsonKey(
    
    name: r'vars_default',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? varsDefault;



  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'checksum',
    required: false,
    includeIfNull: false,
  )


  final String? checksum;



  @JsonKey(
    
    name: r'note',
    required: false,
    includeIfNull: false,
  )


  final String? note;



  @JsonKey(
    
    name: r'created_by',
    required: false,
    includeIfNull: false,
  )


  final String? createdBy;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptOverride &&
      other.id == id &&
      other.accountId == accountId &&
      other.scopeKind == scopeKind &&
      other.scopeId == scopeId &&
      other.slotId == slotId &&
      other.mode == mode &&
      other.status == status &&
      other.template == template &&
      other.varsDefault == varsDefault &&
      other.version == version &&
      other.checksum == checksum &&
      other.note == note &&
      other.createdBy == createdBy &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        accountId.hashCode +
        scopeKind.hashCode +
        scopeId.hashCode +
        slotId.hashCode +
        mode.hashCode +
        status.hashCode +
        template.hashCode +
        varsDefault.hashCode +
        version.hashCode +
        checksum.hashCode +
        note.hashCode +
        createdBy.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode;

  factory PromptOverride.fromJson(Map<String, dynamic> json) => _$PromptOverrideFromJson(json);

  Map<String, dynamic> toJson() => _$PromptOverrideToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

