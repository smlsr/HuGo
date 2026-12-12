//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'mcp_gateway_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class McpGatewayRequest {
  /// Returns a new [McpGatewayRequest] instance.
  McpGatewayRequest({

     this.jsonrpc,

     this.id,

     this.method,

     this.params,
  });

      /// JSON-RPC protocol version (`\"2.0\"`).
  @JsonKey(
    
    name: r'jsonrpc',
    required: false,
    includeIfNull: false,
  )


  final String? jsonrpc;



      /// Caller-chosen JSON-RPC correlation identifier (string or integer; omitted for notifications).
  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final Object? id;



      /// MCP JSON-RPC method (`initialize`, `notifications/initialized`, `ping`, `tools/list`, `tools/call`, `resources/list`, `resources/read`, `prompts/list`).
  @JsonKey(
    
    name: r'method',
    required: false,
    includeIfNull: false,
  )


  final String? method;



      /// Optional method-specific JSON-RPC parameters.
  @JsonKey(
    
    name: r'params',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? params;





    @override
    bool operator ==(Object other) => identical(this, other) || other is McpGatewayRequest &&
      other.jsonrpc == jsonrpc &&
      other.id == id &&
      other.method == method &&
      other.params == params;

    @override
    int get hashCode =>
        jsonrpc.hashCode +
        (id == null ? 0 : id.hashCode) +
        method.hashCode +
        params.hashCode;

  factory McpGatewayRequest.fromJson(Map<String, dynamic> json) => _$McpGatewayRequestFromJson(json);

  Map<String, dynamic> toJson() => _$McpGatewayRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

