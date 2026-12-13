//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_channel.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseChannel {
  /// Returns a new [ShowcaseChannel] instance.
  ShowcaseChannel({

    required  this.name,

    required  this.instructions,

    required  this.routing,

     this.leadBot,

    required  this.members,
  });

  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'instructions',
    required: true,
    includeIfNull: false,
  )


  final String instructions;



  @JsonKey(
    
    name: r'routing',
    required: true,
    includeIfNull: false,
  )


  final String routing;



  @JsonKey(
    
    name: r'lead_bot',
    required: false,
    includeIfNull: false,
  )


  final String? leadBot;



  @JsonKey(
    
    name: r'members',
    required: true,
    includeIfNull: false,
  )


  final List<String> members;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseChannel &&
      other.name == name &&
      other.instructions == instructions &&
      other.routing == routing &&
      other.leadBot == leadBot &&
      other.members == members;

    @override
    int get hashCode =>
        name.hashCode +
        instructions.hashCode +
        routing.hashCode +
        leadBot.hashCode +
        members.hashCode;

  factory ShowcaseChannel.fromJson(Map<String, dynamic> json) => _$ShowcaseChannelFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseChannelToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

