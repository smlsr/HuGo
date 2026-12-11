//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'computer.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Computer {
  /// Returns a new [Computer] instance.
  Computer({

     this.id,

     this.name,

     this.provider,

     this.providerRef,

     this.size,

     this.region,

     this.state,

     this.role,

     this.alwaysOn,

     this.deviceId,

     this.lastActiveAt,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



  @JsonKey(
    
    name: r'provider',
    required: false,
    includeIfNull: false,
  )


  final String? provider;



  @JsonKey(
    
    name: r'provider_ref',
    required: false,
    includeIfNull: false,
  )


  final String? providerRef;



  @JsonKey(
    
    name: r'size',
    required: false,
    includeIfNull: false,
  )


  final String? size;



  @JsonKey(
    
    name: r'region',
    required: false,
    includeIfNull: false,
  )


  final String? region;



  @JsonKey(
    
    name: r'state',
    required: false,
    includeIfNull: false,
  )


  final String? state;



  @JsonKey(
    
    name: r'role',
    required: false,
    includeIfNull: false,
  )


  final String? role;



  @JsonKey(
    
    name: r'always_on',
    required: false,
    includeIfNull: false,
  )


  final bool? alwaysOn;



  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



  @JsonKey(
    
    name: r'last_active_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastActiveAt;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Computer &&
      other.id == id &&
      other.name == name &&
      other.provider == provider &&
      other.providerRef == providerRef &&
      other.size == size &&
      other.region == region &&
      other.state == state &&
      other.role == role &&
      other.alwaysOn == alwaysOn &&
      other.deviceId == deviceId &&
      other.lastActiveAt == lastActiveAt &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        provider.hashCode +
        providerRef.hashCode +
        size.hashCode +
        region.hashCode +
        state.hashCode +
        role.hashCode +
        alwaysOn.hashCode +
        deviceId.hashCode +
        lastActiveAt.hashCode +
        createdAt.hashCode;

  factory Computer.fromJson(Map<String, dynamic> json) => _$ComputerFromJson(json);

  Map<String, dynamic> toJson() => _$ComputerToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

