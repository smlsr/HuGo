//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'tunnel.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Tunnel {
  /// Returns a new [Tunnel] instance.
  Tunnel({

     this.sessionId,

     this.deviceId,

     this.protocol,

     this.version,

     this.platform,

     this.botIds,

     this.replica,

     this.maxStreams,

     this.maxBodyBytes,

     this.keepaliveSeconds,

     this.connectedAt,
  });

      /// Unique hub-assigned identifier for the active tunnel session.
  @JsonKey(
    
    name: r'session_id',
    required: false,
    includeIfNull: false,
  )


  final String? sessionId;



      /// Canonical ULID of the authenticated device holding the session.
  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



      /// Negotiated WebSocket subprotocol (`hugo.tunnel.v1`).
  @JsonKey(
    
    name: r'protocol',
    required: false,
    includeIfNull: false,
  )


  final String? protocol;



      /// 5-part build version reported by the device during handshake.
  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final String? version;



      /// Optional client platform reported during handshake (`hugod`, `macos`, `windows`, `linux`, `ios`, `android`, `web`).
  @JsonKey(
    
    name: r'platform',
    required: false,
    includeIfNull: false,
  )


  final String? platform;



      /// Bot ULIDs announced as online on this device session.
  @JsonKey(
    
    name: r'bot_ids',
    required: false,
    includeIfNull: false,
  )


  final List<String>? botIds;



      /// Hub replica identifier hosting the live yamux session.
  @JsonKey(
    
    name: r'replica',
    required: false,
    includeIfNull: false,
  )


  final String? replica;



      /// Maximum concurrent yamux streams permitted per device (`256`).
          // minimum: 1
  @JsonKey(
    
    name: r'max_streams',
    required: false,
    includeIfNull: false,
  )


  final int? maxStreams;



      /// Maximum forwarded HTTP request body size in bytes (`16777216`).
          // minimum: 1
  @JsonKey(
    
    name: r'max_body_bytes',
    required: false,
    includeIfNull: false,
  )


  final int? maxBodyBytes;



      /// Yamux keepalive ping interval in seconds (`20`).
          // minimum: 1
  @JsonKey(
    
    name: r'keepalive_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? keepaliveSeconds;



      /// UTC timestamp when the tunnel session completed Ed25519 authentication.
  @JsonKey(
    
    name: r'connected_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? connectedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Tunnel &&
      other.sessionId == sessionId &&
      other.deviceId == deviceId &&
      other.protocol == protocol &&
      other.version == version &&
      other.platform == platform &&
      other.botIds == botIds &&
      other.replica == replica &&
      other.maxStreams == maxStreams &&
      other.maxBodyBytes == maxBodyBytes &&
      other.keepaliveSeconds == keepaliveSeconds &&
      other.connectedAt == connectedAt;

    @override
    int get hashCode =>
        sessionId.hashCode +
        deviceId.hashCode +
        protocol.hashCode +
        version.hashCode +
        platform.hashCode +
        botIds.hashCode +
        replica.hashCode +
        maxStreams.hashCode +
        maxBodyBytes.hashCode +
        keepaliveSeconds.hashCode +
        connectedAt.hashCode;

  factory Tunnel.fromJson(Map<String, dynamic> json) => _$TunnelFromJson(json);

  Map<String, dynamic> toJson() => _$TunnelToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

