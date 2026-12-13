//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_secret_metadata.dart';
import 'package:hugo_api/src/model/platform_secret_external_status.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_secret_list_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformSecretListResponse {
  /// Returns a new [PlatformSecretListResponse] instance.
  PlatformSecretListResponse({

     this.items,

     this.externalStatuses,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: false,
    includeIfNull: false,
  )


  final List<PlatformSecretMetadata>? items;



      /// Metadata-only external presence status (`gsm:` / `env:`) for known HuGo platform secrets (`CR-023`). Never contains plaintext secret values.
  @JsonKey(
    
    name: r'external_statuses',
    required: false,
    includeIfNull: false,
  )


  final List<PlatformSecretExternalStatus>? externalStatuses;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformSecretListResponse &&
      other.items == items &&
      other.externalStatuses == externalStatuses &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        externalStatuses.hashCode +
        nextCursor.hashCode;

  factory PlatformSecretListResponse.fromJson(Map<String, dynamic> json) => _$PlatformSecretListResponseFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformSecretListResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

