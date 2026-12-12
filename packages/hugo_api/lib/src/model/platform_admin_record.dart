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

     this.email,

     this.roleLabel,

     this.lastActiveAt,

     this.isLastActiveAdmin,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'email',
    required: false,
    includeIfNull: false,
  )


  final String? email;



  @JsonKey(
    
    name: r'role_label',
    required: false,
    includeIfNull: false,
  )


  final String? roleLabel;



  @JsonKey(
    
    name: r'last_active_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastActiveAt;



  @JsonKey(
    
    name: r'is_last_active_admin',
    required: false,
    includeIfNull: false,
  )


  final bool? isLastActiveAdmin;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformAdminRecord &&
      other.id == id &&
      other.email == email &&
      other.roleLabel == roleLabel &&
      other.lastActiveAt == lastActiveAt &&
      other.isLastActiveAdmin == isLastActiveAdmin;

    @override
    int get hashCode =>
        id.hashCode +
        email.hashCode +
        roleLabel.hashCode +
        lastActiveAt.hashCode +
        isLastActiveAdmin.hashCode;

  factory PlatformAdminRecord.fromJson(Map<String, dynamic> json) => _$PlatformAdminRecordFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformAdminRecordToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

