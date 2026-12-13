//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'mcp_tool.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class McpTool {
  /// Returns a new [McpTool] instance.
  McpTool({

    required  this.name,

     this.description,

    required  this.policy,

     this.defaultPolicy,

     this.readOnly,

     this.destructive,

     this.openWorld,
  });

  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'description',
    required: false,
    includeIfNull: false,
  )


  final String? description;



  @JsonKey(
    
    name: r'policy',
    required: true,
    includeIfNull: false,
  )


  final McpToolPolicyEnum policy;



  @JsonKey(
    
    name: r'default_policy',
    required: false,
    includeIfNull: false,
  )


  final McpToolDefaultPolicyEnum? defaultPolicy;



  @JsonKey(
    
    name: r'read_only',
    required: false,
    includeIfNull: false,
  )


  final bool? readOnly;



  @JsonKey(
    
    name: r'destructive',
    required: false,
    includeIfNull: false,
  )


  final bool? destructive;



  @JsonKey(
    
    name: r'open_world',
    required: false,
    includeIfNull: false,
  )


  final bool? openWorld;





    @override
    bool operator ==(Object other) => identical(this, other) || other is McpTool &&
      other.name == name &&
      other.description == description &&
      other.policy == policy &&
      other.defaultPolicy == defaultPolicy &&
      other.readOnly == readOnly &&
      other.destructive == destructive &&
      other.openWorld == openWorld;

    @override
    int get hashCode =>
        name.hashCode +
        description.hashCode +
        policy.hashCode +
        defaultPolicy.hashCode +
        readOnly.hashCode +
        destructive.hashCode +
        openWorld.hashCode;

  factory McpTool.fromJson(Map<String, dynamic> json) => _$McpToolFromJson(json);

  Map<String, dynamic> toJson() => _$McpToolToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum McpToolPolicyEnum {
@JsonValue(r'allow')
allow(r'allow'),
@JsonValue(r'ask')
ask(r'ask'),
@JsonValue(r'block')
block(r'block');

const McpToolPolicyEnum(this.value);

final String value;

@override
String toString() => value;
}


enum McpToolDefaultPolicyEnum {
@JsonValue(r'allow')
allow(r'allow'),
@JsonValue(r'ask')
ask(r'ask'),
@JsonValue(r'block')
block(r'block');

const McpToolDefaultPolicyEnum(this.value);

final String value;

@override
String toString() => value;
}


