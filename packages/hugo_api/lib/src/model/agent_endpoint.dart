//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'agent_endpoint.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AgentEndpoint {
  /// Returns a new [AgentEndpoint] instance.
  AgentEndpoint({

    required  this.address,

    required  this.botId,

     this.taskSlug,

     this.accountId,
  });

  @JsonKey(
    
    name: r'address',
    required: true,
    includeIfNull: false,
  )


  final String address;



  @JsonKey(
    
    name: r'bot_id',
    required: true,
    includeIfNull: false,
  )


  final String botId;



  @JsonKey(
    
    name: r'task_slug',
    required: false,
    includeIfNull: false,
  )


  final String? taskSlug;



  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AgentEndpoint &&
      other.address == address &&
      other.botId == botId &&
      other.taskSlug == taskSlug &&
      other.accountId == accountId;

    @override
    int get hashCode =>
        address.hashCode +
        botId.hashCode +
        taskSlug.hashCode +
        accountId.hashCode;

  factory AgentEndpoint.fromJson(Map<String, dynamic> json) => _$AgentEndpointFromJson(json);

  Map<String, dynamic> toJson() => _$AgentEndpointToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

