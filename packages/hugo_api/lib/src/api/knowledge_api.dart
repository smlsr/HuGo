//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/approve_knowledge_proposal_request.dart';
import 'package:hugo_api/src/model/knowledge_entry.dart';
import 'package:hugo_api/src/model/knowledge_entry_list.dart';
import 'package:hugo_api/src/model/knowledge_layer.dart';
import 'package:hugo_api/src/model/knowledge_revision_list.dart';
import 'package:hugo_api/src/model/knowledge_status.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/promote_knowledge_entry_request.dart';
import 'package:hugo_api/src/model/put_knowledge_entry_request.dart';
import 'package:hugo_api/src/model/reject_knowledge_proposal_request.dart';
import 'package:hugo_api/src/model/undo_knowledge_entry_request.dart';

class KnowledgeApi {

  final Dio _dio;

  const KnowledgeApi(this._dio);

  /// Approve a proposed knowledge entry
  /// Transitions a &#x60;proposed&#x60; knowledge entry to &#x60;active&#x60; under optimistic concurrency (&#x60;expected_rev&#x60;), writes a hash-chained audit row first, records &#x60;approved_by&#x60;, appends a revision row, and emits &#x60;knowledge.approved&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: knowledge, act: admin}&#x60;). - Non-&#x60;proposed&#x60; entries or stale &#x60;expected_rev&#x60; return &#x60;409 conflict&#x60;. 
  ///
  /// Parameters:
  /// * [entryId] - ULID of the proposed knowledge entry to approve.
  /// * [approveKnowledgeProposalRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KnowledgeEntry] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KnowledgeEntry>> approveKnowledgeProposal({ 
    required String entryId,
    required ApproveKnowledgeProposalRequest approveKnowledgeProposalRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/knowledge/{entryId}/approve'.replaceAll('{' r'entryId' '}', Uri.encodeComponent(entryId.toString()),);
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
      _bodyData = jsonEncode(approveKnowledgeProposalRequest);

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

