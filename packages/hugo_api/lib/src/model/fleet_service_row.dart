//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'fleet_service_row.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class FleetServiceRow {
  /// Returns a new [FleetServiceRow] instance.
  FleetServiceRow({

    required  this.service,

    required  this.program,

    required  this.module,

    required  this.kind,

    required  this.status,

    required  this.version,

     this.baseVersion,

     this.build,

     this.hash,

     this.shortHash,

     this.buildDate,

     this.go,

     this.startedAt,

     this.uptimeSec,

     this.message,

     this.latencyMs,

    required  this.versionMatch,
  });

  @JsonKey(
    
    name: r'service',
    required: true,
    includeIfNull: false,
  )


  final String service;



  @JsonKey(
    
    name: r'program',
    required: true,
    includeIfNull: false,
  )


  final String program;



  @JsonKey(
    
    name: r'module',
    required: true,
    includeIfNull: false,
  )


  final String module;



  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final String kind;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final String status;



  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final String version;



  @JsonKey(
    
    name: r'baseVersion',
    required: false,
    includeIfNull: false,
  )


  final String? baseVersion;



  @JsonKey(
    
    name: r'build',
    required: false,
    includeIfNull: false,
  )


  final String? build;



  @JsonKey(
    
    name: r'hash',
    required: false,
    includeIfNull: false,
  )


  final String? hash;



  @JsonKey(
    
    name: r'shortHash',
    required: false,
    includeIfNull: false,
  )


  final String? shortHash;



  @JsonKey(
    
    name: r'buildDate',
    required: false,
    includeIfNull: false,
  )


  final String? buildDate;



  @JsonKey(
    
    name: r'go',
    required: false,
    includeIfNull: false,
  )


  final String? go;



  @JsonKey(
    
    name: r'startedAt',
    required: false,
    includeIfNull: false,
  )


  final String? startedAt;



  @JsonKey(
    
    name: r'uptimeSec',
    required: false,
    includeIfNull: false,
  )


  final String? uptimeSec;



  @JsonKey(
    
    name: r'message',
    required: false,
    includeIfNull: false,
  )


  final String? message;



  @JsonKey(
    
    name: r'latencyMs',
    required: false,
    includeIfNull: false,
  )


  final int? latencyMs;



  @JsonKey(
    
    name: r'versionMatch',
    required: true,
    includeIfNull: false,
  )


  final bool versionMatch;





    @override
    bool operator ==(Object other) => identical(this, other) || other is FleetServiceRow &&
      other.service == service &&
      other.program == program &&
      other.module == module &&
      other.kind == kind &&
      other.status == status &&
      other.version == version &&
      other.baseVersion == baseVersion &&
      other.build == build &&
      other.hash == hash &&
      other.shortHash == shortHash &&
      other.buildDate == buildDate &&
      other.go == go &&
      other.startedAt == startedAt &&
      other.uptimeSec == uptimeSec &&
      other.message == message &&
      other.latencyMs == latencyMs &&
      other.versionMatch == versionMatch;

    @override
    int get hashCode =>
        service.hashCode +
        program.hashCode +
        module.hashCode +
        kind.hashCode +
        status.hashCode +
        version.hashCode +
        baseVersion.hashCode +
        build.hashCode +
        hash.hashCode +
        shortHash.hashCode +
        buildDate.hashCode +
        go.hashCode +
        startedAt.hashCode +
        uptimeSec.hashCode +
        message.hashCode +
        latencyMs.hashCode +
        versionMatch.hashCode;

  factory FleetServiceRow.fromJson(Map<String, dynamic> json) => _$FleetServiceRowFromJson(json);

  Map<String, dynamic> toJson() => _$FleetServiceRowToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

