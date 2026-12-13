//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'member_allocation.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class MemberAllocation {
  /// Returns a new [MemberAllocation] instance.
  MemberAllocation({

    required  this.userId,

     this.maxCompanions,

     this.maxBots,

     this.maxAlwaysOn,

     this.computerHoursPerMo,
  });

      /// Member user ULID, or `*` for the organization-wide default per-member cap.
  @JsonKey(
    
    name: r'user_id',
    required: true,
    includeIfNull: false,
  )


  final String userId;



      /// Maximum companion computers allocated to this member out of the organization pool.
          // minimum: 0
  @JsonKey(
    
    name: r'max_companions',
    required: false,
    includeIfNull: false,
  )


  final int? maxCompanions;



      /// Maximum active bots allocated to this member out of the organization pool.
          // minimum: 0
  @JsonKey(
    
    name: r'max_bots',
    required: false,
    includeIfNull: false,
  )


  final int? maxBots;



      /// Maximum always-on companions allocated to this member out of the organization pool.
          // minimum: 0
  @JsonKey(
    
    name: r'max_always_on',
    required: false,
    includeIfNull: false,
  )


  final int? maxAlwaysOn;



      /// Monthly included cloud companion hours allocated to this member out of the organization pool.
          // minimum: 0
  @JsonKey(
    
    name: r'computer_hours_per_mo',
    required: false,
    includeIfNull: false,
  )


  final int? computerHoursPerMo;





    @override
    bool operator ==(Object other) => identical(this, other) || other is MemberAllocation &&
      other.userId == userId &&
      other.maxCompanions == maxCompanions &&
      other.maxBots == maxBots &&
      other.maxAlwaysOn == maxAlwaysOn &&
      other.computerHoursPerMo == computerHoursPerMo;

    @override
    int get hashCode =>
        userId.hashCode +
        maxCompanions.hashCode +
        maxBots.hashCode +
        maxAlwaysOn.hashCode +
        computerHoursPerMo.hashCode;

  factory MemberAllocation.fromJson(Map<String, dynamic> json) => _$MemberAllocationFromJson(json);

  Map<String, dynamic> toJson() => _$MemberAllocationToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

