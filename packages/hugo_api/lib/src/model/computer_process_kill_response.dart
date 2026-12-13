//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'computer_process_kill_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ComputerProcessKillResponse {
  /// Returns a new [ComputerProcessKillResponse] instance.
  ComputerProcessKillResponse({

    required  this.computerId,

    required  this.pid,

    required  this.signal,

    required  this.killed,

     this.auditEventId,
  });

      /// Target companion computer identifier.
  @JsonKey(
    
    name: r'computer_id',
    required: true,
    includeIfNull: false,
  )


  final String computerId;



      /// Signaled OS process identifier.
  @JsonKey(
    
    name: r'pid',
    required: true,
    includeIfNull: false,
  )


  final int pid;



      /// Delivered POSIX signal name (e.g. `TERM`, `KILL`).
  @JsonKey(
    
    name: r'signal',
    required: true,
    includeIfNull: false,
  )


  final String signal;



      /// True when the signal was delivered to the target process.
  @JsonKey(
    
    name: r'killed',
    required: true,
    includeIfNull: false,
  )


  final bool killed;



      /// Identifier of the hash-chained audit event recorded for this process kill.
  @JsonKey(
    
    name: r'audit_event_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditEventId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ComputerProcessKillResponse &&
      other.computerId == computerId &&
      other.pid == pid &&
      other.signal == signal &&
      other.killed == killed &&
      other.auditEventId == auditEventId;

    @override
    int get hashCode =>
        computerId.hashCode +
        pid.hashCode +
        signal.hashCode +
        killed.hashCode +
        auditEventId.hashCode;

  factory ComputerProcessKillResponse.fromJson(Map<String, dynamic> json) => _$ComputerProcessKillResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ComputerProcessKillResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

