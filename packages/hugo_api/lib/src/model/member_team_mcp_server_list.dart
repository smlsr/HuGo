//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/member_team_mcp_server.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'member_team_mcp_server_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class MemberTeamMcpServerList {
  /// Returns a new [MemberTeamMcpServerList] instance.
  MemberTeamMcpServerList({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<MemberTeamMcpServer> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is MemberTeamMcpServerList &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory MemberTeamMcpServerList.fromJson(Map<String, dynamic> json) => _$MemberTeamMcpServerListFromJson(json);

  Map<String, dynamic> toJson() => _$MemberTeamMcpServerListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

