//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_client_version_policy_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutClientVersionPolicyRequest {
  /// Returns a new [PutClientVersionPolicyRequest] instance.
  PutClientVersionPolicyRequest({

     this.minSupportedVersion,

     this.recommendedVersion,

     this.forceUpdate,

     this.updateUrl,

     this.releaseNotesUrl,

     this.message,
  });

  @JsonKey(
    
    name: r'min_supported_version',
    required: false,
    includeIfNull: false,
  )


  final String? minSupportedVersion;



  @JsonKey(
    
    name: r'recommended_version',
    required: false,
    includeIfNull: false,
  )


  final String? recommendedVersion;



  @JsonKey(
    
    name: r'force_update',
    required: false,
    includeIfNull: false,
  )


  final bool? forceUpdate;



  @JsonKey(
    
    name: r'update_url',
    required: false,
    includeIfNull: false,
  )


  final String? updateUrl;



  @JsonKey(
    
    name: r'release_notes_url',
    required: false,
    includeIfNull: false,
  )


  final String? releaseNotesUrl;



  @JsonKey(
    
    name: r'message',
    required: false,
    includeIfNull: false,
  )


  final String? message;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutClientVersionPolicyRequest &&
      other.minSupportedVersion == minSupportedVersion &&
      other.recommendedVersion == recommendedVersion &&
      other.forceUpdate == forceUpdate &&
      other.updateUrl == updateUrl &&
      other.releaseNotesUrl == releaseNotesUrl &&
      other.message == message;

    @override
    int get hashCode =>
        minSupportedVersion.hashCode +
        recommendedVersion.hashCode +
        forceUpdate.hashCode +
        updateUrl.hashCode +
        releaseNotesUrl.hashCode +
        message.hashCode;

  factory PutClientVersionPolicyRequest.fromJson(Map<String, dynamic> json) => _$PutClientVersionPolicyRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutClientVersionPolicyRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

