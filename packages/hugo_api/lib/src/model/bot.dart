//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'bot.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Bot {
  /// Returns a new [Bot] instance.
  Bot({

     this.id,

     this.name,

     this.avatar,

     this.instructions,

     this.models,

     this.computerId,

     this.placement,

     this.approvalMode,

     this.memoryOn,

     this.version,

     this.deletedAt,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



  @JsonKey(
    
    name: r'avatar',
    required: false,
    includeIfNull: false,
  )


  final String? avatar;



  @JsonKey(
    
    name: r'instructions',
    required: false,
    includeIfNull: false,
  )


  final String? instructions;



  @JsonKey(
    
    name: r'models',
    required: false,
    includeIfNull: false,
  )


  final Object? models;



  @JsonKey(
    
    name: r'computer_id',
    required: false,
    includeIfNull: false,
  )


  final String? computerId;



  @JsonKey(
    
    name: r'placement',
    required: false,
    includeIfNull: false,
  )


  final String? placement;



  @JsonKey(
    
    name: r'approval_mode',
    required: false,
    includeIfNull: false,
  )


  final String? approvalMode;



  @JsonKey(
    
    name: r'memory_on',
    required: false,
    includeIfNull: false,
  )


  final bool? memoryOn;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;



  @JsonKey(
    
    name: r'deleted_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? deletedAt;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Bot &&
      other.id == id &&
      other.name == name &&
      other.avatar == avatar &&
      other.instructions == instructions &&
      other.models == models &&
      other.computerId == computerId &&
      other.placement == placement &&
      other.approvalMode == approvalMode &&
      other.memoryOn == memoryOn &&
      other.version == version &&
      other.deletedAt == deletedAt &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        avatar.hashCode +
        instructions.hashCode +
        (models == null ? 0 : models.hashCode) +
        computerId.hashCode +
        placement.hashCode +
        approvalMode.hashCode +
        memoryOn.hashCode +
        version.hashCode +
        deletedAt.hashCode +
        createdAt.hashCode;

  factory Bot.fromJson(Map<String, dynamic> json) => _$BotFromJson(json);

  Map<String, dynamic> toJson() => _$BotToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

