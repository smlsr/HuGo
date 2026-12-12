//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/mcp_parse_draft.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'mcp_parse_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class McpParseResponse {
  /// Returns a new [McpParseResponse] instance.
  McpParseResponse({

    required  this.kind,

    required  this.drafts,
  });

  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final String kind;



  @JsonKey(
    
    name: r'drafts',
    required: true,
    includeIfNull: false,
  )


  final List<McpParseDraft> drafts;





    @override
    bool operator ==(Object other) => identical(this, other) || other is McpParseResponse &&
      other.kind == kind &&
      other.drafts == drafts;

    @override
    int get hashCode =>
        kind.hashCode +
        drafts.hashCode;

  factory McpParseResponse.fromJson(Map<String, dynamic> json) => _$McpParseResponseFromJson(json);

  Map<String, dynamic> toJson() => _$McpParseResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

