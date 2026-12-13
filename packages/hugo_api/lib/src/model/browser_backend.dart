//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/browser_backend_kind.dart';
import 'package:hugo_api/src/model/browser_backend_health_state.dart';
import 'package:hugo_api/src/model/browser_tier.dart';
import 'package:hugo_api/src/model/browser_runs_on.dart';
import 'package:hugo_api/src/model/browser_credential_source.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'browser_backend.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BrowserBackend {
  /// Returns a new [BrowserBackend] instance.
  BrowserBackend({

    required  this.id,

    required  this.name,

    required  this.kind,

    required  this.tier,

    required  this.runsOn,

    required  this.enabled,

     this.endpointUrl,

     this.config,

    required  this.credentialSource,

     this.secretRef,

    required  this.hasSecret,

    required  this.health,

     this.lastProbedAt,

    required  this.version,

    required  this.createdAt,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final BrowserBackendKind kind;



  @JsonKey(
    
    name: r'tier',
    required: true,
    includeIfNull: false,
  )


  final BrowserTier tier;



  @JsonKey(
    
    name: r'runs_on',
    required: true,
    includeIfNull: false,
  )


  final BrowserRunsOn runsOn;



  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



  @JsonKey(
    
    name: r'endpoint_url',
    required: false,
    includeIfNull: false,
  )


  final String? endpointUrl;



  @JsonKey(
    
    name: r'config',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? config;



  @JsonKey(
    
    name: r'credential_source',
    required: true,
    includeIfNull: false,
  )


  final BrowserCredentialSource credentialSource;



  @JsonKey(
    
    name: r'secret_ref',
    required: false,
    includeIfNull: false,
  )


  final String? secretRef;



  @JsonKey(
    
    name: r'has_secret',
    required: true,
    includeIfNull: false,
  )


  final bool hasSecret;



  @JsonKey(
    
    name: r'health',
    required: true,
    includeIfNull: false,
  )


  final BrowserBackendHealthState health;



  @JsonKey(
    
    name: r'last_probed_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastProbedAt;



  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BrowserBackend &&
      other.id == id &&
      other.name == name &&
      other.kind == kind &&
      other.tier == tier &&
      other.runsOn == runsOn &&
      other.enabled == enabled &&
      other.endpointUrl == endpointUrl &&
      other.config == config &&
      other.credentialSource == credentialSource &&
      other.secretRef == secretRef &&
      other.hasSecret == hasSecret &&
      other.health == health &&
      other.lastProbedAt == lastProbedAt &&
      other.version == version &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        kind.hashCode +
        tier.hashCode +
        runsOn.hashCode +
        enabled.hashCode +
        endpointUrl.hashCode +
        config.hashCode +
        credentialSource.hashCode +
        secretRef.hashCode +
        hasSecret.hashCode +
        health.hashCode +
        lastProbedAt.hashCode +
        version.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode;

  factory BrowserBackend.fromJson(Map<String, dynamic> json) => _$BrowserBackendFromJson(json);

  Map<String, dynamic> toJson() => _$BrowserBackendToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

