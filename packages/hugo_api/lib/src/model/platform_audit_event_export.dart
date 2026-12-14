//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_audit_event.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_audit_event_export.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformAuditEventExport {
  /// Returns a new [PlatformAuditEventExport] instance.
  PlatformAuditEventExport({

    required  this.items,

    required  this.count,

    required  this.exportedAt,

    required  this.chainValid,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<PlatformAuditEvent> items;



          // minimum: 0
  @JsonKey(
    
    name: r'count',
    required: true,
    includeIfNull: false,
  )


  final int count;



  @JsonKey(
    
    name: r'exported_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime exportedAt;



  @JsonKey(
    
    name: r'chain_valid',
    required: true,
    includeIfNull: false,
  )


  final bool chainValid;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformAuditEventExport &&
      other.items == items &&
      other.count == count &&
      other.exportedAt == exportedAt &&
      other.chainValid == chainValid &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        count.hashCode +
        exportedAt.hashCode +
        chainValid.hashCode +
        nextCursor.hashCode;

  factory PlatformAuditEventExport.fromJson(Map<String, dynamic> json) => _$PlatformAuditEventExportFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformAuditEventExportToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

