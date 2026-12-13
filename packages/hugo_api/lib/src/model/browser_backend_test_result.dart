//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/browser_backend_kind.dart';
import 'package:hugo_api/src/model/browser_backend_health_state.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'browser_backend_test_result.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BrowserBackendTestResult {
  /// Returns a new [BrowserBackendTestResult] instance.
  BrowserBackendTestResult({

    required  this.backendId,

    required  this.kind,

    required  this.ok,

    required  this.health,

     this.latencyMs,

     this.message,

    required  this.checkedAt,
  });

  @JsonKey(
    
    name: r'backend_id',
    required: true,
    includeIfNull: false,
  )


  final String backendId;



  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final BrowserBackendKind kind;



  @JsonKey(
    
    name: r'ok',
    required: true,
    includeIfNull: false,
  )


  final bool ok;



  @JsonKey(
    
    name: r'health',
    required: true,
    includeIfNull: false,
  )


  final BrowserBackendHealthState health;



  @JsonKey(
    
    name: r'latency_ms',
    required: false,
    includeIfNull: false,
  )


  final int? latencyMs;



  @JsonKey(
    
    name: r'message',
    required: false,
    includeIfNull: false,
  )


  final String? message;



  @JsonKey(
    
    name: r'checked_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime checkedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BrowserBackendTestResult &&
      other.backendId == backendId &&
      other.kind == kind &&
      other.ok == ok &&
      other.health == health &&
      other.latencyMs == latencyMs &&
      other.message == message &&
      other.checkedAt == checkedAt;

    @override
    int get hashCode =>
        backendId.hashCode +
        kind.hashCode +
        ok.hashCode +
        health.hashCode +
        latencyMs.hashCode +
        message.hashCode +
        checkedAt.hashCode;

  factory BrowserBackendTestResult.fromJson(Map<String, dynamic> json) => _$BrowserBackendTestResultFromJson(json);

  Map<String, dynamic> toJson() => _$BrowserBackendTestResultToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

