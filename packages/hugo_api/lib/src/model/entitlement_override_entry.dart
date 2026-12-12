//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'entitlement_override_entry.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class EntitlementOverrideEntry {
  /// Returns a new [EntitlementOverrideEntry] instance.
  EntitlementOverrideEntry({

    required  this.key,

    required  this.value,

    required  this.setBy,

    required  this.reason,

    required  this.setAt,
  });

      /// Canonical entitlement override key (e.g. `max_companions`, `allowed_sizes`, `member_allocations`, or `member_allocation:<user_id>`).
  @JsonKey(
    
    name: r'key',
    required: true,
    includeIfNull: false,
  )


  final String key;



      /// JSON value stored for this override key.
  @JsonKey(
    
    name: r'value',
    required: true,
    includeIfNull: true,
  )


  final Object? value;



      /// Operator principal identifier that recorded the override.
  @JsonKey(
    
    name: r'set_by',
    required: true,
    includeIfNull: false,
  )


  final String setBy;



      /// Required audit reason recorded when setting the override.
  @JsonKey(
    
    name: r'reason',
    required: true,
    includeIfNull: false,
  )


  final String reason;



      /// UTC RFC 3339 timestamp when the override was written.
  @JsonKey(
    
    name: r'set_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime setAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is EntitlementOverrideEntry &&
      other.key == key &&
      other.value == value &&
      other.setBy == setBy &&
      other.reason == reason &&
      other.setAt == setAt;

    @override
    int get hashCode =>
        key.hashCode +
        (value == null ? 0 : value.hashCode) +
        setBy.hashCode +
        reason.hashCode +
        setAt.hashCode;

  factory EntitlementOverrideEntry.fromJson(Map<String, dynamic> json) => _$EntitlementOverrideEntryFromJson(json);

  Map<String, dynamic> toJson() => _$EntitlementOverrideEntryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

