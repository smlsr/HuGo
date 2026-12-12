//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'kill_computer_process_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class KillComputerProcessRequest {
  /// Returns a new [KillComputerProcessRequest] instance.
  KillComputerProcessRequest({

     this.signal,

     this.reason,
  });

      /// POSIX signal to send (`TERM` by default).
  @JsonKey(
    
    name: r'signal',
    required: false,
    includeIfNull: false,
  )


  final KillComputerProcessRequestSignalEnum? signal;



      /// Optional reason recorded in the audit log.
  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is KillComputerProcessRequest &&
      other.signal == signal &&
      other.reason == reason;

    @override
    int get hashCode =>
        signal.hashCode +
        reason.hashCode;

  factory KillComputerProcessRequest.fromJson(Map<String, dynamic> json) => _$KillComputerProcessRequestFromJson(json);

  Map<String, dynamic> toJson() => _$KillComputerProcessRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// POSIX signal to send (`TERM` by default).
enum KillComputerProcessRequestSignalEnum {
@JsonValue(r'TERM')
TERM(r'TERM'),
@JsonValue(r'KILL')
KILL(r'KILL'),
@JsonValue(r'INT')
INT(r'INT'),
@JsonValue(r'HUP')
HUP(r'HUP');

const KillComputerProcessRequestSignalEnum(this.value);

final String value;

@override
String toString() => value;
}


