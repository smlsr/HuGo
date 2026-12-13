//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/kv_value_type.dart';
import 'package:hugo_api/src/model/kv_namespace.dart';
import 'package:hugo_api/src/model/kv_provenance.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'kv_entry.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class KVEntry {
  /// Returns a new [KVEntry] instance.
  KVEntry({

    required  this.namespace,

    required  this.key,

     this.botId,

     this.taskSlug,

    required  this.value,

    required  this.valueType,

    required  this.version,

     this.pinned,

     this.provenance,

     this.tainted,

     this.ttlSeconds,

     this.expiresAt,

     this.tags,

     this.sizeBytes,

     this.updatedByKind,

     this.updatedById,

     this.createdAt,

     this.updatedAt,
  });

  @JsonKey(
    
    name: r'namespace',
    required: true,
    includeIfNull: false,
  )


  final KVNamespace namespace;



  @JsonKey(
    
    name: r'key',
    required: true,
    includeIfNull: false,
  )


  final String key;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'task_slug',
    required: false,
    includeIfNull: false,
  )


  final String? taskSlug;



      /// Typed JSON value (max 64 KiB encoded).
  @JsonKey(
    
    name: r'value',
    required: true,
    includeIfNull: true,
  )


  final Object? value;



  @JsonKey(
    
    name: r'value_type',
    required: true,
    includeIfNull: false,
  )


  final KVValueType valueType;



  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



      /// Rendered into the `ctx.kv.pinned` slot.
  @JsonKey(
    
    name: r'pinned',
    required: false,
    includeIfNull: false,
  )


  final bool? pinned;



  @JsonKey(
    
    name: r'provenance',
    required: false,
    includeIfNull: false,
  )


  final KVProvenance? provenance;



      /// Written by a tainted run; never rendered pinned until a person confirms it.
  @JsonKey(
    
    name: r'tainted',
    required: false,
    includeIfNull: false,
  )


  final bool? tainted;



  @JsonKey(
    
    name: r'ttl_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? ttlSeconds;



  @JsonKey(
    
    name: r'expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? expiresAt;



  @JsonKey(
    
    name: r'tags',
    required: false,
    includeIfNull: false,
  )


  final List<String>? tags;



  @JsonKey(
    
    name: r'size_bytes',
    required: false,
    includeIfNull: false,
  )


  final int? sizeBytes;



      /// Actor kind.
  @JsonKey(
    
    name: r'updated_by_kind',
    required: false,
    includeIfNull: false,
  )


  final KVEntryUpdatedByKindEnum? updatedByKind;



  @JsonKey(
    
    name: r'updated_by_id',
    required: false,
    includeIfNull: false,
  )


  final String? updatedById;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is KVEntry &&
      other.namespace == namespace &&
      other.key == key &&
      other.botId == botId &&
      other.taskSlug == taskSlug &&
      other.value == value &&
      other.valueType == valueType &&
      other.version == version &&
      other.pinned == pinned &&
      other.provenance == provenance &&
      other.tainted == tainted &&
      other.ttlSeconds == ttlSeconds &&
      other.expiresAt == expiresAt &&
      other.tags == tags &&
      other.sizeBytes == sizeBytes &&
      other.updatedByKind == updatedByKind &&
      other.updatedById == updatedById &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        namespace.hashCode +
        key.hashCode +
        botId.hashCode +
        taskSlug.hashCode +
        (value == null ? 0 : value.hashCode) +
        valueType.hashCode +
        version.hashCode +
        pinned.hashCode +
        provenance.hashCode +
        tainted.hashCode +
        ttlSeconds.hashCode +
        expiresAt.hashCode +
        tags.hashCode +
        sizeBytes.hashCode +
        updatedByKind.hashCode +
        updatedById.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode;

  factory KVEntry.fromJson(Map<String, dynamic> json) => _$KVEntryFromJson(json);

  Map<String, dynamic> toJson() => _$KVEntryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Actor kind.
enum KVEntryUpdatedByKindEnum {
@JsonValue(r'user')
user(r'user'),
@JsonValue(r'bot')
bot(r'bot'),
@JsonValue(r'system')
system(r'system');

const KVEntryUpdatedByKindEnum(this.value);

final String value;

@override
String toString() => value;
}


