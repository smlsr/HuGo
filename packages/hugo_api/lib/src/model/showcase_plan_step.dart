//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/showcase_step_authz.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_plan_step.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcasePlanStep {
  /// Returns a new [ShowcasePlanStep] instance.
  ShowcasePlanStep({

    required  this.key,

    required  this.operation,

    required  this.method,

    required  this.path,

     this.pathParams,

    required  this.body,

     this.binds,

     this.requires,

    required  this.authz,
  });

  @JsonKey(
    
    name: r'key',
    required: true,
    includeIfNull: false,
  )


  final String key;



      /// operationId of the existing API call this step makes.
  @JsonKey(
    
    name: r'operation',
    required: true,
    includeIfNull: false,
  )


  final ShowcasePlanStepOperationEnum operation;



  @JsonKey(
    
    name: r'method',
    required: true,
    includeIfNull: false,
  )


  final String method;



  @JsonKey(
    
    name: r'path',
    required: true,
    includeIfNull: false,
  )


  final String path;



  @JsonKey(
    
    name: r'path_params',
    required: false,
    includeIfNull: false,
  )


  final Map<String, String>? pathParams;



  @JsonKey(
    
    name: r'body',
    required: true,
    includeIfNull: false,
  )


  final Map<String, Object?> body;



      /// Binding name (`bots.<key>` or `channel`) that later steps reference as `{{<binds>.id}}`.
  @JsonKey(
    
    name: r'binds',
    required: false,
    includeIfNull: false,
  )


  final String? binds;



  @JsonKey(
    
    name: r'requires',
    required: false,
    includeIfNull: false,
  )


  final List<String>? requires;



  @JsonKey(
    
    name: r'authz',
    required: true,
    includeIfNull: false,
  )


  final ShowcaseStepAuthz authz;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcasePlanStep &&
      other.key == key &&
      other.operation == operation &&
      other.method == method &&
      other.path == path &&
      other.pathParams == pathParams &&
      other.body == body &&
      other.binds == binds &&
      other.requires == requires &&
      other.authz == authz;

    @override
    int get hashCode =>
        key.hashCode +
        operation.hashCode +
        method.hashCode +
        path.hashCode +
        pathParams.hashCode +
        body.hashCode +
        binds.hashCode +
        requires.hashCode +
        authz.hashCode;

  factory ShowcasePlanStep.fromJson(Map<String, dynamic> json) => _$ShowcasePlanStepFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcasePlanStepToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// operationId of the existing API call this step makes.
enum ShowcasePlanStepOperationEnum {
@JsonValue(r'importBot')
importBot(r'importBot'),
@JsonValue(r'createChannel')
createChannel(r'createChannel'),
@JsonValue(r'createRoutine')
createRoutine(r'createRoutine'),
@JsonValue(r'putPolicyRules')
putPolicyRules(r'putPolicyRules');

const ShowcasePlanStepOperationEnum(this.value);

final String value;

@override
String toString() => value;
}


