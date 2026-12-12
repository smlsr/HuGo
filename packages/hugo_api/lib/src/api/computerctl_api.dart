//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/computer_browser_restart_response.dart';
import 'package:hugo_api/src/model/computer_file_content.dart';
import 'package:hugo_api/src/model/computer_file_write_response.dart';
import 'package:hugo_api/src/model/computer_process_kill_response.dart';
import 'package:hugo_api/src/model/kill_computer_process_request.dart';
import 'package:hugo_api/src/model/list_computer_files200_response.dart';
import 'package:hugo_api/src/model/list_computer_processes200_response.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/restart_computer_browser_request.dart';
import 'package:hugo_api/src/model/write_computer_file_request.dart';

class ComputerctlApi {

  final Dio _dio;

  const ComputerctlApi(this._dio);

  /// Kill computer process
  /// Sends a POSIX signal (&#x60;TERM&#x60;, &#x60;KILL&#x60;, &#x60;INT&#x60;, or &#x60;HUP&#x60;; default &#x60;TERM&#x60;) to a process running inside a companion computer and writes a hash-chained &#x60;audit_events&#x60; entry.  - Enforced by Casbin (&#x60;x-authz: {obj: computer, act: control}&#x60;). - Rejects PID 1 (container init) and invalid PIDs with &#x60;400&#x60;/&#x60;422&#x60;. - Supports &#x60;Idempotency-Key&#x60; replay/conflict protection. 
  ///
  /// Parameters:
  /// * [computerId] 
  /// * [pid] 
  /// * [killComputerProcessRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ComputerProcessKillResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ComputerProcessKillResponse>> killComputerProcess({ 
    required String computerId,
    required String pid,
    required KillComputerProcessRequest killComputerProcessRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers/{computerId}/processes/{pid}/kill'.replaceAll('{' r'computerId' '}', Uri.encodeComponent(computerId.toString()),).replaceAll('{' r'pid' '}', Uri.encodeComponent(pid.toString()),);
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
      _bodyData = jsonEncode(killComputerProcessRequest);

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

    ComputerProcessKillResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ComputerProcessKillResponse, ComputerProcessKillResponse>(rawData, 'ComputerProcessKillResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ComputerProcessKillResponse>(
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

  /// List computer files
  /// Lists files and directories inside a companion computer&#39;s confined home directory (&#x60;/home/hugo&#x60;) with cursor pagination. Reaches the companion over its own tunnel even when the local host is offline.  - Enforced by Casbin (&#x60;x-authz: {obj: computer, act: control}&#x60;). - Rejects path traversal outside &#x60;/home/hugo&#x60; with &#x60;400 path_escape&#x60;. 
  ///
  /// Parameters:
  /// * [computerId] 
  /// * [path] - Directory path relative to `/home/hugo` (defaults to `.`).
  /// * [recursive] - When true, recursively traverses subdirectories under `path`.
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListComputerFiles200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListComputerFiles200Response>> listComputerFiles({ 
    required String computerId,
    String? path,
    bool? recursive,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers/{computerId}/files'.replaceAll('{' r'computerId' '}', Uri.encodeComponent(computerId.toString()),);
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
      if (recursive != null) r'recursive': recursive,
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

    ListComputerFiles200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListComputerFiles200Response, ListComputerFiles200Response>(rawData, 'ListComputerFiles200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListComputerFiles200Response>(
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

  /// List computer processes
  /// Lists active OS processes inside a companion computer with cursor pagination, reaching the companion over its own tunnel even when the local host is offline.  - Enforced by Casbin (&#x60;x-authz: {obj: computer, act: control}&#x60;). 
  ///
  /// Parameters:
  /// * [computerId] 
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListComputerProcesses200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListComputerProcesses200Response>> listComputerProcesses({ 
    required String computerId,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers/{computerId}/processes'.replaceAll('{' r'computerId' '}', Uri.encodeComponent(computerId.toString()),);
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

    ListComputerProcesses200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListComputerProcesses200Response, ListComputerProcesses200Response>(rawData, 'ListComputerProcesses200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListComputerProcesses200Response>(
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

  /// Open computer screen
  /// Upgrades to a WebSocket bridging a companion computer&#39;s live screen stream with separate revocable &#x60;view&#x60; and &#x60;control&#x60; capabilities over the companion&#39;s tunnel (reachable even when the local host is offline).  - HTTP upgrade requires Casbin &#x60;computer:read&#x60; (&#x60;owner&#x60;, &#x60;admin&#x60;, &#x60;member&#x60;,   and &#x60;viewer&#x60; may open the screen). - Interactive control (&#x60;input&#x60; and &#x60;takeover&#x60;) additionally requires   Casbin &#x60;computer:control&#x60; AND an authenticated human session principal   (bot, API-key, device, and untrusted callers are refused takeover). - Callers lacking &#x60;computer:control&#x60; (such as &#x60;viewer&#x60;) receive a   view-only session; any input frame sent on the socket is dropped with   &#x60;{\&quot;type\&quot;:\&quot;error\&quot;,\&quot;code\&quot;:\&quot;forbidden\&quot;}&#x60; and audited. - Control and takeover sessions record hash-chained start and end audit   rows attributed strictly to the authenticated human principal. 
  ///
  /// Parameters:
  /// * [computerId] 
  /// * [capability] - Requested screen capability (`view` or `control`). Downgraded to `view` unless Casbin allows `computer:control` and the caller is a human session.
  /// * [botId] - Optional bot identifier for single-controller takeover lease fencing.
  /// * [mode] - Screen source mode (`desktop` or `browser`).
  /// * [fps] - Target frames per second (1-30).
  /// * [quality] - Target JPEG/WebP quality (10-100).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> openComputerScreen({ 
    required String computerId,
    String? capability,
    String? botId,
    String? mode,
    int? fps,
    int? quality,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers/{computerId}/screen'.replaceAll('{' r'computerId' '}', Uri.encodeComponent(computerId.toString()),);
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
      if (capability != null) r'capability': capability,
      if (botId != null) r'bot_id': botId,
      if (mode != null) r'mode': mode,
      if (fps != null) r'fps': fps,
      if (quality != null) r'quality': quality,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    return _response;
  }

  /// Open computer terminal
  /// Upgrades to a WebSocket interactive PTY session on the companion computer over the companion&#39;s own tunnel (reachable even when the local host is offline).  - Enforced by Casbin (&#x60;x-authz: {obj: computer, act: control}&#x60;). - Derives session actor strictly from the authenticated caller principal   and writes hash-chained &#x60;pty.session.start&#x60; and &#x60;pty.session.end&#x60; audit   rows without ever logging raw terminal input or output. 
  ///
  /// Parameters:
  /// * [computerId] 
  /// * [cwd] - Optional starting working directory inside `/home/hugo`.
  /// * [cols] - Initial terminal width in columns (1-1000, default 80).
  /// * [rows] - Initial terminal height in rows (1-1000, default 24).
  /// * [botId] - Optional bot identifier for audit correlation.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> openComputerTerminal({ 
    required String computerId,
    String? cwd,
    int? cols,
    int? rows,
    String? botId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers/{computerId}/terminal'.replaceAll('{' r'computerId' '}', Uri.encodeComponent(computerId.toString()),);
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
      if (cwd != null) r'cwd': cwd,
      if (cols != null) r'cols': cols,
      if (rows != null) r'rows': rows,
      if (botId != null) r'bot_id': botId,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    return _response;
  }

  /// Read computer file
  /// Reads a file from a companion computer&#39;s confined home directory (&#x60;/home/hugo&#x60;), supporting optional byte &#x60;offset&#x60;, &#x60;limit&#x60;, and &#x60;encoding&#x60; (&#x60;utf8&#x60; or &#x60;base64&#x60;). File content is never logged.  - Enforced by Casbin (&#x60;x-authz: {obj: computer, act: control}&#x60;). - Rejects path traversal outside &#x60;/home/hugo&#x60; with &#x60;400 path_escape&#x60;. 
  ///
  /// Parameters:
  /// * [computerId] 
  /// * [path] - File path relative to `/home/hugo`.
  /// * [offset] - Non-negative byte offset to start reading from.
  /// * [limit] - Maximum bytes to read (capped by the box 100 MB limit).
  /// * [encoding] - Requested response content encoding (`utf8` or `base64`).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ComputerFileContent] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ComputerFileContent>> readComputerFile({ 
    required String computerId,
    String? path,
    int? offset,
    int? limit,
    String? encoding,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers/{computerId}/files/content'.replaceAll('{' r'computerId' '}', Uri.encodeComponent(computerId.toString()),);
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
      if (offset != null) r'offset': offset,
      if (limit != null) r'limit': limit,
      if (encoding != null) r'encoding': encoding,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    ComputerFileContent? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ComputerFileContent, ComputerFileContent>(rawData, 'ComputerFileContent', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ComputerFileContent>(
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

  /// Restart computer browser
  /// Restarts the managed Chrome process inside a companion computer while preserving its persistent user profile and logged-in sessions. Reaches the companion over its own tunnel even when the bot&#39;s local host is offline.  - Enforced by Casbin (&#x60;x-authz: {obj: computer, act: control}&#x60;). - Supports &#x60;Idempotency-Key&#x60; replay/conflict protection. - Records a hash-chained &#x60;audit_events&#x60; entry and emits &#x60;computer.browser_restarted&#x60;. 
  ///
  /// Parameters:
  /// * [computerId] 
  /// * [restartComputerBrowserRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ComputerBrowserRestartResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ComputerBrowserRestartResponse>> restartComputerBrowser({ 
    required String computerId,
    required RestartComputerBrowserRequest restartComputerBrowserRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers/{computerId}/restart-browser'.replaceAll('{' r'computerId' '}', Uri.encodeComponent(computerId.toString()),);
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
      _bodyData = jsonEncode(restartComputerBrowserRequest);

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

    ComputerBrowserRestartResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ComputerBrowserRestartResponse, ComputerBrowserRestartResponse>(rawData, 'ComputerBrowserRestartResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ComputerBrowserRestartResponse>(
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

  /// Write computer file
  /// Writes a file into a companion computer&#39;s confined home directory (&#x60;/home/hugo&#x60;), enforcing the 100 MB cap, rejecting path/symlink escapes, and recording a hash-chained &#x60;audit_events&#x60; entry without logging file contents.  - Enforced by Casbin (&#x60;x-authz: {obj: computer, act: control}&#x60;). - Supports &#x60;Idempotency-Key&#x60; replay/conflict protection. 
  ///
  /// Parameters:
  /// * [computerId] 
  /// * [writeComputerFileRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ComputerFileWriteResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ComputerFileWriteResponse>> writeComputerFile({ 
    required String computerId,
    required WriteComputerFileRequest writeComputerFileRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers/{computerId}/files/content'.replaceAll('{' r'computerId' '}', Uri.encodeComponent(computerId.toString()),);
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
      _bodyData = jsonEncode(writeComputerFileRequest);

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

    ComputerFileWriteResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ComputerFileWriteResponse, ComputerFileWriteResponse>(rawData, 'ComputerFileWriteResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ComputerFileWriteResponse>(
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
