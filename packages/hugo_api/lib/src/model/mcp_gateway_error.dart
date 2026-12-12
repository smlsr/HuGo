//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'mcp_gateway_error.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class McpGatewayError {
  /// Returns a new [McpGatewayError] instance.
  McpGatewayError({

    required  this.code,

    required  this.message,

     this.data,
  });

      /// JSON-RPC 2.0 error code (for example -32600, -32601, -32602, -32603, -32001, -32003).
  @JsonKey(
    
    name: r'code',
    required: true,
    includeIfNull: false,
  )


  final int code;



      /// Sanitized, secret-scrubbed human-readable error message.
  @JsonKey(
    
    name: r'message',
    required: true,
    includeIfNull: false,
  )


  final String message;



      /// Optional non-secret structured error detail (for example `{\"code\":\"ssrf_blocked\"}`).
  @JsonKey(
    
    name: r'data',
    required: false,
    includeIfNull: false,
  )


  final Object? data;





    @override
    bool operator ==(Object other) => identical(this, other) || other is McpGatewayError &&
      other.code == code &&
      other.message == message &&
      other.data == data;

    @override
    int get hashCode =>
        code.hashCode +
        message.hashCode +
        (data == null ? 0 : data.hashCode);

  factory McpGatewayError.fromJson(Map<String, dynamic> json) => _$McpGatewayErrorFromJson(json);

  Map<String, dynamic> toJson() => _$McpGatewayErrorToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

