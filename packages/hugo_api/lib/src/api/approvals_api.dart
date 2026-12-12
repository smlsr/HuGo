//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/approval.dart';
import 'package:hugo_api/src/model/list_approvals200_response.dart';
import 'package:hugo_api/src/model/problem.dart';

class ApprovalsApi {

  final Dio _dio;

  const ApprovalsApi(this._dio);

  /// Answer approval
  /// Records a human-only answer (&#x60;allow_once&#x60;, &#x60;allow_conversation&#x60;, &#x60;allow_always&#x60;, or &#x60;deny&#x60;) for an open approval card.  - Enforced by Casbin (&#x60;x-authz: {obj: approval, act: answer}&#x60;) in domain   &#x60;acct:&lt;account_id&gt;&#x60;. Callers without &#x60;approval:answer&#x60; (such as   &#x60;viewer&#x60;) receive &#x60;403 forbidden&#x60;; cross-tenant or unknown IDs receive   &#x60;404 not_found&#x60; without leaking existence. - Enforces DOMAIN-FLOWS.md F2 human-only approval answers: bot, routine,   webhook, MCP, page, email, file, or tainted/untrusted answers are   rejected fail-closed with &#x60;403 forbidden&#x60; and a pre-refusal audit row. - Per DOMAIN-FLOWS.md F4: forwards live through the bot&#39;s tunnel (&#x60;200 OK&#x60;)   when connected; when the bot is offline, enqueues an ordered   &#x60;approval.answer&#x60; command via the per-device command log and returns   &#x60;202 Accepted&#x60; (or &#x60;503 bot_offline&#x60; when no target device/command queue   is reachable). - Supports &#x60;Idempotency-Key&#x60; for safe retries; invalid bodies return   &#x60;422 validation_failed&#x60; (&#x60;application/problem+json&#x60;) with an RFC 6901   JSON &#x60;pointer&#x60; to the offending field. 
  ///
  /// Parameters:
  /// * [approvalId] - ULID of the open approval card to answer.
  /// * [requestBody] - Human approval decision payload. Required field `answer` (or `kind`) must be one of `allow_once`, `allow_conversation`, `allow_always`, or `deny`. Optional field `note` (string, max 1000 chars) records a brief human rationale. Untrusted/bot/tainted source markers are refused. 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Approval] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Approval>> answerApproval({ 
    required String approvalId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/approvals/{approvalId}/answer'.replaceAll('{' r'approvalId' '}', Uri.encodeComponent(approvalId.toString()),);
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
      _bodyData = jsonEncode(requestBody);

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

    Approval? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Approval, Approval>(rawData, 'Approval', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Approval>(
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

  /// Get approval
  /// Returns a single approval card scoped to the authenticated caller&#39;s account. Served from the cloud PostgreSQL copy so reads continue to work while the bot is offline.  - Enforced by Casbin (&#x60;x-authz: {obj: approval, act: read}&#x60;) in domain   &#x60;acct:&lt;account_id&gt;&#x60;. - Unknown or cross-tenant &#x60;approvalId&#x60; values return &#x60;404 not_found&#x60;   without leaking whether the ID exists in another tenant. 
  ///
  /// Parameters:
  /// * [approvalId] - ULID of the approval card to retrieve.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Approval] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Approval>> getApproval({ 
    required String approvalId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/approvals/{approvalId}'.replaceAll('{' r'approvalId' '}', Uri.encodeComponent(approvalId.toString()),);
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

    Approval? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Approval, Approval>(rawData, 'Approval', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Approval>(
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

  /// List approvals
  /// Returns cursor-paginated approval cards belonging to the authenticated caller&#39;s account. Served from the cloud PostgreSQL copy so reads continue to work while the target bot device is offline (DOMAIN-FLOWS.md F4).  - Enforced by Casbin (&#x60;x-authz: {obj: approval, act: read}&#x60;) in domain   &#x60;acct:&lt;account_id&gt;&#x60;. - Optional filters: &#x60;status&#x60;, &#x60;kind&#x60;, and &#x60;run_id&#x60;. - When another page exists, the response includes &#x60;next_cursor&#x60; and an   RFC 8288 &#x60;Link: &lt;...&gt;; rel&#x3D;\&quot;next\&quot;&#x60; header. 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [status] - Filter approval cards by lifecycle status.
  /// * [kind] - Filter approval cards by policy action kind.
  /// * [runId] - Filter approval cards belonging to a specific run ULID.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListApprovals200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListApprovals200Response>> listApprovals({ 
    String? cursor,
    int? limit = 50,
    String? status,
    String? kind,
    String? runId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/approvals';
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
      if (kind != null) r'kind': kind,
      if (runId != null) r'run_id': runId,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    ListApprovals200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListApprovals200Response, ListApprovals200Response>(rawData, 'ListApprovals200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListApprovals200Response>(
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