    KnowledgeEntry? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KnowledgeEntry, KnowledgeEntry>(rawData, 'KnowledgeEntry', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KnowledgeEntry>(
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

  /// Delete a knowledge entry
  /// Deletes a tenant-scoped knowledge entry and its revision rows, records an audit entry first, and emits &#x60;knowledge.updated&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: knowledge, act: admin}&#x60;). - Cross-tenant or unknown &#x60;entryId&#x60; requests return &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [entryId] - ULID of the knowledge entry to delete.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> deleteKnowledgeEntry({ 
    required String entryId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/knowledge/{entryId}'.replaceAll('{' r'entryId' '}', Uri.encodeComponent(entryId.toString()),);
    final _options = Options(
      method: r'DELETE',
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
      validateStatus: validateStatus,
    );

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    return _response;
  }

  /// Get a knowledge entry
  /// Returns a single tenant-scoped knowledge entry by ULID. Cross-tenant or unknown &#x60;entryId&#x60; requests return &#x60;404 not_found&#x60; without leaking existence. 
  ///
  /// Parameters:
  /// * [entryId] - ULID of the knowledge entry within the caller's tenant account.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KnowledgeEntry] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KnowledgeEntry>> getKnowledgeEntry({ 
    required String entryId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/knowledge/{entryId}'.replaceAll('{' r'entryId' '}', Uri.encodeComponent(entryId.toString()),);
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

    KnowledgeEntry? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KnowledgeEntry, KnowledgeEntry>(rawData, 'KnowledgeEntry', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KnowledgeEntry>(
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

  /// List layered knowledge entries
  /// Returns a cursor-paginated list of layered self-learning knowledge entries (&#x60;agent_knowledge&#x60;, &#x60;task_knowledge&#x60;, &#x60;global_knowledge&#x60;) scoped to the authenticated caller&#39;s active tenant account (&#x60;docs/spec/DOMAIN-FLOWS.md&#x60; F13, &#x60;D-043&#x60;, &#x60;CAP-KNOWLEDGE-API&#x60;).  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: knowledge, act: read}&#x60;). - Filterable by &#x60;layer&#x60;, &#x60;scope_id&#x60;, &#x60;status&#x60;, &#x60;key&#x60;, and full-text query &#x60;q&#x60;. 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [layer] - Optional knowledge layer filter (`agent_knowledge`, `task_knowledge`, or `global_knowledge`).
  /// * [scopeId] - Optional layer scope identifier (bot ULID for `agent_knowledge`, routine/skill/task key for `task_knowledge`, account ULID for `global_knowledge`).
  /// * [status] - Optional lifecycle status filter (`active`, `proposed`, `rejected`, or `archived`).
  /// * [key] - Optional exact logical key filter within the selected layer/scope.
  /// * [q] - Optional case-insensitive search substring matched against title, key, and content.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KnowledgeEntryList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KnowledgeEntryList>> listKnowledgeEntries({ 
    String? cursor,
    int? limit = 50,
    KnowledgeLayer? layer,
    String? scopeId,
    KnowledgeStatus? status,
    String? key,
    String? q,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/knowledge';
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
      if (layer != null) r'layer': layer,
      if (scopeId != null) r'scope_id': scopeId,
      if (status != null) r'status': status,
      if (key != null) r'key': key,
      if (q != null) r'q': q,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    KnowledgeEntryList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KnowledgeEntryList, KnowledgeEntryList>(rawData, 'KnowledgeEntryList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KnowledgeEntryList>(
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

  /// List revision history for a knowledge entry
  /// Returns cursor-paginated append-only revision rows (&#x60;before&#x60;, &#x60;after&#x60;, &#x60;summary&#x60;, &#x60;run_id&#x60;, &#x60;actor&#x60;, &#x60;created_at&#x60;) for &#x60;entryId&#x60; ordered by descending revision (&#x60;rev DESC&#x60;).  - Enforced by Casbin (&#x60;x-authz: {obj: knowledge, act: read}&#x60;). - Cross-tenant or unknown &#x60;entryId&#x60; requests return &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [entryId] - ULID of the knowledge entry within the caller's tenant account.
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KnowledgeRevisionList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KnowledgeRevisionList>> listKnowledgeRevisions({ 
    required String entryId,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/knowledge/{entryId}/revisions'.replaceAll('{' r'entryId' '}', Uri.encodeComponent(entryId.toString()),);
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
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    KnowledgeRevisionList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KnowledgeRevisionList, KnowledgeRevisionList>(rawData, 'KnowledgeRevisionList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KnowledgeRevisionList>(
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

  /// Promote a knowledge entry to a higher layer
  /// Promotes an active or proposed knowledge entry from &#x60;agent_knowledge&#x60; or &#x60;task_knowledge&#x60; into &#x60;target_layer&#x60; (defaults to &#x60;global_knowledge&#x60;, where promoted entries enter &#x60;proposed&#x60; status awaiting review), records a hash-chained audit row first, appends a revision row, and emits &#x60;knowledge.proposed&#x60; or &#x60;knowledge.updated&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: knowledge, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [entryId] - ULID of the source knowledge entry to promote.
  /// * [idempotencyKey] 
  /// * [promoteKnowledgeEntryRequest] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KnowledgeEntry] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KnowledgeEntry>> promoteKnowledgeEntry({ 
    required String entryId,
    String? idempotencyKey,
    PromoteKnowledgeEntryRequest? promoteKnowledgeEntryRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/knowledge/{entryId}/promote'.replaceAll('{' r'entryId' '}', Uri.encodeComponent(entryId.toString()),);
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
      _bodyData = jsonEncode(promoteKnowledgeEntryRequest);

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

    KnowledgeEntry? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KnowledgeEntry, KnowledgeEntry>(rawData, 'KnowledgeEntry', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KnowledgeEntry>(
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

  /// Create or update a layered knowledge entry
  /// Creates (&#x60;base_rev: 0&#x60;) or updates (&#x60;base_rev: N&#x60;) a knowledge entry across &#x60;agent_knowledge&#x60;, &#x60;task_knowledge&#x60;, or &#x60;global_knowledge&#x60; under optimistic revision concurrency (&#x60;docs/spec/DOMAIN-FLOWS.md&#x60; F13, &#x60;D-043&#x60;).  - Enforced by Casbin (&#x60;x-authz: {obj: knowledge, act: write}&#x60;). - Writes targeting &#x60;global_knowledge&#x60; additionally require Casbin   &#x60;knowledge:admin&#x60; (&#x60;member&#x60; callers receive &#x60;403 forbidden&#x60;). - Stale &#x60;base_rev&#x60; returns &#x60;409 conflict&#x60; with &#x60;pointer: /base_rev&#x60;. - Secrets are scrubbed before persistence, revision journaling, and event emission. 
  ///
  /// Parameters:
  /// * [putKnowledgeEntryRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KnowledgeEntry] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KnowledgeEntry>> putKnowledgeEntry({ 
    required PutKnowledgeEntryRequest putKnowledgeEntryRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/knowledge';
    final _options = Options(
      method: r'PUT',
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
      _bodyData = jsonEncode(putKnowledgeEntryRequest);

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

    KnowledgeEntry? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KnowledgeEntry, KnowledgeEntry>(rawData, 'KnowledgeEntry', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KnowledgeEntry>(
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

  /// Reject a proposed knowledge entry
  /// Transitions a &#x60;proposed&#x60; knowledge entry to &#x60;rejected&#x60; under optimistic concurrency (&#x60;expected_rev&#x60;), writes a hash-chained audit row first, records the scrubbed rejection reason in &#x60;knowledge_revisions&#x60;, and emits &#x60;knowledge.updated&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: knowledge, act: admin}&#x60;). - Non-&#x60;proposed&#x60; entries or stale &#x60;expected_rev&#x60; return &#x60;409 conflict&#x60;. 
  ///
  /// Parameters:
  /// * [entryId] - ULID of the proposed knowledge entry to reject.
  /// * [rejectKnowledgeProposalRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KnowledgeEntry] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KnowledgeEntry>> rejectKnowledgeProposal({ 
    required String entryId,
    required RejectKnowledgeProposalRequest rejectKnowledgeProposalRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/knowledge/{entryId}/reject'.replaceAll('{' r'entryId' '}', Uri.encodeComponent(entryId.toString()),);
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
      _bodyData = jsonEncode(rejectKnowledgeProposalRequest);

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

    KnowledgeEntry? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KnowledgeEntry, KnowledgeEntry>(rawData, 'KnowledgeEntry', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KnowledgeEntry>(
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

  /// Roll back a knowledge entry to a prior revision
  /// Restores a knowledge entry to &#x60;target_rev&#x60; (or undoes &#x60;revision_id&#x60;, archiving a rev-1 creation when requested), appends a new compensating revision row, and emits &#x60;knowledge.updated&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: knowledge, act: write}&#x60;). - Rolling back a &#x60;global_knowledge&#x60; entry additionally requires Casbin   &#x60;knowledge:admin&#x60; (&#x60;member&#x60; callers receive &#x60;403 forbidden&#x60;). 
  ///
  /// Parameters:
  /// * [entryId] - ULID of the knowledge entry to roll back.
  /// * [undoKnowledgeEntryRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KnowledgeEntry] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KnowledgeEntry>> undoKnowledgeEntry({ 
    required String entryId,
    required UndoKnowledgeEntryRequest undoKnowledgeEntryRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/knowledge/{entryId}/undo'.replaceAll('{' r'entryId' '}', Uri.encodeComponent(entryId.toString()),);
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
      _bodyData = jsonEncode(undoKnowledgeEntryRequest);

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

    KnowledgeEntry? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KnowledgeEntry, KnowledgeEntry>(rawData, 'KnowledgeEntry', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KnowledgeEntry>(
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
