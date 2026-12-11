//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'channel.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Channel {
  /// Returns a new [Channel] instance.
  Channel({

     this.id,

     this.name,

     this.instructions,

     this.leadBotId,

     this.routing,

     this.version,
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
    
    name: r'instructions',
    required: false,
    includeIfNull: false,
  )


  final String? instructions;



  @JsonKey(
    
    name: r'lead_bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? leadBotId;



  @JsonKey(
    
    name: r'routing',
    required: false,
    includeIfNull: false,
  )


  final String? routing;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Channel &&
      other.id == id &&
      other.name == name &&
      other.instructions == instructions &&
      other.leadBotId == leadBotId &&
      other.routing == routing &&
      other.version == version;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        instructions.hashCode +
        leadBotId.hashCode +
        routing.hashCode +
        version.hashCode;

  factory Channel.fromJson(Map<String, dynamic> json) => _$ChannelFromJson(json);

  Map<String, dynamic> toJson() => _$ChannelToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

