//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/assignment.dart';
import 'package:hugo_api/src/model/assignment_list_response.dart';
import 'package:hugo_api/src/model/cancel_assignment_request.dart';
import 'package:hugo_api/src/model/create_assignment_request.dart';
import 'package:hugo_api/src/model/problem.dart';

class AssignmentsApi {

  final Dio _dio;

  const AssignmentsApi(this._dio);

  /// Cancel assignment
  /// Cancels an active A2A assignment (cascading to active descendants in the delegation tree), emits &#x60;assignment.updated&#x60;, and routes a cancellation command to the assignee bot&#39;s active lease holder device. Enforced by Casbin (&#x60;x-authz: {obj: assignment, act: write}&#x60;). Cross-tenant assignment IDs return &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [id] - Assignment ULID.
  /// * [idempotencyKey] 
  /// * [cancelAssignmentRequest] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Assignment] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Assignment>> cancelAssignment({ 
    required String id,
    String? idempotencyKey,
    CancelAssignmentRequest? cancelAssignmentRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/assignments/{id}/cancel'.replaceAll('{' r'id' '}', Uri.encodeComponent(id.toString()),);
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[
          {
            'type': 'http',
            'scheme': 'bearer',
            'name': 'apiKey',
          },{
            'type': 'http',
            'scheme': 'bearer',
            'name': 'session',
          },
        ],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(cancelAssignmentRequest);

    } catch(error, stackTrace) {
      throw DioException(
         requestOptions: _options.compose(
          _dio.options,
          _path,
        ),
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    final _response = await _dio.request<Object>(
      _path,
      data: _bodyData,
      options: _options,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    Assignment? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Assignment, Assignment>(rawData, 'Assignment', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Assignment>(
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

  /// Create assignment
  /// Creates a tenant-scoped Agent-to-Agent (A2A) assignment with optional structured JSON &#x60;payload&#x60; and content-addressed &#x60;artifact_refs&#x60;, enforces Casbin (&#x60;assignment:write&#x60; and &#x60;bot:delegate&#x60;), verifies same-tenant bot isolation (404 on cross-tenant targets) and &#x60;bot_grants(kind&#x3D;&#39;delegate&#39;)&#x60; or shared-channel membership (403 with audit row on refusal), emits &#x60;assignment.created&#x60;, and routes a delivery command to the assignee bot&#39;s active lease holder device. 
  ///
  /// Parameters:
  /// * [createAssignmentRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Assignment] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Assignment>> createAssignment({ 
    required CreateAssignmentRequest createAssignmentRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/assignments';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[
          {
            'type': 'http',
            'scheme': 'bearer',
            'name': 'apiKey',
          },{
            'type': 'http',
            'scheme': 'bearer',
            'name': 'session',
          },
        ],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(createAssignmentRequest);

    } catch(error, stackTrace) {
      throw DioException(
         requestOptions: _options.compose(
          _dio.options,
          _path,
        ),
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    final _response = await _dio.request<Object>(
      _path,
      data: _bodyData,
      options: _options,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    Assignment? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Assignment, Assignment>(rawData, 'Assignment', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Assignment>(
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

  /// Get assignment
  /// Returns a single A2A assignment with its structured &#x60;payload&#x60;, &#x60;artifact_refs&#x60;, &#x60;result_data&#x60;, and &#x60;result_artifacts&#x60;. Enforced by Casbin (&#x60;x-authz: {obj: assignment, act: read}&#x60;). Cross-tenant assignment IDs return &#x60;404 not_found&#x60; with zero existence leakage. 
  ///
  /// Parameters:
  /// * [id] - Assignment ULID.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Assignment] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Assignment>> getAssignment({ 
    required String id,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/assignments/{id}'.replaceAll('{' r'id' '}', Uri.encodeComponent(id.toString()),);
    final _options = Options(
      method: r'GET',
      headers: <String, dynamic>{
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[
          {
            'type': 'http',
            'scheme': 'bearer',
            'name': 'apiKey',
          },{
            'type': 'http',
            'scheme': 'bearer',
            'name': 'session',
          },
        ],
        ...?extra,
      },
      validateStatus: validateStatus,
    );

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    Assignment? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Assignment, Assignment>(rawData, 'Assignment', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Assignment>(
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

  /// List assignments
  /// Returns the tenant-scoped A2A assignment list and delegation board grouped by lifecycle status (&#x60;open&#x60;, &#x60;working&#x60;, &#x60;waiting&#x60;, &#x60;done&#x60;, &#x60;failed&#x60;, &#x60;cancelled&#x60;). Enforced by Casbin (&#x60;x-authz: {obj: assignment, act: read}&#x60;) in domain &#x60;acct:&lt;account_id&gt;&#x60;. 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [status] - Optional lifecycle status filter.
  /// * [rootId] - Filter assignments belonging to a delegation tree root ID.
  /// * [assigneeBotId] - Filter assignments routed to a specific assignee bot ULID.
  /// * [requesterBotId] - Filter assignments created by a specific requester bot ULID.
  /// * [origin] - Optional trust origin filter.
  /// * [mode] - Optional assignment mode filter.
  /// * [includeClosed] - Include terminal assignments (`done`, `failed`, `cancelled`). Defaults to true.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [AssignmentListResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<AssignmentListResponse>> listAssignments({ 
    String? cursor,
    int? limit = 50,
    String? status,
    String? rootId,
    String? assigneeBotId,
    String? requesterBotId,
    String? origin,
    String? mode,
    bool? includeClosed,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/assignments';
    final _options = Options(
      method: r'GET',
      headers: <String, dynamic>{
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[
          {
            'type': 'http',
            'scheme': 'bearer',
            'name': 'apiKey',
          },{
            'type': 'http',
            'scheme': 'bearer',
            'name': 'session',
          },
        ],
        ...?extra,
      },
      validateStatus: validateStatus,
    );

    final _queryParameters = <String, dynamic>{
      if (cursor != null) r'cursor': cursor,
      if (limit != null) r'limit': limit,
      if (status != null) r'status': status,
      if (rootId != null) r'root_id': rootId,
      if (assigneeBotId != null) r'assignee_bot_id': assigneeBotId,
      if (requesterBotId != null) r'requester_bot_id': requesterBotId,
      if (origin != null) r'origin': origin,
      if (mode != null) r'mode': mode,
      if (includeClosed != null) r'include_closed': includeClosed,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    AssignmentListResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<AssignmentListResponse, AssignmentListResponse>(rawData, 'AssignmentListResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<AssignmentListResponse>(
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
