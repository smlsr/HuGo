//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/permission_pair.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'my_permissions.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class MyPermissions {
  /// Returns a new [MyPermissions] instance.
  MyPermissions({

    required  this.sub,

    required  this.accountId,

    required  this.domain,

    required  this.permissions,
  });

      /// Casbin subject (`user:<user_id>`).
  @JsonKey(
    
    name: r'sub',
    required: true,
    includeIfNull: false,
  )


  final String sub;



      /// Canonical active tenant account ULID.
  @JsonKey(
    
    name: r'account_id',
    required: true,
    includeIfNull: false,
  )


  final String accountId;



      /// Casbin tenant domain (`acct:<account_id>` or `*`).
  @JsonKey(
    
    name: r'domain',
    required: true,
    includeIfNull: false,
  )


  final String domain;



      /// Sorted list of Casbin-allowed `(obj, act)` pairs evaluated by the shared enforcer.
  @JsonKey(
    
    name: r'permissions',
    required: true,
    includeIfNull: false,
  )


  final List<PermissionPair> permissions;





    @override
    bool operator ==(Object other) => identical(this, other) || other is MyPermissions &&
      other.sub == sub &&
      other.accountId == accountId &&
      other.domain == domain &&
      other.permissions == permissions;

    @override
    int get hashCode =>
        sub.hashCode +
        accountId.hashCode +
        domain.hashCode +
        permissions.hashCode;

  factory MyPermissions.fromJson(Map<String, dynamic> json) => _$MyPermissionsFromJson(json);

  Map<String, dynamic> toJson() => _$MyPermissionsToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

