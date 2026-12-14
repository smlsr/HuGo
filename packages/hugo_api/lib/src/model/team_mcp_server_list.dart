//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/team_mcp_server.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'team_mcp_server_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeamMcpServerList {
  /// Returns a new [TeamMcpServerList] instance.
  TeamMcpServerList({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<TeamMcpServer> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeamMcpServerList &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory TeamMcpServerList.fromJson(Map<String, dynamic> json) => _$TeamMcpServerListFromJson(json);

  Map<String, dynamic> toJson() => _$TeamMcpServerListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

