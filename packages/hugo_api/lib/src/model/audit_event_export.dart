//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/audit_event.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'audit_event_export.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AuditEventExport {
  /// Returns a new [AuditEventExport] instance.
  AuditEventExport({

    required  this.items,

    required  this.count,

    required  this.exportedAt,

    required  this.chainValid,

     this.nextCursor,
  });

      /// Ordered list of tenant-scoped audit events matching the export filters.
  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<AuditEvent> items;



      /// Number of audit events included in `items`.
          // minimum: 0
  @JsonKey(
    
    name: r'count',
    required: true,
    includeIfNull: false,
  )


  final int count;



      /// UTC timestamp when the export was generated.
  @JsonKey(
    
    name: r'exported_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime exportedAt;



      /// Whether the tenant's hash-chained audit trail verified cleanly at export time.
  @JsonKey(
    
    name: r'chain_valid',
    required: true,
    includeIfNull: false,
  )


  final bool chainValid;



      /// Opaque pagination cursor for the next page when more events match.
  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AuditEventExport &&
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

  factory AuditEventExport.fromJson(Map<String, dynamic> json) => _$AuditEventExportFromJson(json);

  Map<String, dynamic> toJson() => _$AuditEventExportToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

