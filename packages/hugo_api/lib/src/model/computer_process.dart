//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'computer_process.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ComputerProcess {
  /// Returns a new [ComputerProcess] instance.
  ComputerProcess({

    required  this.pid,

     this.ppid,

    required  this.user,

     this.state,

     this.cpuPercent,

     this.rssBytes,

    required  this.command,

     this.startedAt,
  });

      /// OS process identifier inside the companion container.
  @JsonKey(
    
    name: r'pid',
    required: true,
    includeIfNull: false,
  )


  final int pid;



      /// Parent OS process identifier.
  @JsonKey(
    
    name: r'ppid',
    required: false,
    includeIfNull: false,
  )


  final int? ppid;



      /// OS username running the process (e.g. `hugo`).
  @JsonKey(
    
    name: r'user',
    required: true,
    includeIfNull: false,
  )


  final String user;



      /// Short process state code (e.g. `R`, `S`, `Z`).
  @JsonKey(
    
    name: r'state',
    required: false,
    includeIfNull: false,
  )


  final String? state;



      /// Instantaneous CPU utilization percentage.
  @JsonKey(
    
    name: r'cpu_percent',
    required: false,
    includeIfNull: false,
  )


  final double? cpuPercent;



      /// Resident set size in bytes.
  @JsonKey(
    
    name: r'rss_bytes',
    required: false,
    includeIfNull: false,
  )


  final int? rssBytes;



      /// Process command line with secret values scrubbed.
  @JsonKey(
    
    name: r'command',
    required: true,
    includeIfNull: false,
  )


  final String command;



      /// Process start timestamp when available.
  @JsonKey(
    
    name: r'started_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? startedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ComputerProcess &&
      other.pid == pid &&
      other.ppid == ppid &&
      other.user == user &&
      other.state == state &&
      other.cpuPercent == cpuPercent &&
      other.rssBytes == rssBytes &&
      other.command == command &&
      other.startedAt == startedAt;

    @override
    int get hashCode =>
        pid.hashCode +
        ppid.hashCode +
        user.hashCode +
        state.hashCode +
        cpuPercent.hashCode +
        rssBytes.hashCode +
        command.hashCode +
        startedAt.hashCode;

  factory ComputerProcess.fromJson(Map<String, dynamic> json) => _$ComputerProcessFromJson(json);

  Map<String, dynamic> toJson() => _$ComputerProcessToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

