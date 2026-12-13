//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_admin_record.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformAdminRecord {
  /// Returns a new [PlatformAdminRecord] instance.
  PlatformAdminRecord({

     this.id,

     this.userId,

     this.email,

     this.canonicalRole,

     this.roleLabel,

     this.status,

     this.aliasOf,

     this.note,

     this.lastActiveAt,

     this.isLastActiveAdmin,

     this.createdAt,

     this.updatedAt,

     this.revokedAt,

     this.auditId,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



      /// Canonical `users.id` bound to the platform `operator` grant.
  @JsonKey(
    
    name: r'user_id',
    required: false,
    includeIfNull: false,
  )


  final String? userId;



  @JsonKey(
    
    name: r'email',
    required: false,
    includeIfNull: false,
  )


  final String? email;



      /// Canonical Casbin role name (`operator`).
  @JsonKey(
    
    name: r'canonical_role',
    required: false,
    includeIfNull: false,
  )


  final String? canonicalRole;



      /// User-facing product label (`Platform Admin` when active, `revoked` when removed).
  @JsonKey(
    
    name: r'role_label',
    required: false,
    includeIfNull: false,
  )


  final String? roleLabel;



      /// Lifecycle status (`active` or `revoked`).
  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final String? status;



      /// Optional compatibility persona email this record aliases (e.g. `operator@hugo.test`).
  @JsonKey(
    
    name: r'alias_of',
    required: false,
    includeIfNull: false,
  )


  final String? aliasOf;



  @JsonKey(
    
    name: r'note',
    required: false,
    includeIfNull: false,
  )


  final String? note;



  @JsonKey(
    
    name: r'last_active_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastActiveAt;



      /// True when this record is the sole active Platform Admin protected against removal.
  @JsonKey(
    
    name: r'is_last_active_admin',
    required: false,
    includeIfNull: false,
  )


  final bool? isLastActiveAdmin;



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



  @JsonKey(
    
    name: r'revoked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? revokedAt;



      /// Immutable platform admin audit row identifier for the latest mutation.
  @JsonKey(
    
    name: r'audit_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformAdminRecord &&
      other.id == id &&
      other.userId == userId &&
      other.email == email &&
      other.canonicalRole == canonicalRole &&
      other.roleLabel == roleLabel &&
      other.status == status &&
      other.aliasOf == aliasOf &&
      other.note == note &&
      other.lastActiveAt == lastActiveAt &&
      other.isLastActiveAdmin == isLastActiveAdmin &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt &&
      other.revokedAt == revokedAt &&
      other.auditId == auditId;

    @override
    int get hashCode =>
        id.hashCode +
        userId.hashCode +
        email.hashCode +
        canonicalRole.hashCode +
        roleLabel.hashCode +
        status.hashCode +
        aliasOf.hashCode +
        note.hashCode +
        lastActiveAt.hashCode +
        isLastActiveAdmin.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode +
        revokedAt.hashCode +
        auditId.hashCode;

  factory PlatformAdminRecord.fromJson(Map<String, dynamic> json) => _$PlatformAdminRecordFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformAdminRecordToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

