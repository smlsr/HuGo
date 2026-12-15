//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/pipeline_prompt_release.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/prompt_effective_slot.dart';
import 'package:hugo_api/src/model/prompt_override.dart';
import 'package:hugo_api/src/model/prompt_override_create_request.dart';
import 'package:hugo_api/src/model/prompt_override_list.dart';
import 'package:hugo_api/src/model/prompt_override_revert_request.dart';
import 'package:hugo_api/src/model/prompt_override_revision_list.dart';
import 'package:hugo_api/src/model/prompt_override_status.dart';
import 'package:hugo_api/src/model/prompt_override_update_request.dart';
import 'package:hugo_api/src/model/prompt_preview_request.dart';
import 'package:hugo_api/src/model/prompt_preview_response.dart';
import 'package:hugo_api/src/model/prompt_scope_kind.dart';
import 'package:hugo_api/src/model/prompt_slot_group.dart';
import 'package:hugo_api/src/model/prompt_slot_list.dart';
import 'package:hugo_api/src/model/prompt_stage.dart';
import 'package:hugo_api/src/model/run_prompt_pack.dart';

class PromptsApi {

  final Dio _dio;

  const PromptsApi(this._dio);

  /// Validate and activate a prompt override
  /// Re-validates the draft, writes the audit row first, then activates it (one active override per scope and slot), bumps the version, writes an immutable revision and emits &#x60;prompt.override.changed&#x60; (synced to &#x60;hugod&#x60;). 
  ///
  /// Parameters:
  /// * [overrideId] - Prompt override ULID.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PromptOverride] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PromptOverride>> activatePromptOverride({ 
    required String overrideId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/prompt-overrides/{overrideId}/activate'.replaceAll('{' r'overrideId' '}', Uri.encodeComponent(overrideId.toString()),);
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
      validateStatus: validateStatus,
    );

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    PromptOverride? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PromptOverride, PromptOverride>(rawData, 'PromptOverride', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PromptOverride>(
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

  /// Archive a prompt override
  /// Archives the override; the slot falls back to the layers above it. Archiving an &#x60;account&#x60;-level override or an override on a locked slot additionally requires &#x60;prompt:admin&#x60; (second enforcer check). 
  ///
  /// Parameters:
  /// * [overrideId] - Prompt override ULID.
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
  Future<Response<void>> archivePromptOverride({ 
    required String overrideId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/prompt-overrides/{overrideId}'.replaceAll('{' r'overrideId' '}', Uri.encodeComponent(overrideId.toString()),);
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

  /// Create a draft prompt override
  /// Creates a &#x60;draft&#x60; override for one slot at one level. &#x60;account&#x60;-level drafts and appends to locked slots also need &#x60;prompt:admin&#x60; (second enforcer check). Templates are Go &#x60;text/template&#x60; with &#x60;missingkey&#x3D;error&#x60;, the allowlisted function map and only the slot&#39;s variables; unknown variables, raw untrusted variables, secrets, &#x60;replace&#x60;/&#x60;disable&#x60; on locked slots, and renders over the slot&#39;s &#x60;max_bytes&#x60; fail with &#x60;422 validation_failed&#x60;. 
  ///
  /// Parameters:
  /// * [promptOverrideCreateRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PromptOverride] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PromptOverride>> createPromptOverride({ 
    required PromptOverrideCreateRequest promptOverrideCreateRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/prompt-overrides';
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
      _bodyData = jsonEncode(promptOverrideCreateRequest);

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

    PromptOverride? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PromptOverride, PromptOverride>(rawData, 'PromptOverride', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PromptOverride>(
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

  /// Get the resolved override chain of a slot
  /// Resolves one slot for a run context (platform -&gt; account -&gt; bot -&gt; channel|board -&gt; routine -&gt; task) and returns each layer with its mode and version plus the merged template (unrendered). 
  ///
  /// Parameters:
  /// * [slotId] - Prompt slot id from the catalog (`docs/spec/PROMPTS.md`).
  /// * [botId] - Bot ULID.
  /// * [boardId] - Board ULID scope.
  /// * [channelId] - Legacy live channel ULID scope.
  /// * [routineId] - Routine ULID scope.
  /// * [taskSlug] - Named task slug.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PromptEffectiveSlot] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PromptEffectiveSlot>> getEffectivePromptSlot({ 
    required String slotId,
    String? botId,
    String? boardId,
    String? channelId,
    String? routineId,
    String? taskSlug,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/prompt-slots/{slotId}/effective'.replaceAll('{' r'slotId' '}', Uri.encodeComponent(slotId.toString()),);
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
      if (botId != null) r'bot_id': botId,
      if (boardId != null) r'board_id': boardId,
      if (channelId != null) r'channel_id': channelId,
      if (routineId != null) r'routine_id': routineId,
      if (taskSlug != null) r'task_slug': taskSlug,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    PromptEffectiveSlot? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PromptEffectiveSlot, PromptEffectiveSlot>(rawData, 'PromptEffectiveSlot', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PromptEffectiveSlot>(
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

  /// Fetch latest versioned platform pipeline &amp; prompts for member/node/companion sync
  /// Authenticated sync endpoint polled by members, companions, and &#x60;hugod&#x60; bot server nodes to keep their cached execution pipeline configuration and multi-stage prompt templates up to date (CR-035).  - Supports conditional sync via &#x60;since_version&#x60; query parameter or   &#x60;If-None-Match&#x60; ETag header, returning &#x60;304 Not Modified&#x60; when the   caller already holds the latest version. - Emits &#x60;ETag&#x60; (&#x60;\&quot;v&lt;version&gt;-&lt;sha256[:16]&gt;\&quot;&#x60;) and &#x60;X-Hugo-Pipeline-Version&#x60;. - Enforced by Casbin (&#x60;x-authz: {obj: self, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [sinceVersion] - Caller's currently cached release version; returns `304 Not Modified` when already at or ahead of the latest version.
  /// * [ifNoneMatch] - Optional ETag from a prior response for conditional `304 Not Modified` checks.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PipelinePromptRelease] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PipelinePromptRelease>> getLatestRuntimePipelinePrompts({ 
    int? sinceVersion,
    String? ifNoneMatch,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/runtime/pipeline-prompts/latest';
    final _options = Options(
      method: r'GET',
      headers: <String, dynamic>{
        if (ifNoneMatch != null) r'If-None-Match': ifNoneMatch,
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
      if (sinceVersion != null) r'since_version': sinceVersion,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    PipelinePromptRelease? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PipelinePromptRelease, PipelinePromptRelease>(rawData, 'PipelinePromptRelease', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PipelinePromptRelease>(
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

  /// Get a prompt override
  /// Returns one override. 
  ///
  /// Parameters:
  /// * [overrideId] - Prompt override ULID.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PromptOverride] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PromptOverride>> getPromptOverride({ 
    required String overrideId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/prompt-overrides/{overrideId}'.replaceAll('{' r'overrideId' '}', Uri.encodeComponent(overrideId.toString()),);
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

    PromptOverride? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PromptOverride, PromptOverride>(rawData, 'PromptOverride', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PromptOverride>(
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

  /// Get the prompt pack a run used
  /// Returns the redacted prompt pack as sent: per-slot layers, versions, checksums and sizes (from &#x60;prompt_renders&#x60;, re-rendered at the pinned versions on request), pipeline stage outcomes and side-call outcomes (&#x60;ok&#x60;, &#x60;skipped&#x60;, &#x60;fallback&#x60;, &#x60;repaired&#x60;, &#x60;failed&#x60;, &#x60;circuit_open&#x60;, &#x60;budget_exhausted&#x60;). &#x60;runs.prompt_pack_sha&#x60; identifies the pack. 
  ///
  /// Parameters:
  /// * [runId] - Run ULID.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [RunPromptPack] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<RunPromptPack>> getRunPromptPack({ 
    required String runId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/runs/{runId}/prompt-pack'.replaceAll('{' r'runId' '}', Uri.encodeComponent(runId.toString()),);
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

    RunPromptPack? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<RunPromptPack, RunPromptPack>(rawData, 'RunPromptPack', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<RunPromptPack>(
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

  /// List prompt override revisions
  /// Lists the immutable revisions of an override, newest first. 
  ///
  /// Parameters:
  /// * [overrideId] - Prompt override ULID.
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PromptOverrideRevisionList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PromptOverrideRevisionList>> listPromptOverrideRevisions({ 
    required String overrideId,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/prompt-overrides/{overrideId}/revisions'.replaceAll('{' r'overrideId' '}', Uri.encodeComponent(overrideId.toString()),);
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

    PromptOverrideRevisionList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PromptOverrideRevisionList, PromptOverrideRevisionList>(rawData, 'PromptOverrideRevisionList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PromptOverrideRevisionList>(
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

  /// List prompt overrides
  /// Lists the account&#39;s prompt overrides across levels (platform rows through the platform API). 
  ///
  /// Parameters:
  /// * [scopeKind] - Filter by override level.
  /// * [scopeId] - Filter by scope id (bot, board, channel, routine ULID or task slug).
  /// * [slotId] - Filter by slot id.
  /// * [status] - Filter by override status.
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PromptOverrideList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PromptOverrideList>> listPromptOverrides({ 
    PromptScopeKind? scopeKind,
    String? scopeId,
    String? slotId,
    PromptOverrideStatus? status,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/prompt-overrides';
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
      if (scopeKind != null) r'scope_kind': scopeKind,
      if (scopeId != null) r'scope_id': scopeId,
      if (slotId != null) r'slot_id': slotId,
      if (status != null) r'status': status,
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

    PromptOverrideList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PromptOverrideList, PromptOverrideList>(rawData, 'PromptOverrideList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PromptOverrideList>(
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

  /// List the prompt slot catalog
  /// Returns the code-defined prompt slot catalog (&#x60;docs/spec/PROMPTS.md&#x60;, &#x60;D-077&#x60;): for each slot its pipeline stage, group, placement (&#x60;system_stable&#x60;, &#x60;system_volatile&#x60;, &#x60;user_prefix&#x60;, &#x60;user_suffix&#x60;, &#x60;side_system&#x60;, &#x60;side_user&#x60;), order, model role, the levels allowed to override it, whether it is locked, its whitelisted variables with trust (untrusted variables can only render through &#x60;{{fence}}&#x60;), the strict JSON output schema of side-call slots, and the shipped default template. 
  ///
  /// Parameters:
  /// * [stage] - Filter by pipeline stage.
  /// * [group] - Filter by slot group.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PromptSlotList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PromptSlotList>> listPromptSlots({ 
    PromptStage? stage,
    PromptSlotGroup? group,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/prompt-slots';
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
      if (stage != null) r'stage': stage,
      if (group != null) r'group': group,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    PromptSlotList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PromptSlotList, PromptSlotList>(rawData, 'PromptSlotList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PromptSlotList>(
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

  /// Preview the assembled prompt pack
  /// Renders every enabled slot for a scenario (&#x60;chat&#x60;, &#x60;channel&#x60;, &#x60;board&#x60;, &#x60;direct_message&#x60;, &#x60;routine&#x60;, &#x60;check_back&#x60;, &#x60;webhook&#x60;, &#x60;assignment&#x60;) using either a specific workspace bot (&#x60;bot_id&#x60; ULID) or generic default assistant context when &#x60;bot_id&#x60; is omitted, empty, or &#x60;\&quot;generic\&quot;&#x60;, optionally including draft overrides, with layer provenance, token estimates, truncation and redaction counts and the would-be &#x60;pack_sha&#x60;. Secrets render as &#x60;[secret:&lt;name&gt;]&#x60;; no model is called and nothing is persisted. 
  ///
  /// Parameters:
  /// * [promptPreviewRequest] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PromptPreviewResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PromptPreviewResponse>> previewPromptAssembly({ 
    required PromptPreviewRequest promptPreviewRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/prompt-preview';
    final _options = Options(
      method: r'POST',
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
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(promptPreviewRequest);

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

    PromptPreviewResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PromptPreviewResponse, PromptPreviewResponse>(rawData, 'PromptPreviewResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PromptPreviewResponse>(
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

  /// Revert a prompt override to an earlier revision
  /// Activates a copy of an earlier revision as a new version. 
  ///
  /// Parameters:
  /// * [overrideId] - Prompt override ULID.
  /// * [promptOverrideRevertRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PromptOverride] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PromptOverride>> revertPromptOverride({ 
    required String overrideId,
    required PromptOverrideRevertRequest promptOverrideRevertRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/prompt-overrides/{overrideId}/revert'.replaceAll('{' r'overrideId' '}', Uri.encodeComponent(overrideId.toString()),);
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
      _bodyData = jsonEncode(promptOverrideRevertRequest);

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

    PromptOverride? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PromptOverride, PromptOverride>(rawData, 'PromptOverride', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PromptOverride>(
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

  /// Edit a draft prompt override
  /// Edits a &#x60;draft&#x60; override (active overrides change only through a new draft and activate). 
  ///
  /// Parameters:
  /// * [overrideId] - Prompt override ULID.
  /// * [promptOverrideUpdateRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PromptOverride] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PromptOverride>> updatePromptOverride({ 
    required String overrideId,
    required PromptOverrideUpdateRequest promptOverrideUpdateRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/prompt-overrides/{overrideId}'.replaceAll('{' r'overrideId' '}', Uri.encodeComponent(overrideId.toString()),);
    final _options = Options(
      method: r'PATCH',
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
      _bodyData = jsonEncode(promptOverrideUpdateRequest);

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

    PromptOverride? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PromptOverride, PromptOverride>(rawData, 'PromptOverride', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PromptOverride>(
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
