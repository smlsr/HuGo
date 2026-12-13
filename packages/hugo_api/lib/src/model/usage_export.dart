//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/run_usage_item.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'usage_export.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UsageExport {
  /// Returns a new [UsageExport] instance.
  UsageExport({

    required  this.exportedAt,

    required  this.format,

    required  this.count,

    required  this.items,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'exported_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime exportedAt;



  @JsonKey(
    
    name: r'format',
    required: true,
    includeIfNull: false,
  )


  final UsageExportFormatEnum format;



          // minimum: 0
  @JsonKey(
    
    name: r'count',
    required: true,
    includeIfNull: false,
  )


  final int count;



  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<RunUsageItem> items;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UsageExport &&
      other.exportedAt == exportedAt &&
      other.format == format &&
      other.count == count &&
      other.items == items &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        exportedAt.hashCode +
        format.hashCode +
        count.hashCode +
        items.hashCode +
        nextCursor.hashCode;

  factory UsageExport.fromJson(Map<String, dynamic> json) => _$UsageExportFromJson(json);

  Map<String, dynamic> toJson() => _$UsageExportToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum UsageExportFormatEnum {
@JsonValue(r'json')
json(r'json'),
@JsonValue(r'csv')
csv(r'csv');

const UsageExportFormatEnum(this.value);

final String value;

@override
String toString() => value;
}


