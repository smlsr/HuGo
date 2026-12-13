//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_secret_external_status.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformSecretExternalStatus {
  /// Returns a new [PlatformSecretExternalStatus] instance.
  PlatformSecretExternalStatus({

    required  this.key,

    required  this.configured,

    required  this.source_,

     this.secretRef,
  });

      /// Canonical known secret key name (e.g. `HUGO_GOOGLE_OIDC_CLIENT_SECRET`, `GEMINI_API_KEY`).
  @JsonKey(
    
    name: r'key',
    required: true,
    includeIfNull: false,
  )


  final String key;



      /// True when a non-empty, non-placeholder external value is present in Secret Manager or process environment.
  @JsonKey(
    
    name: r'configured',
    required: true,
    includeIfNull: false,
  )


  final bool configured;



      /// External backing source (`gsm`, `env`, or `none`).
  @JsonKey(
    
    name: r'source',
    required: true,
    includeIfNull: false,
  )


  final PlatformSecretExternalStatusSource_Enum source_;



      /// Non-sensitive reference identifier (`gsm:<secret-id>` or `env:<KEY>`) when externally configured (never plaintext).
  @JsonKey(
    
    name: r'secret_ref',
    required: false,
    includeIfNull: false,
  )


  final String? secretRef;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformSecretExternalStatus &&
      other.key == key &&
      other.configured == configured &&
      other.source_ == source_ &&
      other.secretRef == secretRef;

    @override
    int get hashCode =>
        key.hashCode +
        configured.hashCode +
        source_.hashCode +
        secretRef.hashCode;

  factory PlatformSecretExternalStatus.fromJson(Map<String, dynamic> json) => _$PlatformSecretExternalStatusFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformSecretExternalStatusToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// External backing source (`gsm`, `env`, or `none`).
enum PlatformSecretExternalStatusSource_Enum {
@JsonValue(r'gsm')
gsm(r'gsm'),
@JsonValue(r'env')
env(r'env'),
@JsonValue(r'none')
none(r'none');

const PlatformSecretExternalStatusSource_Enum(this.value);

final String value;

@override
String toString() => value;
}


