//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/fleet_service_row.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'fleet_report.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class FleetReport {
  /// Returns a new [FleetReport] instance.
  FleetReport({

    required  this.status,

    required  this.service,

    required  this.mode,

    required  this.checkedAt,

    required  this.version,

     this.baseVersion,

     this.build,

     this.hash,

     this.shortHash,

     this.buildDate,

     this.go,

     this.startedAt,

     this.uptimeSec,

     this.schemaVersion,

     this.skillsBundleVersion,

    required  this.allUp,

    required  this.allVersionMatch,

    required  this.totalServices,

    required  this.upServices,

    required  this.matchedServices,

    required  this.services,

    required  this.runnerd,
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
    
    name: r'mode',
    required: true,
    includeIfNull: false,
  )


  final String mode;



  @JsonKey(
    
    name: r'checkedAt',
    required: true,
    includeIfNull: false,
  )


  final String checkedAt;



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
    
    name: r'schemaVersion',
    required: false,
    includeIfNull: false,
  )


  final String? schemaVersion;



  @JsonKey(
    
    name: r'skillsBundleVersion',
    required: false,
    includeIfNull: false,
  )


  final String? skillsBundleVersion;



  @JsonKey(
    
    name: r'allUp',
    required: true,
    includeIfNull: false,
  )


  final bool allUp;



  @JsonKey(
    
    name: r'allVersionMatch',
    required: true,
    includeIfNull: false,
  )


  final bool allVersionMatch;



  @JsonKey(
    
    name: r'totalServices',
    required: true,
    includeIfNull: false,
  )


  final int totalServices;



  @JsonKey(
    
    name: r'upServices',
    required: true,
    includeIfNull: false,
  )


  final int upServices;



  @JsonKey(
    
    name: r'matchedServices',
    required: true,
    includeIfNull: false,
  )


  final int matchedServices;



  @JsonKey(
    
    name: r'services',
    required: true,
    includeIfNull: false,
  )


  final List<FleetServiceRow> services;



  @JsonKey(
    
    name: r'runnerd',
    required: true,
    includeIfNull: false,
  )


  final List<FleetServiceRow> runnerd;





    @override
    bool operator ==(Object other) => identical(this, other) || other is FleetReport &&
      other.status == status &&
      other.service == service &&
      other.mode == mode &&
      other.checkedAt == checkedAt &&
      other.version == version &&
      other.baseVersion == baseVersion &&
      other.build == build &&
      other.hash == hash &&
      other.shortHash == shortHash &&
      other.buildDate == buildDate &&
      other.go == go &&
      other.startedAt == startedAt &&
      other.uptimeSec == uptimeSec &&
      other.schemaVersion == schemaVersion &&
      other.skillsBundleVersion == skillsBundleVersion &&
      other.allUp == allUp &&
      other.allVersionMatch == allVersionMatch &&
      other.totalServices == totalServices &&
      other.upServices == upServices &&
      other.matchedServices == matchedServices &&
      other.services == services &&
      other.runnerd == runnerd;

    @override
    int get hashCode =>
        status.hashCode +
        service.hashCode +
        mode.hashCode +
        checkedAt.hashCode +
        version.hashCode +
        baseVersion.hashCode +
        build.hashCode +
        hash.hashCode +
        shortHash.hashCode +
        buildDate.hashCode +
        go.hashCode +
        startedAt.hashCode +
        uptimeSec.hashCode +
        schemaVersion.hashCode +
        skillsBundleVersion.hashCode +
        allUp.hashCode +
        allVersionMatch.hashCode +
        totalServices.hashCode +
        upServices.hashCode +
        matchedServices.hashCode +
        services.hashCode +
        runnerd.hashCode;

  factory FleetReport.fromJson(Map<String, dynamic> json) => _$FleetReportFromJson(json);

  Map<String, dynamic> toJson() => _$FleetReportToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

