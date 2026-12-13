//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'delivery_target.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DeliveryTarget {
  /// Returns a new [DeliveryTarget] instance.
  DeliveryTarget({

    required  this.kind,

     this.id,
  });

      /// Target kind.
  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final DeliveryTargetKindEnum kind;



  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DeliveryTarget &&
      other.kind == kind &&
      other.id == id;

    @override
    int get hashCode =>
        kind.hashCode +
        id.hashCode;

  factory DeliveryTarget.fromJson(Map<String, dynamic> json) => _$DeliveryTargetFromJson(json);

  Map<String, dynamic> toJson() => _$DeliveryTargetToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Target kind.
enum DeliveryTargetKindEnum {
@JsonValue(r'conversation')
conversation(r'conversation'),
@JsonValue(r'channel')
channel(r'channel'),
@JsonValue(r'board')
board(r'board'),
@JsonValue(r'brief')
brief(r'brief'),
@JsonValue(r'email')
email(r'email');

const DeliveryTargetKindEnum(this.value);

final String value;

@override
String toString() => value;
}


