//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/audit_event_export.dart';
import 'package:hugo_api/src/model/list_audit_events200_response.dart';
import 'package:hugo_api/src/model/problem.dart';

class AuditApi {

  final Dio _dio;

  const AuditApi(this._dio);

  /// Export audit events
  /// Exports tenant-scoped hash-chained audit events for the caller&#39;s active account (&#x60;acct:&lt;account_id&gt;&#x60;) with the same filter set as &#x60;listAuditEvents&#x60;.  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: audit, act: read}&#x60;). - Supports RFC 4180 CSV (&#x60;format&#x3D;csv&#x60; or default / &#x60;Accept: text/csv&#x60;),   newline-delimited JSON (&#x60;format&#x3D;ndjson&#x60; or &#x60;Accept: application/x-ndjson&#x60;),   and structured JSON (&#x60;format&#x3D;json&#x60; or &#x60;Accept: application/json&#x60;). - Unsupported &#x60;format&#x60; or invalid filter values return &#x60;422 validation_failed&#x60;   with an RFC 9457 &#x60;pointer&#x60;. 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [format] - Export serialization format (`csv`, `json`, or `ndjson`). Defaults to `csv` unless `Accept: application/json` or `Accept: application/x-ndjson` is requested.
  /// * [actor] - Filter events by exact actor identifier.
  /// * [botId] - Filter events by 26-character Crockford ULID of the acting bot.
  /// * [runId] - Filter events by 26-character Crockford ULID of the agent run.
  /// * [action] - Filter events by exact action verb or tool name.
  /// * [kind] - Filter events by capability or event kind.
  /// * [target] - Filter events by target resource or path.
  /// * [ruleId] - Filter events by policy rule identifier.
  /// * [outcome] - Filter events by decision outcome.
  /// * [since] - Inclusive RFC 3339 lower bound on event timestamp (`at >= since`).
  /// * [until] - Inclusive RFC 3339 upper bound on event timestamp (`at <= until`).
  /// * [q] - Case-insensitive substring search across actor, action, kind, target, rule_id, and outcome.
  /// * [resourceType] - Filter events by resource type or kind (`kind` or `target` resource prefix).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [String] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<String>> exportAuditEvents({ 
    String? cursor,
    int? limit = 50,
    String? format,
    String? actor,
    String? botId,
    String? runId,
    String? action,
    String? kind,
    String? target,
    String? ruleId,
    String? outcome,
    String? since,
    String? until,
    String? q,
    String? resourceType,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/audit/export';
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
      if (format != null) r'format': format,
      if (actor != null) r'actor': actor,
      if (botId != null) r'bot_id': botId,
      if (runId != null) r'run_id': runId,
      if (action != null) r'action': action,
      if (kind != null) r'kind': kind,
      if (target != null) r'target': target,
      if (ruleId != null) r'rule_id': ruleId,
      if (outcome != null) r'outcome': outcome,
      if (since != null) r'since': since,
      if (until != null) r'until': until,
      if (q != null) r'q': q,
      if (resourceType != null) r'resource_type': resourceType,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    String? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<String, String>(rawData, 'String', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<String>(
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

  /// List audit events
  /// Returns a tenant-scoped, cursor-paginated list of hash-chained audit events from &#x60;audit_events&#x60; for the caller&#39;s active account (&#x60;acct:&lt;account_id&gt;&#x60;).  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: audit, act: read}&#x60;). - Only &#x60;owner&#x60; and &#x60;admin&#x60; roles are permitted; &#x60;member&#x60;, &#x60;viewer&#x60;, and   &#x60;approver&#x60; receive &#x60;403 forbidden&#x60;. - Addressing another tenant&#39;s account returns &#x60;404 not_found&#x60; with a   refusal audit row omitting the target name. - Supports optional filtering by &#x60;actor&#x60;, &#x60;bot_id&#x60;, &#x60;run_id&#x60;, &#x60;action&#x60;,   &#x60;kind&#x60;, &#x60;target&#x60;, &#x60;rule_id&#x60;, &#x60;outcome&#x60;, &#x60;since&#x60;, and &#x60;until&#x60;. - Secret and internal tenant columns are never returned in &#x60;AuditEvent&#x60;. 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [actor] - Filter events by exact actor identifier (e.g. `user:<ulid>`, `bot:<ulid>`, `system`).
  /// * [botId] - Filter events by 26-character Crockford ULID of the acting bot.
  /// * [runId] - Filter events by 26-character Crockford ULID of the agent run.
  /// * [action] - Filter events by exact action verb or tool name.
  /// * [kind] - Filter events by capability or event kind.
  /// * [target] - Filter events by target resource or path.
  /// * [ruleId] - Filter events by policy rule identifier.
  /// * [outcome] - Filter events by decision outcome (e.g. `allow`, `deny`, `ask`, `ok`, `error`).
  /// * [since] - Inclusive RFC 3339 lower bound on event timestamp (`at >= since`).
  /// * [until] - Inclusive RFC 3339 upper bound on event timestamp (`at <= until`).
  /// * [q] - Case-insensitive substring search across actor, action, kind, target, rule_id, and outcome.
  /// * [resourceType] - Filter events by resource type or kind (`kind` or `target` resource prefix).
  /// * [order] - Sort order by ULID (`asc` or `desc`; defaults to `desc` newest-first when specified, or `asc` when omitted for cursor compatibility).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListAuditEvents200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListAuditEvents200Response>> listAuditEvents({ 
    String? cursor,
    int? limit = 50,
    String? actor,
    String? botId,
    String? runId,
    String? action,
    String? kind,
    String? target,
    String? ruleId,
    String? outcome,
    String? since,
    String? until,
    String? q,
    String? resourceType,
    String? order,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/audit/events';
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
      if (actor != null) r'actor': actor,
      if (botId != null) r'bot_id': botId,
      if (runId != null) r'run_id': runId,
      if (action != null) r'action': action,
      if (kind != null) r'kind': kind,
      if (target != null) r'target': target,
      if (ruleId != null) r'rule_id': ruleId,
      if (outcome != null) r'outcome': outcome,
      if (since != null) r'since': since,
      if (until != null) r'until': until,
      if (q != null) r'q': q,
      if (resourceType != null) r'resource_type': resourceType,
      if (order != null) r'order': order,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    ListAuditEvents200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListAuditEvents200Response, ListAuditEvents200Response>(rawData, 'ListAuditEvents200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListAuditEvents200Response>(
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
