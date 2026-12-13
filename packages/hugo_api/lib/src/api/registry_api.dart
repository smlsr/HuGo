//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/registry_listing.dart';
import 'package:hugo_api/src/model/registry_plugin.dart';
import 'package:hugo_api/src/model/search_registry200_response.dart';

class RegistryApi {

  final Dio _dio;

  const RegistryApi(this._dio);

  /// Add publisher key
  /// Registers a new Ed25519 signing public key for &#x60;publisherId&#x60; or revokes an existing key belonging to &#x60;publisherId&#x60;.  - Supply &#x60;public_key&#x60; (PKIX PEM, base64, or 64-char hex Ed25519 public   key) to add a signing key; duplicate active keys return &#x60;409 conflict&#x60;. - Supply &#x60;action: \&quot;revoke\&quot;&#x60; with &#x60;key_id&#x60; (or &#x60;revoke_key_id&#x60;) to revoke   an existing key so future publishes signed by it fail with &#x60;422   bad_signature&#x60;. - Addressing another tenant&#39;s &#x60;publisherId&#x60; returns &#x60;404 not_found&#x60;   without leaking existence (unless platform-authorized via Casbin). - Safe to retry with &#x60;Idempotency-Key&#x60;. - Enforced by Casbin (&#x60;x-authz: {obj: registry, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [publisherId] - Publisher ULID whose signing keys are managed.
  /// * [requestBody] - Publisher key add or revoke payload: for adding a key provide `public_key` (Ed25519 public key in PKIX PEM, base64, or 64-char hex); for revoking a key provide `action: \"revoke\"` with `key_id` (or `revoke_key_id`). 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [RegistryPlugin] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<RegistryPlugin>> addPublisherKey({ 
    required String publisherId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/registry/publishers/{publisherId}/keys'.replaceAll('{' r'publisherId' '}', Uri.encodeComponent(publisherId.toString()),);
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

