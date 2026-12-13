//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/browser_backend_kind.dart';
import 'package:hugo_api/src/model/browser_routing_mode.dart';
import 'package:hugo_api/src/model/browser_screenshot_mode.dart';
import 'package:hugo_api/src/model/browser_offline_fallback.dart';
import 'package:hugo_api/src/model/browser_routing_rule.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_browser_routing_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutBrowserRoutingRequest {
  /// Returns a new [PutBrowserRoutingRequest] instance.
  PutBrowserRoutingRequest({

    required  this.mode,

     this.backendOrder,

    required  this.offlineFallback,

     this.snapshotFirst,

     this.screenshotMode,

     this.rules,

    required  this.version,
  });

  @JsonKey(
    
    name: r'mode',
    required: true,
    includeIfNull: false,
  )


  final BrowserRoutingMode mode;



  @JsonKey(
    
    name: r'backend_order',
    required: false,
    includeIfNull: false,
  )


  final List<BrowserBackendKind>? backendOrder;



  @JsonKey(
    
    name: r'offline_fallback',
    required: true,
    includeIfNull: false,
  )


  final BrowserOfflineFallback offlineFallback;



  @JsonKey(
    
    name: r'snapshot_first',
    required: false,
    includeIfNull: false,
  )


  final bool? snapshotFirst;



  @JsonKey(
    
    name: r'screenshot_mode',
    required: false,
    includeIfNull: false,
  )


  final BrowserScreenshotMode? screenshotMode;



  @JsonKey(
    
    name: r'rules',
    required: false,
    includeIfNull: false,
  )


  final List<BrowserRoutingRule>? rules;



          // minimum: 0
  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutBrowserRoutingRequest &&
      other.mode == mode &&
      other.backendOrder == backendOrder &&
      other.offlineFallback == offlineFallback &&
      other.snapshotFirst == snapshotFirst &&
      other.screenshotMode == screenshotMode &&
      other.rules == rules &&
      other.version == version;

    @override
    int get hashCode =>
        mode.hashCode +
        backendOrder.hashCode +
        offlineFallback.hashCode +
        snapshotFirst.hashCode +
        screenshotMode.hashCode +
        rules.hashCode +
        version.hashCode;

  factory PutBrowserRoutingRequest.fromJson(Map<String, dynamic> json) => _$PutBrowserRoutingRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutBrowserRoutingRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

