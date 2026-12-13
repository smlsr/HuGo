//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'mcp_parse_draft.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class McpParseDraft {
  /// Returns a new [McpParseDraft] instance.
  McpParseDraft({

    required  this.name,

    required  this.transport,

     this.command,

     this.args,

     this.url,

     this.runsOn,

     this.scope,

     this.envKeys,

     this.headerKeys,

     this.missingFields,

     this.warnings,
  });

  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'transport',
    required: true,
    includeIfNull: false,
  )


  final String transport;



  @JsonKey(
    
    name: r'command',
    required: false,
    includeIfNull: false,
  )


  final String? command;



  @JsonKey(
    
    name: r'args',
    required: false,
    includeIfNull: false,
  )


  final List<String>? args;



  @JsonKey(
    
    name: r'url',
    required: false,
    includeIfNull: false,
  )


  final String? url;



  @JsonKey(
    
    name: r'runs_on',
    required: false,
    includeIfNull: false,
  )


  final String? runsOn;



  @JsonKey(
    
    name: r'scope',
    required: false,
    includeIfNull: false,
  )


  final String? scope;



  @JsonKey(
    
    name: r'env_keys',
    required: false,
    includeIfNull: false,
  )


  final List<String>? envKeys;



  @JsonKey(
    
    name: r'header_keys',
    required: false,
    includeIfNull: false,
  )


  final List<String>? headerKeys;



  @JsonKey(
    
    name: r'missing_fields',
    required: false,
    includeIfNull: false,
  )


  final List<String>? missingFields;



  @JsonKey(
    
    name: r'warnings',
    required: false,
    includeIfNull: false,
  )


  final List<String>? warnings;





    @override
    bool operator ==(Object other) => identical(this, other) || other is McpParseDraft &&
      other.name == name &&
      other.transport == transport &&
      other.command == command &&
      other.args == args &&
      other.url == url &&
      other.runsOn == runsOn &&
      other.scope == scope &&
      other.envKeys == envKeys &&
      other.headerKeys == headerKeys &&
      other.missingFields == missingFields &&
      other.warnings == warnings;

    @override
    int get hashCode =>
        name.hashCode +
        transport.hashCode +
        command.hashCode +
        args.hashCode +
        url.hashCode +
        runsOn.hashCode +
        scope.hashCode +
        envKeys.hashCode +
        headerKeys.hashCode +
        missingFields.hashCode +
        warnings.hashCode;

  factory McpParseDraft.fromJson(Map<String, dynamic> json) => _$McpParseDraftFromJson(json);

  Map<String, dynamic> toJson() => _$McpParseDraftToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