    RegistryPlugin? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<RegistryPlugin, RegistryPlugin>(rawData, 'RegistryPlugin', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<RegistryPlugin>(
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

  /// Claim publisher
  /// Claims a unique lowercase publisher namespace for the caller&#39;s tenant account and optionally verifies DNS domain ownership via a TXT record at &#x60;_hugo-publisher.&lt;domain&gt;&#x60; carrying &#x60;hugo-publisher-verify&#x3D;&lt;token&gt;&#x60;.  - Claiming a namespace already owned by another account returns &#x60;409   conflict&#x60;. - Re-calling for the account&#39;s own publisher with &#x60;domain&#x60; checks DNS TXT   and marks &#x60;verified: true&#x60; once the matching TXT record is observed   (returning &#x60;verification_txt_host&#x60; and &#x60;verification_txt_value&#x60; when   pending, or &#x60;422 validation_failed&#x60; if &#x60;verify_domain: true&#x60; fails). - Safe to retry with &#x60;Idempotency-Key&#x60;. - Enforced by Casbin (&#x60;x-authz: {obj: registry, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [requestBody] - Publisher claim / domain-verification payload: `namespace` (required on initial claim; 2–63 lowercase ASCII letters, digits, and hyphens), optional `domain` (DNS domain to verify via `_hugo-publisher.<domain>` TXT), and optional `verify_domain` (boolean; when `true`, fails with `422` if the expected DNS TXT record is not yet present). 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [RegistryPlugin] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<RegistryPlugin>> claimPublisher({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/registry/publishers';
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

    RegistryPlugin? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<RegistryPlugin, RegistryPlugin>(rawData, 'RegistryPlugin', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<RegistryPlugin>(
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

  /// Get my publisher
  /// Returns the authenticated caller account&#39;s claimed publisher profile, domain verification status, and registered Ed25519 signing keys.  - Returns &#x60;404 not_found&#x60; when the caller&#39;s account has not yet claimed a   publisher namespace. - Enforced by Casbin (&#x60;x-authz: {obj: registry, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [RegistryPlugin] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<RegistryPlugin>> getMyPublisher({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/registry/publishers/me';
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

    RegistryPlugin? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<RegistryPlugin, RegistryPlugin>(rawData, 'RegistryPlugin', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<RegistryPlugin>(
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

  /// Get registry plugin
  /// Returns metadata, publisher verification badge, latest active release digest/blob reference, and version summaries for one registry plugin.  - Accepts either a percent-encoded &#x60;&lt;namespace&gt;/&lt;plugin&gt;&#x60; name (for   example &#x60;acme%2Facme-crm&#x60;) or an unambiguous bare plugin slug. - Private listings belonging to another tenant always return &#x60;404   not_found&#x60; without leaking existence. - Enforced by Casbin (&#x60;x-authz: {obj: registry, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [name] - Canonical plugin name (`<namespace>/<plugin>`, URL-encoded when containing `/`) or unambiguous plugin slug.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [RegistryPlugin] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<RegistryPlugin>> getRegistryPlugin({ 
    required String name,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/registry/plugins/{name}'.replaceAll('{' r'name' '}', Uri.encodeComponent(name.toString()),);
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

    RegistryPlugin? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<RegistryPlugin, RegistryPlugin>(rawData, 'RegistryPlugin', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<RegistryPlugin>(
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

  /// List registry versions
  /// Lists published versions for one registry plugin with cursor pagination, including canonical bundle digests, Ed25519 signatures, content-addressed blob digests, declared permissions, monetization price hook, and revocation timestamps.  - Revoked versions omit &#x60;download_url&#x60; and set &#x60;revoked: true&#x60; with   &#x60;revoked_at&#x60;. - Pass &#x60;include_revoked&#x3D;false&#x60; to omit revoked releases. - Enforced by Casbin (&#x60;x-authz: {obj: registry, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [name] - Canonical plugin name (`<namespace>/<plugin>`, URL-encoded when containing `/`) or unambiguous plugin slug.
  /// * [cursor] 
  /// * [limit] 
  /// * [includeRevoked] - When `false`, excludes revoked versions from the listing (defaults to `true`).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [SearchRegistry200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<SearchRegistry200Response>> listRegistryVersions({ 
    required String name,
    String? cursor,
    int? limit = 50,
    bool? includeRevoked,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/registry/plugins/{name}/versions'.replaceAll('{' r'name' '}', Uri.encodeComponent(name.toString()),);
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
      if (includeRevoked != null) r'include_revoked': includeRevoked,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    SearchRegistry200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<SearchRegistry200Response, SearchRegistry200Response>(rawData, 'SearchRegistry200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<SearchRegistry200Response>(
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

  /// Publish plugin
  /// Validates a &#x60;.hugoplugin&#x60; (&#x60;tar.zst&#x60;) bundle, verifies its Ed25519 signature against the caller publisher&#39;s active (non-revoked) signing keys, stores the archive blob by SHA-256 digest in object storage, and atomically records &#x60;registry_plugins&#x60; and &#x60;registry_versions&#x60;.  - Supply either inline base64 &#x60;bundle&#x60; / &#x60;bundle_base64&#x60; bytes (route body   limit 32 MiB to accommodate 20 MiB &#x60;.hugoplugin&#x60; archives) or a   pre-uploaded &#x60;blob_sha&#x60; from the caller account&#39;s blob store. - Signatures that fail verification, use a revoked key, or belong to a   different key return &#x60;422 Unprocessable Entity&#x60; with &#x60;code:   \&quot;bad_signature\&quot;&#x60; and persist neither blob nor database rows. - Re-publishing an already existing &#x60;(name, version)&#x60; returns &#x60;409   conflict&#x60; (safe retry with &#x60;Idempotency-Key&#x60; replays the original 200). - Publishing a bundle whose canonical SHA-256 digest is already claimed by   a different plugin or has been revoked returns &#x60;409 digest_conflict&#x60;. - Enforced by Casbin (&#x60;x-authz: {obj: registry, act: write}&#x60;). Publishing   to or modifying &#x60;first_party&#x60; or &#x60;featured&#x60; listings requires   platform-level &#x60;registry:admin&#x60;; promoting an existing &#x60;private&#x60; plugin   to a public listing requires tenant &#x60;registry:admin&#x60;. - CLI publish aliases &#x60;publisher&#x60; / &#x60;publisher_id&#x60;, &#x60;bundle_base64&#x60;, and   &#x60;listing&#x60; values &#x60;public&#x60; (&#x60;community&#x60;) and &#x60;unlisted&#x60; (&#x60;private&#x60;) are   accepted seamlessly. 
  ///
  /// Parameters:
  /// * [requestBody] - Plugin publish payload: `signature` (required Ed25519 signature over the canonical bundle digest as base64, hex, or JSON `SignatureEnvelope`), plus either `bundle` (base64 `.hugoplugin` tar.zst archive) or `blob_sha` (64-char hex SHA-256 of an uploaded blob); optional `namespace`, `listing` (`community|private|first_party|featured`, default `community`), `price_micros` (>= 0), `description`, `keywords`. 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [RegistryPlugin] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<RegistryPlugin>> publishPlugin({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/registry/publish';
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

    RegistryPlugin? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<RegistryPlugin, RegistryPlugin>(rawData, 'RegistryPlugin', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<RegistryPlugin>(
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

  /// Revoke registry version
  /// Marks one published plugin version digest as revoked so fresh installs are refused and existing installations disable the plugin on next sync.  - Idempotent: revoking an already-revoked version returns &#x60;200 OK&#x60;   preserving the original &#x60;revoked_at&#x60; timestamp; safe to retry with   &#x60;Idempotency-Key&#x60;. - Addressing another tenant&#39;s plugin returns &#x60;404 not_found&#x60; without   leaking existence unless the caller is platform-authorized via Casbin   &#x60;(*, registry, admin)&#x60;. - Publishes a &#x60;plugin.revoked&#x60; event on the cloud event bus when wired. - Enforced by Casbin (&#x60;x-authz: {obj: registry, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [name] - Canonical plugin name (`<namespace>/<plugin>`, URL-encoded when containing `/`) or unambiguous plugin slug.
  /// * [version] - SemVer 2.0.0 release version to revoke.
  /// * [requestBody] - Optional JSON object carrying a human-readable revocation `reason` (max 500 characters); `{}` is valid.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [RegistryPlugin] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<RegistryPlugin>> revokeRegistryVersion({ 
    required String name,
    required String version,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/registry/plugins/{name}/versions/{version}/revoke'.replaceAll('{' r'name' '}', Uri.encodeComponent(name.toString()),).replaceAll('{' r'version' '}', Uri.encodeComponent(version.toString()),);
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

    RegistryPlugin? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<RegistryPlugin, RegistryPlugin>(rawData, 'RegistryPlugin', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<RegistryPlugin>(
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

  /// Search registry
  /// Searches published plugin registry listings with cursor-based pagination.  - Returns public listings (&#x60;first_party&#x60;, &#x60;featured&#x60;, &#x60;community&#x60;) plus any   &#x60;private&#x60; listings owned by the caller&#39;s tenant account (never leaking   other tenants&#39; private listings). - Supports case-insensitive substring matching via &#x60;q&#x60; across plugin name,   description, keywords, and publisher namespace, plus optional &#x60;publisher&#x60;,   &#x60;listing&#x60;, and &#x60;keyword&#x60; filters. - Enforced by Casbin (&#x60;x-authz: {obj: registry, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [q] - Case-insensitive substring filter matched against plugin name, description, keywords, and publisher namespace.
  /// * [publisher] - Filter results to a single publisher namespace (for example `acme`) or publisher ULID.
  /// * [listing] - Filter results by listing visibility/review tier (`first_party`, `featured`, `community`, or `private`).
  /// * [keyword] - Filter results to plugins declaring a matching case-insensitive keyword.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [SearchRegistry200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<SearchRegistry200Response>> searchRegistry({ 
    String? cursor,
    int? limit = 50,
    String? q,
    String? publisher,
    RegistryListing? listing,
    String? keyword,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/registry/plugins';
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
      if (q != null) r'q': q,
      if (publisher != null) r'publisher': publisher,
      if (listing != null) r'listing': listing,
      if (keyword != null) r'keyword': keyword,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    SearchRegistry200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<SearchRegistry200Response, SearchRegistry200Response>(rawData, 'SearchRegistry200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<SearchRegistry200Response>(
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
