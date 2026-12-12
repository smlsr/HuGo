//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'computer_file_write_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ComputerFileWriteResponse {
  /// Returns a new [ComputerFileWriteResponse] instance.
  ComputerFileWriteResponse({

    required  this.computerId,

    required  this.path,

    required  this.bytesWritten,

     this.mode,

     this.auditEventId,
  });

      /// Target companion computer identifier.
  @JsonKey(
    
    name: r'computer_id',
    required: true,
    includeIfNull: false,
  )


  final String computerId;



      /// Normalized written path relative to `/home/hugo`.
  @JsonKey(
    
    name: r'path',
    required: true,
    includeIfNull: false,
  )


  final String path;



      /// Number of raw bytes persisted to disk.
  @JsonKey(
    
    name: r'bytes_written',
    required: true,
    includeIfNull: false,
  )


  final int bytesWritten;



      /// Resulting POSIX permission mode in octal.
  @JsonKey(
    
    name: r'mode',
    required: false,
    includeIfNull: false,
  )


  final String? mode;



      /// Identifier of the hash-chained audit event recorded for this file write.
  @JsonKey(
    
    name: r'audit_event_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditEventId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ComputerFileWriteResponse &&
      other.computerId == computerId &&
      other.path == path &&
      other.bytesWritten == bytesWritten &&
      other.mode == mode &&
      other.auditEventId == auditEventId;

    @override
    int get hashCode =>
        computerId.hashCode +
        path.hashCode +
        bytesWritten.hashCode +
        mode.hashCode +
        auditEventId.hashCode;

  factory ComputerFileWriteResponse.fromJson(Map<String, dynamic> json) => _$ComputerFileWriteResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ComputerFileWriteResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

