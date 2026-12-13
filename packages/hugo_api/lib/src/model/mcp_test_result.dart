//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/mcp_tool.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'mcp_test_result.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class McpTestResult {
  /// Returns a new [McpTestResult] instance.
  McpTestResult({

    required  this.serverId,

    required  this.ok,

    required  this.health,

     this.latencyMs,

     this.toolCount,

     this.tools,

     this.routingMode,

     this.policyReason,

     this.detail,

     this.checkedAt,
  });

  @JsonKey(
    
    name: r'server_id',
    required: true,
    includeIfNull: false,
  )


  final String serverId;



  @JsonKey(
    
    name: r'ok',
    required: true,
    includeIfNull: false,
  )


  final bool ok;



  @JsonKey(
    
    name: r'health',
    required: true,
    includeIfNull: false,
  )


  final String health;



  @JsonKey(
    
    name: r'latency_ms',
    required: false,
    includeIfNull: false,
  )


  final int? latencyMs;



  @JsonKey(
    
    name: r'tool_count',
    required: false,
    includeIfNull: false,
  )


  final int? toolCount;



  @JsonKey(
    
    name: r'tools',
    required: false,
    includeIfNull: false,
  )


  final List<McpTool>? tools;



  @JsonKey(
    
    name: r'routing_mode',
    required: false,
    includeIfNull: false,
  )


  final String? routingMode;



  @JsonKey(
    
    name: r'policy_reason',
    required: false,
    includeIfNull: false,
  )


  final String? policyReason;



  @JsonKey(
    
    name: r'detail',
    required: false,
    includeIfNull: false,
  )


  final String? detail;



  @JsonKey(
    
    name: r'checked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? checkedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is McpTestResult &&
      other.serverId == serverId &&
      other.ok == ok &&
      other.health == health &&
      other.latencyMs == latencyMs &&
      other.toolCount == toolCount &&
      other.tools == tools &&
      other.routingMode == routingMode &&
      other.policyReason == policyReason &&
      other.detail == detail &&
      other.checkedAt == checkedAt;

    @override
    int get hashCode =>
        serverId.hashCode +
        ok.hashCode +
        health.hashCode +
        latencyMs.hashCode +
        toolCount.hashCode +
        tools.hashCode +
        routingMode.hashCode +
        policyReason.hashCode +
        detail.hashCode +
        checkedAt.hashCode;

  factory McpTestResult.fromJson(Map<String, dynamic> json) => _$McpTestResultFromJson(json);

  Map<String, dynamic> toJson() => _$McpTestResultToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

