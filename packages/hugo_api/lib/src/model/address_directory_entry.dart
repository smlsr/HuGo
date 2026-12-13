//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/address_kind.dart';
import 'package:hugo_api/src/model/peer_inbound_mode.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'address_directory_entry.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AddressDirectoryEntry {
  /// Returns a new [AddressDirectoryEntry] instance.
  AddressDirectoryEntry({

    required  this.address,

    required  this.kind,

    required  this.botId,

    required  this.handle,

     this.taskSlug,

     this.displayName,

     this.peerCard,

     this.peerInboundMode,
  });

  @JsonKey(
    
    name: r'address',
    required: true,
    includeIfNull: false,
  )


  final String address;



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
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



  @JsonKey(
    
    name: r'peer_card',
    required: false,
    includeIfNull: false,
  )


  final String? peerCard;



  @JsonKey(
    
    name: r'peer_inbound_mode',
    required: false,
    includeIfNull: false,
  )


  final PeerInboundMode? peerInboundMode;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AddressDirectoryEntry &&
      other.address == address &&
      other.kind == kind &&
      other.botId == botId &&
      other.handle == handle &&
      other.taskSlug == taskSlug &&
      other.displayName == displayName &&
      other.peerCard == peerCard &&
      other.peerInboundMode == peerInboundMode;

    @override
    int get hashCode =>
        address.hashCode +
        kind.hashCode +
        botId.hashCode +
        handle.hashCode +
        taskSlug.hashCode +
        displayName.hashCode +
        peerCard.hashCode +
        peerInboundMode.hashCode;

  factory AddressDirectoryEntry.fromJson(Map<String, dynamic> json) => _$AddressDirectoryEntryFromJson(json);

  Map<String, dynamic> toJson() => _$AddressDirectoryEntryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

