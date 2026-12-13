//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/list_memory_files200_response.dart';
import 'package:hugo_api/src/model/list_memory_journal200_response.dart';
import 'package:hugo_api/src/model/memory_file.dart';
import 'package:hugo_api/src/model/problem.dart';

class MemoryApi {

  final Dio _dio;

  const MemoryApi(this._dio);

  /// Get shared memory
  /// Returns the authenticated tenant account&#39;s shared Markdown memory file (&#x60;shared/MEMORY.md&#x60;). When shared memory has not yet been written, returns an empty &#x60;rev: 0&#x60; stub ready for initial creation.  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: memory, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [MemoryFile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<MemoryFile>> getSharedMemory({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/memory/shared';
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

    MemoryFile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<MemoryFile, MemoryFile>(rawData, 'MemoryFile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<MemoryFile>(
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

  /// List memory files
  /// Returns a paginated list of Markdown memory files belonging to &#x60;botId&#x60; within the authenticated caller&#39;s tenant account (&#x60;docs/spec/DESIGN.md&#x60; §16, &#x60;API-MEMORY&#x60;).  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: memory, act: read}&#x60;). - Cross-tenant or unknown &#x60;botId&#x60; requests return &#x60;404 not_found&#x60; without   leaking existence. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID within the caller's tenant account.
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListMemoryFiles200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListMemoryFiles200Response>> listMemoryFiles({ 
    required String botId,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/memory'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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

    ListMemoryFiles200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListMemoryFiles200Response, ListMemoryFiles200Response>(rawData, 'ListMemoryFiles200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListMemoryFiles200Response>(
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

  /// List memory revision journal
  /// Returns paginated memory revision journal entries (&#x60;before&#x60;, &#x60;after&#x60;, &#x60;run_id&#x60;, &#x60;actor&#x60;, &#x60;created_at&#x60;) for &#x60;botId&#x60; in chronological ULID order for changelog inspection and one-click undo (&#x60;D-043&#x60;, &#x60;S18&#x60;).  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: knowledge, act: read}&#x60;). - Cross-tenant or unknown &#x60;botId&#x60; requests return &#x60;404 not_found&#x60; without   leaking existence. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID within the caller's tenant account.
  /// * [path] - Optional relative Markdown memory path filter (e.g. `MEMORY.md`, `SOUL.md`, `memory/notes.md`).
  /// * [runId] - Optional run ULID filter returning only revisions authored during that run.
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListMemoryJournal200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListMemoryJournal200Response>> listMemoryJournal({ 
    required String botId,
    String? path,
    String? runId,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/memory/journal'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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
      if (path != null) r'path': path,
      if (runId != null) r'run_id': runId,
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

    ListMemoryJournal200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListMemoryJournal200Response, ListMemoryJournal200Response>(rawData, 'ListMemoryJournal200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListMemoryJournal200Response>(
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

  /// Put shared memory
  /// Updates the authenticated tenant account&#39;s shared Markdown memory file (&#x60;shared/MEMORY.md&#x60;) using optimistic concurrency (&#x60;base_rev&#x60;), scrubs secrets before persistence, appends a &#x60;memory_journal&#x60; entry, and enqueues ordered &#x60;memory.shared.write&#x60; commands to active account devices.  Request body JSON fields: - &#x60;content&#x60; (string, required): Markdown body to store (max 1 MiB). - &#x60;base_rev&#x60; (integer &gt;&#x3D; 0, required): expected current revision (&#x60;0&#x60; to create). - &#x60;path&#x60; (string, optional): defaults to &#x60;shared/MEMORY.md&#x60;; if supplied must stay under &#x60;shared/&#x60;. 
  ///
  /// Parameters:
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [MemoryFile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<MemoryFile>> putSharedMemory({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/memory/shared';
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

    MemoryFile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<MemoryFile, MemoryFile>(rawData, 'MemoryFile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<MemoryFile>(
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

  /// Read memory file
  /// Reads one Markdown memory file for &#x60;botId&#x60; within the caller&#39;s tenant account. When &#x60;path&#x60; is omitted, defaults to &#x60;MEMORY.md&#x60; (returning an empty &#x60;rev: 0&#x60; stub if &#x60;MEMORY.md&#x60; has not yet been written for an owned bot; explicit non-existent paths return &#x60;404 not_found&#x60;).  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: memory, act: read}&#x60;). - Path traversal or disallowed paths return &#x60;400 path_escape&#x60; or   &#x60;422 validation_failed&#x60; with &#x60;pointer: /query/path&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID within the caller's tenant account.
  /// * [path] - Optional relative Markdown memory path (`MEMORY.md`, `SOUL.md`, `memory/<topic>.md`, `memory/log/YYYY-MM-DD.md`). Defaults to `MEMORY.md`.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [MemoryFile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<MemoryFile>> readMemoryFile({ 
    required String botId,
    String? path,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/memory/file'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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
      if (path != null) r'path': path,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    MemoryFile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<MemoryFile, MemoryFile>(rawData, 'MemoryFile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<MemoryFile>(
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

  /// Undo memory change
  /// Reverts the memory revision identified by &#x60;journal_id&#x60;, restoring the file&#39;s &#x60;before&#x60; content (or removing it with &#x60;rev: 0&#x60; when the journal entry created the file), appends a compensating &#x60;memory_journal&#x60; entry, and enqueues an ordered &#x60;memory.undo&#x60; command to the bot&#39;s device.  Request body JSON fields: - &#x60;journal_id&#x60; (string, required): ULID of the &#x60;memory_journal&#x60; entry to undo. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID within the caller's tenant account.
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [MemoryFile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<MemoryFile>> undoMemoryChange({ 
    required String botId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/memory/undo'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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

    MemoryFile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<MemoryFile, MemoryFile>(rawData, 'MemoryFile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<MemoryFile>(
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

  /// Write memory file
  /// Writes a bot Markdown memory file using optimistic concurrency (&#x60;base_rev&#x60;), scrubs secrets before persistence, appends a &#x60;memory_journal&#x60; entry, and enqueues an ordered &#x60;memory.write&#x60; command to the bot&#39;s device (&#x60;docs/spec/DOMAIN-FLOWS.md&#x60; F4).  Request body JSON fields: - &#x60;path&#x60; (string, required): canonical per-bot path (&#x60;MEMORY.md&#x60;, &#x60;SOUL.md&#x60;, &#x60;memory/&lt;topic&gt;.md&#x60;, &#x60;memory/log/YYYY-MM-DD.md&#x60;). - &#x60;content&#x60; (string, required): Markdown body to store (max 1 MiB). - &#x60;base_rev&#x60; (integer &gt;&#x3D; 0, required): expected current revision (&#x60;0&#x60; to create). - &#x60;run_id&#x60; (string, optional): originating run ULID recorded in &#x60;memory_journal&#x60;.  Stale &#x60;base_rev&#x60; returns &#x60;409 conflict&#x60; with &#x60;pointer: /base_rev&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID within the caller's tenant account.
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [MemoryFile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<MemoryFile>> writeMemoryFile({ 
    required String botId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/memory/file'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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

    MemoryFile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<MemoryFile, MemoryFile>(rawData, 'MemoryFile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<MemoryFile>(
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
