//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/blob.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/storage_category.dart';
import 'package:hugo_api/src/model/storage_tier.dart';

class BlobsApi {

  final Dio _dio;

  const BlobsApi(this._dio);

  /// Create blob upload
  /// Initiates a content-addressed blob upload or finalizes a completed upload scoped strictly to the authenticated caller&#39;s tenant account.  - **Deduplication (&#x60;finalize&#x60; omitted or &#x60;false&#x60;)**: if &#x60;sha256&#x60; already   exists for the caller&#39;s tenant, returns &#x60;200 OK&#x60; with &#x60;exists: true&#x60; and   omits &#x60;upload_url&#x60; and &#x60;download_url&#x60; (no URL is issued). Otherwise   returns &#x60;200 OK&#x60; with &#x60;exists: false&#x60; and a short-lived pre-signed &#x60;PUT&#x60;   URL targeting &#x60;accounts/&lt;account_id&gt;/blobs/&lt;sha256&gt;&#x60;. - **Finalization (&#x60;finalize: true&#x60;)**: streams and hashes the uploaded   object in object storage, rejects digest mismatches with &#x60;422   validation_failed&#x60; (removing the corrupt object), records metadata in   &#x60;blobs&#x60;, marks CR-009 &#x60;cloud_synced: true&#x60; (defaulting &#x60;storage_tier&#x60; to   &#x60;cloud&#x60;), and emits an idempotent CR-012 &#x60;usage_ledger&#x60; storage upload   row (&#x60;storage:&lt;account_id&gt;:&lt;sha256&gt;:upload&#x60;) plus &#x60;hugo.usage.storage_bytes&#x60;. - Enforced by Casbin (&#x60;x-authz: {obj: blob, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [requestBody] - Blob upload initiate or finalize payload (`sha256` required 64-char lowercase hex; optional `size`, `content_type`, `finalize`, `storage_tier` (`cloud|host|local_cache`, default `cloud`), `category` (`artifacts|recordings|browser_cache|skill_venvs|offline_db|logs_temp`, default `artifacts`), `pinned`, `device_id`, `bot_id`, `run_id`). 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Blob] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Blob>> createBlobUpload({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/blobs/uploads';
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

    Blob? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Blob, Blob>(rawData, 'Blob', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Blob>(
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

  /// Get blob
  /// Resolves a tenant-scoped blob by lowercase hex SHA-256 digest and issues a short-lived pre-signed GET URL for direct object storage download.  - By default (or when &#x60;redirect&#x3D;true&#x60;), responds with &#x60;302 Found&#x60; and a   &#x60;Location&#x60; header pointing to the short-lived signed GET URL along with   CR-009 storage tier headers. - When &#x60;redirect&#x3D;false&#x60; or &#x60;Accept: application/json&#x60; is requested   (without &#x60;redirect&#x3D;true&#x60;), responds with &#x60;200 OK&#x60; and the JSON &#x60;Blob&#x60;   document containing &#x60;download_url&#x60;, &#x60;download_expires_at&#x60;, and CR-009   storage tier metadata (&#x60;storage_tier&#x60;, &#x60;category&#x60;, &#x60;pinned&#x60;,   &#x60;cloud_synced&#x60;, &#x60;last_accessed_at&#x60;). - Updates &#x60;last_accessed_at&#x60; and emits an idempotent CR-012 storage egress   row (&#x60;storage:&lt;account_id&gt;:&lt;sha256&gt;:egress&#x60;) plus &#x60;hugo.usage.storage_bytes&#x60;. - Enforced by Casbin (&#x60;x-authz: {obj: blob, act: read}&#x60;). Cross-tenant or   missing digests always return &#x60;404 not_found&#x60; without leaking existence. 
  ///
  /// Parameters:
  /// * [sha] - Lowercase 64-character hex SHA-256 digest of the blob.
  /// * [redirect] - Set `true` to force a `302 Found` redirect to the signed GET URL, or `false` to return `200 OK` JSON metadata with `download_url`.
  /// * [deviceId] - Optional companion device ULID to resolve and refresh `storage_object_tiers.last_accessed_at`.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Blob] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Blob>> getBlob({ 
    required String sha,
    bool? redirect,
    String? deviceId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/blobs/{sha}'.replaceAll('{' r'sha' '}', Uri.encodeComponent(sha.toString()),);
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
      if (redirect != null) r'redirect': redirect,
      if (deviceId != null) r'device_id': deviceId,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    Blob? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Blob, Blob>(rawData, 'Blob', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Blob>(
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
