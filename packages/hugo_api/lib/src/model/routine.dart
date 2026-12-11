//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'routine.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Routine {
  /// Returns a new [Routine] instance.
  Routine({

     this.id,

     this.botId,

     this.name,

     this.instruction,

     this.model,

     this.enabled,

     this.rememberItems,

     this.retry,

     this.version,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



  @JsonKey(
    
    name: r'instruction',
    required: false,
    includeIfNull: false,
  )


  final String? instruction;



  @JsonKey(
    
    name: r'model',
    required: false,
    includeIfNull: false,
  )


  final Object? model;



  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;



  @JsonKey(
    
    name: r'remember_items',
    required: false,
    includeIfNull: false,
  )


  final bool? rememberItems;



  @JsonKey(
    
    name: r'retry',
    required: false,
    includeIfNull: false,
  )


  final String? retry;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Routine &&
      other.id == id &&
      other.botId == botId &&
      other.name == name &&
      other.instruction == instruction &&
      other.model == model &&
      other.enabled == enabled &&
      other.rememberItems == rememberItems &&
      other.retry == retry &&
      other.version == version;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        name.hashCode +
        instruction.hashCode +
        (model == null ? 0 : model.hashCode) +
        enabled.hashCode +
        rememberItems.hashCode +
        retry.hashCode +
        version.hashCode;

  factory Routine.fromJson(Map<String, dynamic> json) => _$RoutineFromJson(json);

  Map<String, dynamic> toJson() => _$RoutineToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

