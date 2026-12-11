//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/fleet_report.dart';
import 'package:hugo_api/src/model/problem.dart';

class HealthApi {

  final Dio _dio;

  const HealthApi(this._dio);

  /// Get fleet health
  /// Returns build identity and version parity for the API gateway and, when &#x60;all&#x3D;true&#x60; (or &#x60;all&#x3D;1&#x60;), every configured fleet service.  - Without &#x60;all&#x3D;true&#x60;, responds in-process with the &#x60;hugo-cloud-api&#x60; self   row in a &#x60;FleetReport&#x60; envelope without probing peer services. - With &#x60;all&#x3D;true&#x60;, probes all registered fleet targets concurrently with a   2500 ms per-target timeout, singleflight deduplication, and a 5 s   in-memory cache. Required targets that fail report &#x60;status: down&#x60; and   &#x60;version: unreachable&#x60; (forcing &#x60;status: degraded&#x60;, &#x60;allUp: false&#x60;,   &#x60;allVersionMatch: false&#x60;); optional targets that fail or have no   configured endpoint are omitted. - Heartbeat agents (&#x60;runnerd&#x60;) appear in their own section and are   excluded from &#x60;totalServices&#x60;, &#x60;upServices&#x60;, and &#x60;matchedServices&#x60;   (&#x60;D-V6&#x60;). - When &#x60;health.public_detail&#x60; is &#x60;false&#x60;, internal hostnames and error   messages are redacted for anonymous callers. - Rate-limited to 60 requests per minute per client IP (&#x60;429 RATE_LIMITED&#x60;   with &#x60;Retry-After&#x60;). 
  ///
  /// Parameters:
  /// * [all] - When `true` (or `1`), probe every configured fleet service concurrently and return the full fleet parity report. When omitted or `false`, return the API gateway self report.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [FleetReport] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<FleetReport>> getFleetHealth({ 
    bool? all,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/healthz';
    final _options = Options(
      method: r'GET',
      headers: <String, dynamic>{
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      validateStatus: validateStatus,
    );

    final _queryParameters = <String, dynamic>{
      if (all != null) r'all': all,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    FleetReport? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<FleetReport, FleetReport>(rawData, 'FleetReport', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<FleetReport>(
      data: _responseData,
      headers: _response.headers,
      isRedirect: _response.isRedirect,
      requestOptions: _response.requestOptions,
      redirects: _response.redirects,
      statusCode: _response.statusCode,
      statusMessage: _response.statusMessage,
      extra: _response.extra,
    );
  }

}
