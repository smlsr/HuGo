//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'mcp_server.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class McpServer {
  /// Returns a new [McpServer] instance.
  McpServer({

     this.id,

     this.name,

     this.transport,

     this.command,

     this.args,

     this.url,

     this.runsOn,

     this.scope,

     this.source_,

     this.enabled,

     this.sampling,

     this.tools,

     this.health,

     this.version,

     this.envKeys,

     this.headerKeys,

     this.oauthConnected,

     this.queued,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



  @JsonKey(
    
    name: r'transport',
    required: false,
    includeIfNull: false,
  )


  final String? transport;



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


  final Object? args;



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
    
    name: r'source',
    required: false,
    includeIfNull: false,
  )


  final String? source_;



  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;



  @JsonKey(
    
    name: r'sampling',
    required: false,
    includeIfNull: false,
  )


  final bool? sampling;



  @JsonKey(
    
    name: r'tools',
    required: false,
    includeIfNull: false,
  )


  final Object? tools;



  @JsonKey(
    
    name: r'health',
    required: false,
    includeIfNull: false,
  )


  final String? health;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;



      /// Environment variable names referenced by the server (values are never returned).
  @JsonKey(
    
    name: r'env_keys',
    required: false,
    includeIfNull: false,
  )


  final List<String>? envKeys;



      /// Header names referenced by the server (values are never returned).
  @JsonKey(
    
    name: r'header_keys',
    required: false,
    includeIfNull: false,
  )


  final List<String>? headerKeys;



      /// True when an OAuth token bundle is linked for this server (tokens are never returned).
  @JsonKey(
    
    name: r'oauth_connected',
    required: false,
    includeIfNull: false,
  )


  final bool? oauthConnected;



      /// True when a bot-side sync command was queued for this mutation.
  @JsonKey(
    
    name: r'queued',
    required: false,
    includeIfNull: false,
  )


  final bool? queued;





    @override
    bool operator ==(Object other) => identical(this, other) || other is McpServer &&
      other.id == id &&
      other.name == name &&
      other.transport == transport &&
      other.command == command &&
      other.args == args &&
      other.url == url &&
      other.runsOn == runsOn &&
      other.scope == scope &&
      other.source_ == source_ &&
      other.enabled == enabled &&
      other.sampling == sampling &&
      other.tools == tools &&
      other.health == health &&
      other.version == version &&
      other.envKeys == envKeys &&
      other.headerKeys == headerKeys &&
      other.oauthConnected == oauthConnected &&
      other.queued == queued;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        transport.hashCode +
        command.hashCode +
        (args == null ? 0 : args.hashCode) +
        url.hashCode +
        runsOn.hashCode +
        scope.hashCode +
        source_.hashCode +
        enabled.hashCode +
        sampling.hashCode +
        (tools == null ? 0 : tools.hashCode) +
        health.hashCode +
        version.hashCode +
        envKeys.hashCode +
        headerKeys.hashCode +
        oauthConnected.hashCode +
        queued.hashCode;

  factory McpServer.fromJson(Map<String, dynamic> json) => _$McpServerFromJson(json);

  Map<String, dynamic> toJson() => _$McpServerToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

