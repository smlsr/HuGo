//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/mcp_gateway_error.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'mcp_gateway.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class McpGateway {
  /// Returns a new [McpGateway] instance.
  McpGateway({

    required  this.jsonrpc,

     this.id,

     this.result,

     this.error,
  });

      /// JSON-RPC protocol version (`\"2.0\"`).
  @JsonKey(
    
    name: r'jsonrpc',
    required: true,
    includeIfNull: false,
  )


  final String jsonrpc;



      /// Matching JSON-RPC correlation identifier from the request.
  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final Object? id;



      /// Method result payload on success (multiplexed `<server>__<tool>` lists, tool call content blocks, resources, prompts, or capabilities).
  @JsonKey(
    
    name: r'result',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? result;



  @JsonKey(
    
    name: r'error',
    required: false,
    includeIfNull: false,
  )


  final McpGatewayError? error;





    @override
    bool operator ==(Object other) => identical(this, other) || other is McpGateway &&
      other.jsonrpc == jsonrpc &&
      other.id == id &&
      other.result == result &&
      other.error == error;

    @override
    int get hashCode =>
        jsonrpc.hashCode +
        (id == null ? 0 : id.hashCode) +
        result.hashCode +
        error.hashCode;

  factory McpGateway.fromJson(Map<String, dynamic> json) => _$McpGatewayFromJson(json);

  Map<String, dynamic> toJson() => _$McpGatewayToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

