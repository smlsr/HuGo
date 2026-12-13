//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/address_kind.dart';
import 'package:hugo_api/src/model/peer_inbound_mode.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'address_resolution.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AddressResolution {
  /// Returns a new [AddressResolution] instance.
  AddressResolution({

    required  this.address,

     this.canonical,

    required  this.kind,

    required  this.botId,

     this.accountId,

    required  this.handle,

     this.taskSlug,

     this.routineId,

     this.latestRunId,

     this.peerInboundMode,

     this.crossAccount,
  });

  @JsonKey(
    
    name: r'address',
    required: true,
    includeIfNull: false,
  )


  final String address;



  @JsonKey(
    
    name: r'canonical',
    required: false,
    includeIfNull: false,
  )


  final String? canonical;



  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final AddressKind kind;



  @JsonKey(
    
    name: r'bot_id',
    required: true,
    includeIfNull: false,
  )


  final String botId;



  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



  @JsonKey(
    
    name: r'handle',
    required: true,
    includeIfNull: false,
  )


  final String handle;



  @JsonKey(
    
    name: r'task_slug',
    required: false,
    includeIfNull: false,
  )


  final String? taskSlug;



  @JsonKey(
    
    name: r'routine_id',
    required: false,
    includeIfNull: false,
  )


  final String? routineId;



  @JsonKey(
    
    name: r'latest_run_id',
    required: false,
    includeIfNull: false,
  )


  final String? latestRunId;



  @JsonKey(
    
    name: r'peer_inbound_mode',
    required: false,
    includeIfNull: false,
  )


  final PeerInboundMode? peerInboundMode;



  @JsonKey(
    
    name: r'cross_account',
    required: false,
    includeIfNull: false,
  )


  final bool? crossAccount;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AddressResolution &&
      other.address == address &&
      other.canonical == canonical &&
      other.kind == kind &&
      other.botId == botId &&
      other.accountId == accountId &&
      other.handle == handle &&
      other.taskSlug == taskSlug &&
      other.routineId == routineId &&
      other.latestRunId == latestRunId &&
      other.peerInboundMode == peerInboundMode &&
      other.crossAccount == crossAccount;

    @override
    int get hashCode =>
        address.hashCode +
        canonical.hashCode +
        kind.hashCode +
        botId.hashCode +
        accountId.hashCode +
        handle.hashCode +
        taskSlug.hashCode +
        routineId.hashCode +
        latestRunId.hashCode +
        peerInboundMode.hashCode +
        crossAccount.hashCode;

  factory AddressResolution.fromJson(Map<String, dynamic> json) => _$AddressResolutionFromJson(json);

  Map<String, dynamic> toJson() => _$AddressResolutionToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

