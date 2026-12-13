//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/reauth_status.dart';
import 'package:hugo_api/src/model/token_class.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'reauth_request_approve_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ReauthRequestApproveResponse {
  /// Returns a new [ReauthRequestApproveResponse] instance.
  ReauthRequestApproveResponse({

    required  this.id,

    required  this.status,

    required  this.tokenClass,

     this.approvedAt,

    required  this.expiresAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final ReauthStatus status;



  @JsonKey(
    
    name: r'token_class',
    required: true,
    includeIfNull: false,
  )


  final TokenClass tokenClass;



  @JsonKey(
    
    name: r'approved_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? approvedAt;



  @JsonKey(
    
    name: r'expires_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime expiresAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ReauthRequestApproveResponse &&
      other.id == id &&
      other.status == status &&
      other.tokenClass == tokenClass &&
      other.approvedAt == approvedAt &&
      other.expiresAt == expiresAt;

    @override
    int get hashCode =>
        id.hashCode +
        status.hashCode +
        tokenClass.hashCode +
        approvedAt.hashCode +
        expiresAt.hashCode;

  factory ReauthRequestApproveResponse.fromJson(Map<String, dynamic> json) => _$ReauthRequestApproveResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ReauthRequestApproveResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

