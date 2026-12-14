//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_audit_event.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_audit_event_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformAuditEventList {
  /// Returns a new [PlatformAuditEventList] instance.
  PlatformAuditEventList({

    required  this.items,

     this.nextCursor,

     this.chainValid,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<PlatformAuditEvent> items;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;



  @JsonKey(
    
    name: r'chain_valid',
    required: false,
    includeIfNull: false,
  )


  final bool? chainValid;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformAuditEventList &&
      other.items == items &&
      other.nextCursor == nextCursor &&
      other.chainValid == chainValid;

    @override
    int get hashCode =>
        items.hashCode +
        nextCursor.hashCode +
        chainValid.hashCode;

  factory PlatformAuditEventList.fromJson(Map<String, dynamic> json) => _$PlatformAuditEventListFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformAuditEventListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

