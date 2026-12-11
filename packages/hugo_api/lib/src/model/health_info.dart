//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'health_info.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class HealthInfo {
  /// Returns a new [HealthInfo] instance.
  HealthInfo({

    required  this.status,

    required  this.service,

    required  this.version,

    required  this.baseVersion,

    required  this.build,

    required  this.hash,

    required  this.shortHash,

    required  this.commit,

    required  this.buildDate,

    required  this.runtime,

    required  this.os,

    required  this.hostname,

    required  this.startedAt,

    required  this.uptimeSec,
  });

  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final String status;



  @JsonKey(
    
    name: r'service',
    required: true,
    includeIfNull: false,
  )


  final String service;



  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final String version;



  @JsonKey(
    
    name: r'baseVersion',
    required: true,
    includeIfNull: false,
  )


  final String baseVersion;



  @JsonKey(
    
    name: r'build',
    required: true,
    includeIfNull: false,
  )


  final String build;



  @JsonKey(
    
    name: r'hash',
    required: true,
    includeIfNull: false,
  )


  final String hash;



  @JsonKey(
    
    name: r'shortHash',
    required: true,
    includeIfNull: false,
  )


  final String shortHash;



  @JsonKey(
    
    name: r'commit',
    required: true,
    includeIfNull: false,
  )


  final String commit;



  @JsonKey(
    
    name: r'buildDate',
    required: true,
    includeIfNull: false,
  )


  final String buildDate;



  @JsonKey(
    
    name: r'runtime',
    required: true,
    includeIfNull: false,
  )


  final String runtime;



  @JsonKey(
    
    name: r'os',
    required: true,
    includeIfNull: false,
  )


  final String os;



  @JsonKey(
    
    name: r'hostname',
    required: true,
    includeIfNull: false,
  )


  final String hostname;



  @JsonKey(
    
    name: r'startedAt',
    required: true,
    includeIfNull: false,
  )


  final String startedAt;



  @JsonKey(
    
    name: r'uptimeSec',
    required: true,
    includeIfNull: false,
  )


  final String uptimeSec;





    @override
    bool operator ==(Object other) => identical(this, other) || other is HealthInfo &&
      other.status == status &&
      other.service == service &&
      other.version == version &&
      other.baseVersion == baseVersion &&
      other.build == build &&
      other.hash == hash &&
      other.shortHash == shortHash &&
      other.commit == commit &&
      other.buildDate == buildDate &&
      other.runtime == runtime &&
      other.os == os &&
      other.hostname == hostname &&
      other.startedAt == startedAt &&
      other.uptimeSec == uptimeSec;

    @override
    int get hashCode =>
        status.hashCode +
        service.hashCode +
        version.hashCode +
        baseVersion.hashCode +
        build.hashCode +
        hash.hashCode +
        shortHash.hashCode +
        commit.hashCode +
        buildDate.hashCode +
        runtime.hashCode +
        os.hashCode +
        hostname.hashCode +
        startedAt.hashCode +
        uptimeSec.hashCode;

  factory HealthInfo.fromJson(Map<String, dynamic> json) => _$HealthInfoFromJson(json);

  Map<String, dynamic> toJson() => _$HealthInfoToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

