//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/publisher_key_info.dart';
import 'package:hugo_api/src/model/registry_version_summary.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'registry_plugin.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RegistryPlugin {
  /// Returns a new [RegistryPlugin] instance.
  RegistryPlugin({

     this.name,

     this.publisherId,

     this.description,

     this.keywords,

     this.listing,

     this.namespace,

     this.verified,

     this.verifiedDomain,

     this.verificationDomain,

     this.verificationTxtHost,

     this.verificationTxtValue,

     this.createdAt,

     this.latestVersion,

     this.version,

     this.digest,

     this.signature,

     this.blobSha,

     this.permissions,

     this.priceMicros,

     this.publishedAt,

     this.revoked,

     this.revokedAt,

     this.reason,

     this.keyId,

     this.key,

     this.keys,

     this.versions,

     this.downloadUrl,

     this.downloadExpiresAt,
  });

      /// Canonical registry plugin name (`<namespace>/<plugin>`).
  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



      /// Owning publisher ULID.
  @JsonKey(
    
    name: r'publisher_id',
    required: false,
    includeIfNull: false,
  )


  final String? publisherId;



      /// Short human-readable plugin description.
  @JsonKey(
    
    name: r'description',
    required: false,
    includeIfNull: false,
  )


  final String? description;



  @JsonKey(
    
    name: r'keywords',
    required: false,
    includeIfNull: false,
  )


  final Object? keywords;



      /// Listing visibility and review tier (`first_party`, `featured`, `community`, or `private`).
  @JsonKey(
    
    name: r'listing',
    required: false,
    includeIfNull: false,
  )


  final String? listing;



      /// Unique lowercase publisher namespace (`acme`, `hugo`, etc.).
  @JsonKey(
    
    name: r'namespace',
    required: false,
    includeIfNull: false,
  )


  final String? namespace;



      /// True when the publisher has verified domain ownership via DNS TXT (`_hugo-publisher.<domain>`).
  @JsonKey(
    
    name: r'verified',
    required: false,
    includeIfNull: false,
  )


  final bool? verified;



      /// Verified DNS domain conferring the publisher verified badge.
  @JsonKey(
    
    name: r'verified_domain',
    required: false,
    includeIfNull: false,
  )


  final String? verifiedDomain;



      /// Domain requested for DNS TXT verification when verification is pending.
  @JsonKey(
    
    name: r'verification_domain',
    required: false,
    includeIfNull: false,
  )


  final String? verificationDomain;



      /// DNS TXT hostname (`_hugo-publisher.<domain>`) where the verification token must be published.
  @JsonKey(
    
    name: r'verification_txt_host',
    required: false,
    includeIfNull: false,
  )


  final String? verificationTxtHost;



      /// Expected DNS TXT record value (`hugo-publisher-verify=<token>`) proving domain ownership.
  @JsonKey(
    
    name: r'verification_txt_value',
    required: false,
    includeIfNull: false,
  )


  final String? verificationTxtValue;



      /// UTC timestamp when the publisher namespace was claimed.
  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



      /// Highest non-revoked SemVer version currently published for this plugin.
  @JsonKey(
    
    name: r'latest_version',
    required: false,
    includeIfNull: false,
  )


  final String? latestVersion;



      /// SemVer 2.0.0 version of the release returned by version, publish, or revoke operations.
  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final String? version;



      /// Canonical `sha256:<hex>` digest of the plugin bundle contents.
  @JsonKey(
    
    name: r'digest',
    required: false,
    includeIfNull: false,
  )


  final String? digest;



      /// Standard base64-encoded 64-byte Ed25519 signature over the canonical bundle digest.
  @JsonKey(
    
    name: r'signature',
    required: false,
    includeIfNull: false,
  )


  final String? signature;



      /// Lowercase 64-character hex SHA-256 of the packed `.hugoplugin` tar.zst archive stored in object storage.
  @JsonKey(
    
    name: r'blob_sha',
    required: false,
    includeIfNull: false,
  )


  final String? blobSha;



  @JsonKey(
    
    name: r'permissions',
    required: false,
    includeIfNull: false,
  )


  final Object? permissions;



      /// Monetization price hook in micro-USD (`0` for free plugins).
  @JsonKey(
    
    name: r'price_micros',
    required: false,
    includeIfNull: false,
  )


  final int? priceMicros;



      /// UTC timestamp when the plugin version was published.
  @JsonKey(
    
    name: r'published_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? publishedAt;



      /// True when this plugin version has been revoked and must be refused on install/sync.
  @JsonKey(
    
    name: r'revoked',
    required: false,
    includeIfNull: false,
  )


  final bool? revoked;



      /// UTC timestamp when the plugin version was revoked.
  @JsonKey(
    
    name: r'revoked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? revokedAt;



      /// Optional human-readable revocation reason recorded on revoke.
  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



      /// Publisher key ULID that verified a published signature or was modified.
  @JsonKey(
    
    name: r'key_id',
    required: false,
    includeIfNull: false,
  )


  final String? keyId;



  @JsonKey(
    
    name: r'key',
    required: false,
    includeIfNull: false,
  )


  final PublisherKeyInfo? key;



      /// Ed25519 signing keys registered to this publisher.
  @JsonKey(
    
    name: r'keys',
    required: false,
    includeIfNull: false,
  )


  final List<PublisherKeyInfo>? keys;



      /// Published versions associated with this plugin.
  @JsonKey(
    
    name: r'versions',
    required: false,
    includeIfNull: false,
  )


  final List<RegistryVersionSummary>? versions;



      /// Optional short-lived pre-signed GET URL for downloading a non-revoked `.hugoplugin` archive.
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
    bool operator ==(Object other) => identical(this, other) || other is RegistryPlugin &&
      other.name == name &&
      other.publisherId == publisherId &&
      other.description == description &&
      other.keywords == keywords &&
      other.listing == listing &&
      other.namespace == namespace &&
      other.verified == verified &&
      other.verifiedDomain == verifiedDomain &&
      other.verificationDomain == verificationDomain &&
      other.verificationTxtHost == verificationTxtHost &&
      other.verificationTxtValue == verificationTxtValue &&
      other.createdAt == createdAt &&
      other.latestVersion == latestVersion &&
      other.version == version &&
      other.digest == digest &&
      other.signature == signature &&
      other.blobSha == blobSha &&
      other.permissions == permissions &&
      other.priceMicros == priceMicros &&
      other.publishedAt == publishedAt &&
      other.revoked == revoked &&
      other.revokedAt == revokedAt &&
      other.reason == reason &&
      other.keyId == keyId &&
      other.key == key &&
      other.keys == keys &&
      other.versions == versions &&
      other.downloadUrl == downloadUrl &&
      other.downloadExpiresAt == downloadExpiresAt;

    @override
    int get hashCode =>
        name.hashCode +
        publisherId.hashCode +
        description.hashCode +
        (keywords == null ? 0 : keywords.hashCode) +
        listing.hashCode +
        namespace.hashCode +
        verified.hashCode +
        verifiedDomain.hashCode +
        verificationDomain.hashCode +
        verificationTxtHost.hashCode +
        verificationTxtValue.hashCode +
        createdAt.hashCode +
        latestVersion.hashCode +
        version.hashCode +
        digest.hashCode +
        signature.hashCode +
        blobSha.hashCode +
        (permissions == null ? 0 : permissions.hashCode) +
        priceMicros.hashCode +
        publishedAt.hashCode +
        revoked.hashCode +
        revokedAt.hashCode +
        reason.hashCode +
        keyId.hashCode +
        key.hashCode +
        keys.hashCode +
        versions.hashCode +
        downloadUrl.hashCode +
        downloadExpiresAt.hashCode;

  factory RegistryPlugin.fromJson(Map<String, dynamic> json) => _$RegistryPluginFromJson(json);

  Map<String, dynamic> toJson() => _$RegistryPluginToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

