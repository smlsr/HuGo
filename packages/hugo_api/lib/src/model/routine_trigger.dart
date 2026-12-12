//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'routine_trigger.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RoutineTrigger {
  /// Returns a new [RoutineTrigger] instance.
  RoutineTrigger({

     this.id,

     this.routineId,

     this.kind,

     this.spec,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'routine_id',
    required: false,
    includeIfNull: false,
  )


  final String? routineId;



  @JsonKey(
    
    name: r'kind',
    required: false,
    includeIfNull: false,
  )


  final RoutineTriggerKindEnum? kind;



  @JsonKey(
    
    name: r'spec',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? spec;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RoutineTrigger &&
      other.id == id &&
      other.routineId == routineId &&
      other.kind == kind &&
      other.spec == spec;

    @override
    int get hashCode =>
        id.hashCode +
        routineId.hashCode +
        kind.hashCode +
        spec.hashCode;

  factory RoutineTrigger.fromJson(Map<String, dynamic> json) => _$RoutineTriggerFromJson(json);

  Map<String, dynamic> toJson() => _$RoutineTriggerToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum RoutineTriggerKindEnum {
@JsonValue(r'schedule')
schedule(r'schedule'),
@JsonValue(r'once')
once(r'once'),
@JsonValue(r'webhook')
webhook(r'webhook'),
@JsonValue(r'email')
email(r'email'),
@JsonValue(r'app_event')
appEvent(r'app_event'),
@JsonValue(r'watch')
watch(r'watch'),
@JsonValue(r'page')
page(r'page'),
@JsonValue(r'manual')
manual(r'manual');

const RoutineTriggerKindEnum(this.value);

final String value;

@override
String toString() => value;
}


