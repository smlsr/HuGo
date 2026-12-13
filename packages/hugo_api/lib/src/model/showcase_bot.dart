//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/showcase_grant.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_bot.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseBot {
  /// Returns a new [ShowcaseBot] instance.
  ShowcaseBot({

    required  this.key,

    required  this.name,

     this.avatar,

    required  this.instructions,

    required  this.approvalMode,

    required  this.placement,

    required  this.memoryOn,

     this.models,

     this.defaultSelection,

    required  this.grants,
  });

  @JsonKey(
    
    name: r'key',
    required: true,
    includeIfNull: false,
  )


  final String key;



  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'avatar',
    required: false,
    includeIfNull: false,
  )


  final String? avatar;



  @JsonKey(
    
    name: r'instructions',
    required: true,
    includeIfNull: false,
  )


  final String instructions;



  @JsonKey(
    
    name: r'approval_mode',
    required: true,
    includeIfNull: false,
  )


  final String approvalMode;



  @JsonKey(
    
    name: r'placement',
    required: true,
    includeIfNull: false,
  )


  final String placement;



  @JsonKey(
    
    name: r'memory_on',
    required: true,
    includeIfNull: false,
  )


  final bool memoryOn;



  @JsonKey(
    
    name: r'models',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? models;



  @JsonKey(
    
    name: r'default_selection',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? defaultSelection;



  @JsonKey(
    
    name: r'grants',
    required: true,
    includeIfNull: false,
  )


  final List<ShowcaseGrant> grants;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseBot &&
      other.key == key &&
      other.name == name &&
      other.avatar == avatar &&
      other.instructions == instructions &&
      other.approvalMode == approvalMode &&
      other.placement == placement &&
      other.memoryOn == memoryOn &&
      other.models == models &&
      other.defaultSelection == defaultSelection &&
      other.grants == grants;

    @override
    int get hashCode =>
        key.hashCode +
        name.hashCode +
        avatar.hashCode +
        instructions.hashCode +
        approvalMode.hashCode +
        placement.hashCode +
        memoryOn.hashCode +
        models.hashCode +
        defaultSelection.hashCode +
        grants.hashCode;

  factory ShowcaseBot.fromJson(Map<String, dynamic> json) => _$ShowcaseBotFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseBotToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

