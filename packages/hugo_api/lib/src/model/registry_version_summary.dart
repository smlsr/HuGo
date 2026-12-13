//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'registry_version_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RegistryVersionSummary {
  /// Returns a new [RegistryVersionSummary] instance.
  RegistryVersionSummary({

    required  this.version,

    required  this.digest,

     this.signature,

    required  this.blobSha,

     this.permissions,

    required  this.priceMicros,

    required  this.revoked,

     this.revokedAt,

    required  this.publishedAt,

     this.downloadUrl,

     this.downloadExpiresAt,
  });

      /// SemVer 2.0.0 release version string.
  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final String version;



      /// Canonical `sha256:<hex>` bundle digest computed over sorted bundle files.
  @JsonKey(
    
    name: r'digest',
    required: true,
    includeIfNull: false,
  )


  final String digest;



      /// Standard base64-encoded 64-byte Ed25519 signature over the canonical digest.
  @JsonKey(
    
    name: r'signature',
    required: false,
    includeIfNull: false,
  )


  final String? signature;



      /// Lowercase 64-character hex SHA-256 of the packed `.hugoplugin` tar.zst archive in object storage.
  @JsonKey(
    
    name: r'blob_sha',
    required: true,
    includeIfNull: false,
  )


  final String blobSha;



  @JsonKey(
    
    name: r'permissions',
    required: false,
    includeIfNull: false,
  )


  final Object? permissions;



      /// Optional monetization price in micro-USD (`0` for free plugins).
  @JsonKey(
    
    name: r'price_micros',
    required: true,
    includeIfNull: false,
  )


  final int priceMicros;



      /// True when this version digest has been revoked.
  @JsonKey(
    
    name: r'revoked',
    required: true,
    includeIfNull: false,
  )


  final bool revoked;



      /// UTC timestamp when this version was revoked.
  @JsonKey(
    
    name: r'revoked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? revokedAt;



      /// UTC timestamp when this version was published.
  @JsonKey(
    
    name: r'published_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime publishedAt;



      /// Optional short-lived pre-signed GET URL for downloading a non-revoked bundle archive.
  @JsonKey(
    
    name: r'download_url',
    required: false,
    includeIfNull: false,
  )


  final String? downloadUrl;



      /// UTC expiry timestamp of `download_url`.
  @JsonKey(
    
    name: r'download_expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? downloadExpiresAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RegistryVersionSummary &&
      other.version == version &&
      other.digest == digest &&
      other.signature == signature &&
      other.blobSha == blobSha &&
      other.permissions == permissions &&
      other.priceMicros == priceMicros &&
      other.revoked == revoked &&
      other.revokedAt == revokedAt &&
      other.publishedAt == publishedAt &&
      other.downloadUrl == downloadUrl &&
      other.downloadExpiresAt == downloadExpiresAt;

    @override
    int get hashCode =>
        version.hashCode +
        digest.hashCode +
        signature.hashCode +
        blobSha.hashCode +
        (permissions == null ? 0 : permissions.hashCode) +
        priceMicros.hashCode +
        revoked.hashCode +
        revokedAt.hashCode +
        publishedAt.hashCode +
        downloadUrl.hashCode +
        downloadExpiresAt.hashCode;

  factory RegistryVersionSummary.fromJson(Map<String, dynamic> json) => _$RegistryVersionSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$RegistryVersionSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

