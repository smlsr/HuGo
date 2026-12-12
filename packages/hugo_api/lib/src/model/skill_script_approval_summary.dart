//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_script_approval_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillScriptApprovalSummary {
  /// Returns a new [SkillScriptApprovalSummary] instance.
  SkillScriptApprovalSummary({

     this.approved,

     this.approvalId,

     this.runtime,

     this.approvedBy,

     this.approvedAt,
  });

  @JsonKey(
    
    name: r'approved',
    required: false,
    includeIfNull: false,
  )


  final bool? approved;



  @JsonKey(
    
    name: r'approval_id',
    required: false,
    includeIfNull: false,
  )


  final String? approvalId;



  @JsonKey(
    
    name: r'runtime',
    required: false,
    includeIfNull: false,
  )


  final String? runtime;



  @JsonKey(
    
    name: r'approved_by',
    required: false,
    includeIfNull: false,
  )


  final String? approvedBy;



  @JsonKey(
    
    name: r'approved_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? approvedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillScriptApprovalSummary &&
      other.approved == approved &&
      other.approvalId == approvalId &&
      other.runtime == runtime &&
      other.approvedBy == approvedBy &&
      other.approvedAt == approvedAt;

    @override
    int get hashCode =>
        approved.hashCode +
        approvalId.hashCode +
        runtime.hashCode +
        approvedBy.hashCode +
        approvedAt.hashCode;

  factory SkillScriptApprovalSummary.fromJson(Map<String, dynamic> json) => _$SkillScriptApprovalSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$SkillScriptApprovalSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

