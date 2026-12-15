//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/client_platform.dart';
import 'package:hugo_api/src/model/client_version_policy.dart';
import 'package:hugo_api/src/model/create_jev_routing_profile_request.dart';
import 'package:hugo_api/src/model/create_platform_admin_request.dart';
import 'package:hugo_api/src/model/create_platform_plan_request.dart';
import 'package:hugo_api/src/model/create_platform_secret_request.dart';
import 'package:hugo_api/src/model/fleet_report.dart';
import 'package:hugo_api/src/model/jev_routing_profile.dart';
import 'package:hugo_api/src/model/jev_routing_profile_list_response.dart';
import 'package:hugo_api/src/model/known_directory_entry.dart';
import 'package:hugo_api/src/model/list_plans200_response.dart';
import 'package:hugo_api/src/model/pipeline_prompt_release.dart';
import 'package:hugo_api/src/model/pipeline_prompt_release_list_response.dart';
import 'package:hugo_api/src/model/plan.dart';
import 'package:hugo_api/src/model/platform_admin_list_response.dart';
import 'package:hugo_api/src/model/platform_admin_record.dart';
import 'package:hugo_api/src/model/platform_audit_event_export.dart';
import 'package:hugo_api/src/model/platform_audit_event_list.dart';
import 'package:hugo_api/src/model/platform_bifrost_config.dart';
import 'package:hugo_api/src/model/platform_bifrost_model_list.dart';
import 'package:hugo_api/src/model/platform_bifrost_overview.dart';
import 'package:hugo_api/src/model/platform_bifrost_provider.dart';
import 'package:hugo_api/src/model/platform_bifrost_provider_list_response.dart';
import 'package:hugo_api/src/model/platform_bifrost_status.dart';
import 'package:hugo_api/src/model/platform_config_validation_result.dart';
import 'package:hugo_api/src/model/platform_jev_overview.dart';
import 'package:hugo_api/src/model/platform_jev_settings.dart';
import 'package:hugo_api/src/model/platform_maintenance_state.dart';
import 'package:hugo_api/src/model/platform_onboarding_settings.dart';
import 'package:hugo_api/src/model/platform_onboarding_settings_update_request.dart';
import 'package:hugo_api/src/model/platform_org.dart';
import 'package:hugo_api/src/model/platform_org_create_request.dart';
import 'package:hugo_api/src/model/platform_org_list.dart';
import 'package:hugo_api/src/model/platform_org_update_request.dart';
import 'package:hugo_api/src/model/platform_otel_config.dart';
import 'package:hugo_api/src/model/platform_otel_status.dart';
import 'package:hugo_api/src/model/platform_plan.dart';
import 'package:hugo_api/src/model/platform_plan_list_response.dart';
import 'package:hugo_api/src/model/platform_secret_list_response.dart';
import 'package:hugo_api/src/model/platform_secret_metadata.dart';
import 'package:hugo_api/src/model/platform_token_policy.dart';
import 'package:hugo_api/src/model/platform_token_policy_list.dart';
import 'package:hugo_api/src/model/platform_token_policy_put_request.dart';
import 'package:hugo_api/src/model/platform_user.dart';
import 'package:hugo_api/src/model/platform_user_create_request.dart';
import 'package:hugo_api/src/model/platform_user_invite.dart';
import 'package:hugo_api/src/model/platform_user_invite_create_request.dart';
import 'package:hugo_api/src/model/platform_user_invite_list.dart';
import 'package:hugo_api/src/model/platform_user_invite_update_request.dart';
import 'package:hugo_api/src/model/platform_user_list.dart';
import 'package:hugo_api/src/model/platform_user_membership_assign_request.dart';
import 'package:hugo_api/src/model/platform_user_update_request.dart';
import 'package:hugo_api/src/model/price_list_entry.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/prompt_override.dart';
import 'package:hugo_api/src/model/prompt_override_list.dart';
import 'package:hugo_api/src/model/prompt_override_status.dart';
import 'package:hugo_api/src/model/prompt_override_update_request.dart';
import 'package:hugo_api/src/model/publish_pipeline_prompt_request.dart';
import 'package:hugo_api/src/model/put_client_version_policy_request.dart';
import 'package:hugo_api/src/model/put_known_directory_entry_request.dart';
import 'package:hugo_api/src/model/put_plan_request.dart';
import 'package:hugo_api/src/model/put_platform_bifrost_models_request.dart';
import 'package:hugo_api/src/model/put_platform_bifrost_provider_secret_request.dart';
import 'package:hugo_api/src/model/put_platform_jev_settings_request.dart';
import 'package:hugo_api/src/model/put_platform_maintenance_request.dart';
import 'package:hugo_api/src/model/put_price_list_entry_request.dart';
import 'package:hugo_api/src/model/restore_pipeline_prompt_request.dart';
import 'package:hugo_api/src/model/revoke_platform_secret_request.dart';
import 'package:hugo_api/src/model/rotate_platform_secret_request.dart';
import 'package:hugo_api/src/model/token_class.dart';
import 'package:hugo_api/src/model/update_jev_routing_profile_request.dart';
import 'package:hugo_api/src/model/update_platform_admin_request.dart';
import 'package:hugo_api/src/model/update_platform_plan_request.dart';

class PlatformApi {

  final Dio _dio;

  const PlatformApi(this._dio);

  /// Assign user to a Team/Org or revert to standalone Individual (Platform Admin)
  /// Assigns or moves a user into a Team/Org (&#x60;membership_type: member&#x60;) with a canonical role (&#x60;owner&#x60;, &#x60;admin&#x60;, &#x60;member&#x60;, &#x60;viewer&#x60;, &#x60;approver&#x60;), or removes them from shared Org memberships back to a standalone &#x60;individual&#x60; personal workspace (&#x60;membership_type: individual&#x60;), protecting against removing the last owner of an Org (&#x60;409 conflict&#x60;), syncing Casbin &#x60;g&#x60; policy, and writing immutable audit entries (&#x60;CR-030&#x60;). 
  ///
  /// Parameters:
  /// * [userId] - Target user ULID.
  /// * [platformUserMembershipAssignRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformUser] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformUser>> assignPlatformUserMembership({ 
    required String userId,
    required PlatformUserMembershipAssignRequest platformUserMembershipAssignRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/users/{userId}/membership'.replaceAll('{' r'userId' '}', Uri.encodeComponent(userId.toString()),);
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
      _bodyData = jsonEncode(platformUserMembershipAssignRequest);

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

    PlatformUser? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformUser, PlatformUser>(rawData, 'PlatformUser', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformUser>(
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

  /// Create or promote a Platform Admin
  /// Creates or promotes a Platform Admin backed by the canonical &#x60;operator&#x60; grant in Casbin domain &#x60;*&#x60;, recording an immutable platform admin audit row BEFORE applying the grant and reloading Casbin policy post-commit.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_admin, act: write}&#x60;). - Supports optional &#x60;Idempotency-Key&#x60; header deduplication. 
  ///
  /// Parameters:
  /// * [createPlatformAdminRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformAdminRecord] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformAdminRecord>> createPlatformAdmin({ 
    required CreatePlatformAdminRequest createPlatformAdminRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/admins';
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
      _bodyData = jsonEncode(createPlatformAdminRequest);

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

    PlatformAdminRecord? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformAdminRecord, PlatformAdminRecord>(rawData, 'PlatformAdminRecord', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformAdminRecord>(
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

  /// Create a Platform Default JEV routing profile
  /// Creates a Platform-scoped JEV routing profile available to Teams and Users.  - Enforced by Casbin (&#x60;x-authz: {obj: platform_jev, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [createJevRoutingProfileRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [JevRoutingProfile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<JevRoutingProfile>> createPlatformJevProfile({ 
    required CreateJevRoutingProfileRequest createJevRoutingProfileRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/jev/profiles';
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
      _bodyData = jsonEncode(createJevRoutingProfileRequest);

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

    JevRoutingProfile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<JevRoutingProfile, JevRoutingProfile>(rawData, 'JevRoutingProfile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<JevRoutingProfile>(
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

  /// Create a Team/Org (Platform Admin)
  /// Creates a new Team/Org (&#x60;kind: org&#x60; by default), optionally assigning an initial owner by &#x60;owner_user_id&#x60; or &#x60;owner_email&#x60;, syncing Casbin &#x60;g&#x60; policy, and writing an immutable &#x60;platform_admin_audit&#x60; record (&#x60;CR-030&#x60;). 
  ///
  /// Parameters:
  /// * [platformOrgCreateRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformOrg] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformOrg>> createPlatformOrg({ 
    required PlatformOrgCreateRequest platformOrgCreateRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/orgs';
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
      _bodyData = jsonEncode(platformOrgCreateRequest);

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

    PlatformOrg? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformOrg, PlatformOrg>(rawData, 'PlatformOrg', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformOrg>(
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

  /// Create a Platform subscription plan
  /// Creates a new global subscription plan (&#x60;plans&#x60;) with unique slug/code, human-readable display name, pricing, structured quotas, HuGo Inference eligibility, and default/public flags, writing a hash-chained &#x60;audit_events&#x60; row (&#x60;CR-033&#x60;). When &#x60;is_default: true&#x60;, clears &#x60;is_default&#x60; on any other plan of the same &#x60;kind&#x60;.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_plan, act: write}&#x60;). - Duplicate plan slugs return &#x60;409 Conflict&#x60;. - Supports &#x60;Idempotency-Key&#x60; header deduplication. 
  ///
  /// Parameters:
  /// * [createPlatformPlanRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformPlan] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformPlan>> createPlatformPlan({ 
    required CreatePlatformPlanRequest createPlatformPlanRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/plans';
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
      _bodyData = jsonEncode(createPlatformPlanRequest);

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

    PlatformPlan? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformPlan, PlatformPlan>(rawData, 'PlatformPlan', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformPlan>(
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

  /// Create or replace a Platform secret ref
  /// Creates or replaces a &#x60;platform_managed&#x60; secret in &#x60;platform_secrets&#x60; and appends a &#x60;platform_secret_versions&#x60; row, sealing write-only &#x60;secret_value&#x60; with a fresh per-version AES-256-GCM DEK wrapped by KMS (&#x60;KMS_KEY_DATA&#x60;) under platform-only AAD. Records an immutable platform admin audit row BEFORE persistence and returns metadata/fingerprint/version/timestamps only.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_secret, act: write}&#x60;). - Rejects tenant/user BYOK plane values (&#x60;tenant_byok&#x60;, tenant credential references) with &#x60;422&#x60;. 
  ///
  /// Parameters:
  /// * [createPlatformSecretRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformSecretMetadata] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformSecretMetadata>> createPlatformSecret({ 
    required CreatePlatformSecretRequest createPlatformSecretRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/secrets';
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
      _bodyData = jsonEncode(createPlatformSecretRequest);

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

    PlatformSecretMetadata? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformSecretMetadata, PlatformSecretMetadata>(rawData, 'PlatformSecretMetadata', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformSecretMetadata>(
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

  /// Create a new Platform User as Individual or Org Member (Platform Admin)
  /// Creates a new user account from Platform Admin (&#x60;S57&#x60; Manage Users), provisioning either a standalone &#x60;individual&#x60; personal workspace or enrolling them directly into a specified Team/Org (&#x60;member&#x60;) with a canonical role (&#x60;CR-034&#x60;). Syncs Casbin &#x60;g&#x60; policy and writes an immutable audit entry. Enforced strictly by Casbin &#x60;platform_org:write&#x60;. 
  ///
  /// Parameters:
  /// * [platformUserCreateRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformUser] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformUser>> createPlatformUser({ 
    required PlatformUserCreateRequest platformUserCreateRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/users';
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
      _bodyData = jsonEncode(platformUserCreateRequest);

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

    PlatformUser? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformUser, PlatformUser>(rawData, 'PlatformUser', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformUser>(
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

  /// Invite a user by email with an assigned subscription plan (Platform Admin)
  /// Creates an email-tracked &#x60;INVITED&#x60; user account locked in &#x60;invited&#x60; status with an explicit subscription plan (&#x60;plan_id&#x60;) applied automatically when the invitee signs up or signs in via Google/OIDC JIT (&#x60;CR-049&#x60;), overriding global onboarding defaults. Enforced strictly by Casbin &#x60;platform_org:write&#x60;. 
  ///
  /// Parameters:
  /// * [platformUserInviteCreateRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformUserInvite] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformUserInvite>> createPlatformUserInvite({ 
    required PlatformUserInviteCreateRequest platformUserInviteCreateRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/invites';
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
      _bodyData = jsonEncode(platformUserInviteCreateRequest);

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

    PlatformUserInvite? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformUserInvite, PlatformUserInvite>(rawData, 'PlatformUserInvite', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformUserInvite>(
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

  /// Delete a non-system Platform JEV routing profile
  /// Deletes a custom Platform JEV routing profile. Deleting the built-in system &#x60;auto&#x60; profile is rejected with &#x60;409 Conflict&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: platform_jev, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [profileId] - ULID of the Platform JEV routing profile.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> deletePlatformJevProfile({ 
    required String profileId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/jev/profiles/{profileId}'.replaceAll('{' r'profileId' '}', Uri.encodeComponent(profileId.toString()),);
    final _options = Options(
      method: r'DELETE',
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

    return _response;
  }

  /// Export Platform / System and Cross-Org Audit Events (Platform Admin)
  /// Exports filtered Platform/System and cross-org audit events as CSV, JSON, or NDJSON (&#x60;CR-030&#x60;). Enforced strictly by Casbin &#x60;platform_audit:read&#x60;. 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [format] - Export format (`csv`, `json`, or `ndjson`; defaults to `csv`).
  /// * [scope] - Audit log source scope (`all`, `platform`, or `org`; defaults to `all`).
  /// * [accountId] - Optional tenant account ULID filter.
  /// * [actor] - Filter by actor.
  /// * [action] - Filter by action.
  /// * [resourceType] - Filter by resource type or kind.
  /// * [outcome] - Filter by outcome.
  /// * [q] - Case-insensitive substring search.
  /// * [since] - Inclusive RFC 3339 lower bound on timestamp.
  /// * [until] - Inclusive RFC 3339 upper bound on timestamp.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [String] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<String>> exportPlatformAuditEvents({ 
    String? cursor,
    int? limit = 50,
    String? format,
    String? scope,
    String? accountId,
    String? actor,
    String? action,
    String? resourceType,
    String? outcome,
    String? q,
    String? since,
    String? until,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/audit/export';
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
      if (scope != null) r'scope': scope,
      if (accountId != null) r'account_id': accountId,
      if (actor != null) r'actor': actor,
      if (action != null) r'action': action,
      if (resourceType != null) r'resource_type': resourceType,
      if (outcome != null) r'outcome': outcome,
      if (q != null) r'q': q,
      if (since != null) r'since': since,
      if (until != null) r'until': until,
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

  /// Get client version policy
  /// Returns the active runtime client version policy for the requested platform (&#x60;macos&#x60;, &#x60;windows&#x60;, &#x60;linux&#x60;, &#x60;ios&#x60;, &#x60;android&#x60;, &#x60;web&#x60;, &#x60;hugod&#x60;) including &#x60;min_supported_version&#x60;, &#x60;recommended_version&#x60;, &#x60;force_update&#x60;, and upgrade URLs (&#x60;VERSIONING.md#V11&#x60;, &#x60;D-051&#x60;).  - Intentionally public (&#x60;security: []&#x60;) so clients can inspect upgrade   requirements before authentication or after receiving &#x60;426 Upgrade Required&#x60;. - Always returns &#x60;Cache-Control: no-store&#x60;. 
  ///
  /// Parameters:
  /// * [platform] - Client or daemon platform identifier.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ClientVersionPolicy] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ClientVersionPolicy>> getClientVersionPolicy({ 
    required ClientPlatform platform,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/client/version-policy';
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
      r'platform': platform,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    ClientVersionPolicy? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ClientVersionPolicy, ClientVersionPolicy>(rawData, 'ClientVersionPolicy', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ClientVersionPolicy>(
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

  /// Get fleet detail
  /// Returns the full unredacted fleet health, build identity, schema version, heartbeat agents (&#x60;runnerd&#x60;), and version-parity report across all configured fleet services for platform operators.  - Enforced by Casbin (&#x60;x-authz: {obj: platform, act: read}&#x60;). - Unlike public &#x60;GET /api/v1/healthz&#x60;, internal service details and error   messages are never redacted for authorized platform operators. 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [FleetReport] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<FleetReport>> getFleetDetail({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/admin/fleet';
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

  /// Get Platform Bifrost config
  /// Returns the active persisted platform-managed Bifrost configuration revision, Gemini backend mode, Vertex AI project/region defaults, and routing/fallback/circuit-breaker policy. Never includes plaintext secrets or tenant BYOK credentials.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_bifrost, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformBifrostConfig] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformBifrostConfig>> getPlatformBifrostConfig({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/bifrost/config';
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

    PlatformBifrostConfig? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformBifrostConfig, PlatformBifrostConfig>(rawData, 'PlatformBifrostConfig', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformBifrostConfig>(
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

  /// Get HuGo Inference Service (Platform Bifrost) overview
  /// Returns the Platform Admin control-plane overview for the **HuGo Inference Service** — the Cloud Bifrost Router, platform-owned upstream LLM provider pools, offered HuGo Inference catalog models, router health, and metering summary. Explicitly declares that only HuGo Inference traverses the Cloud Bifrost Router while Team BYOK and Personal BYOK connect directly to upstream providers.  - Enforced by Casbin (&#x60;x-authz: {obj: platform_bifrost, act: read}&#x60;). - Never exposes plaintext provider keys or tenant BYOK credentials. 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformBifrostOverview] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformBifrostOverview>> getPlatformBifrostOverview({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/bifrost/overview';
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

    PlatformBifrostOverview? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformBifrostOverview, PlatformBifrostOverview>(rawData, 'PlatformBifrostOverview', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformBifrostOverview>(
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

  /// Get Platform Bifrost router status
  /// Returns the current platform-managed Bifrost router health, active provider pools (&#x60;credential_source&#x3D;platform_managed&#x60;), explicit Gemini backend mode (&#x60;google_vertex&#x60; or &#x60;google_ai_studio&#x60;), Vertex AI project and IAM readiness state, routing/circuit-breaker summary, active provider secret revisions (metadata only), and post-action &#x60;/healthz&#x60; verification state.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_bifrost, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformBifrostStatus] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformBifrostStatus>> getPlatformBifrostStatus({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/bifrost/status';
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

    PlatformBifrostStatus? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformBifrostStatus, PlatformBifrostStatus>(rawData, 'PlatformBifrostStatus', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformBifrostStatus>(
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

  /// Get Platform JEV decisioning engine settings, dip metrics, and Platform Default profiles
  /// Returns the Platform Admin JEV Prompt Decisioning configuration, live JEV dip billing metrics (total dips, BYOK dips billed, Cloud dips billed, total dip revenue), eligible classifier models, and all Platform Default routing profiles (&#x60;Auto&#x60;, &#x60;Cost Savings&#x60;, &#x60;Balanced&#x60;, &#x60;Deep Reasoning&#x60;, &#x60;Fast Triage&#x60;, and custom Platform profiles).  - Enforced by Casbin (&#x60;x-authz: {obj: platform_jev, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformJevOverview] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformJevOverview>> getPlatformJevConfig({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/jev';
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

    PlatformJevOverview? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformJevOverview, PlatformJevOverview>(rawData, 'PlatformJevOverview', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformJevOverview>(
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

  /// Get Platform maintenance state
  /// Returns the current platform maintenance, drain, and cache control-plane state (&#x60;platform_maintenance&#x60;) along with live fleet build version.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_maintenance, act: read}&#x60;). - Cross-tenant target selectors return &#x60;404&#x60;; tenant callers receive &#x60;403&#x60;. 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformMaintenanceState] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformMaintenanceState>> getPlatformMaintenance({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/maintenance';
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

    PlatformMaintenanceState? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformMaintenanceState, PlatformMaintenanceState>(rawData, 'PlatformMaintenanceState', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformMaintenanceState>(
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

  /// Get default plans for new user sign-up and OIDC JIT provisioning (Platform Admin)
  /// Returns the platform-wide onboarding settings specifying which subscription plan uninvited new users receive on self-service sign-up (&#x60;default_signup_plan_id&#x60;) and Google/OIDC JIT provisioning (&#x60;default_jit_plan_id&#x60;) (&#x60;CR-049&#x60;). Pending user invites override these defaults. Enforced strictly by Casbin &#x60;platform_plan:read&#x60;. 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformOnboardingSettings] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformOnboardingSettings>> getPlatformOnboardingSettings({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/settings/onboarding';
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

    PlatformOnboardingSettings? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformOnboardingSettings, PlatformOnboardingSettings>(rawData, 'PlatformOnboardingSettings', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformOnboardingSettings>(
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

  /// Get Platform OTel Collector config
  /// Returns the current persisted Platform OpenTelemetry Collector configuration revision, exporter mode, GCP project ID, digest, metadata, and recent revision history. Never includes plaintext secrets.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_otel, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformOtelConfig] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformOtelConfig>> getPlatformOtelConfig({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/otel/config';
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

    PlatformOtelConfig? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformOtelConfig, PlatformOtelConfig>(rawData, 'PlatformOtelConfig', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformOtelConfig>(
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

  /// Get Platform OTel Collector status
  /// Returns the current Platform OpenTelemetry Collector runtime status, live &#x60;/healthz&#x60; verification result, active revision metadata, exporter mode, GCP project ID (default &#x60;hugo-517401&#x60; in managed cloud mode), reload mode, restart count, last reload/restart outcome, and recent revision history. Never returns or logs secret values.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_otel, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformOtelStatus] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformOtelStatus>> getPlatformOtelStatus({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/otel/status';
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

    PlatformOtelStatus? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformOtelStatus, PlatformOtelStatus>(rawData, 'PlatformOtelStatus', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformOtelStatus>(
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

  /// Inspect a specific immutable platform pipeline &amp; prompts version
  /// Returns one historical or current immutable pipeline &amp; prompts release by numeric version identifier (CR-035).  - Enforced by Casbin (&#x60;x-authz: {obj: platform_pipeline, act: read}&#x60;) in platform domain &#x60;*&#x60;. 
  ///
  /// Parameters:
  /// * [version] - Positive integer release version.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PipelinePromptRelease] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PipelinePromptRelease>> getPlatformPipelinePromptVersion({ 
    required int version,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/pipeline-prompts/versions/{version}'.replaceAll('{' r'version' '}', Uri.encodeComponent(version.toString()),);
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

  /// Get full private and external OpenAPI 3.1 specification (JSON)
  /// Returns the complete bundled OpenAPI 3.1 JSON document covering 100% of private, internal, daemon, platform-admin, and external operations, schemas, headers, and &#x60;x-authz&#x60; / &#x60;x-status&#x60; extensions. Requires Casbin &#x60;platform:read&#x60; authorization. 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Map<String, Object?>] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Map<String, Object?>>> getPrivateOpenAPIJSON({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/openapi.json';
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

    Map<String, Object?>? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Map<String, Object?>, Object>(rawData, 'Map<String, Object?>', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Map<String, Object?>>(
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

  /// Get full private and external OpenAPI 3.1 specification (YAML)
  /// Returns the complete bundled OpenAPI 3.1 YAML document covering 100% of private, internal, daemon, platform-admin, and external operations, schemas, headers, and &#x60;x-authz&#x60; / &#x60;x-status&#x60; extensions. Requires Casbin &#x60;platform:read&#x60; authorization. 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [String] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<String>> getPrivateOpenAPIYAML({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/openapi.yaml';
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

  /// List plans
  /// Returns a cursor-paginated list of global subscription plans and their entitlement definitions ordered deterministically by &#x60;id&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: platform, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListPlans200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListPlans200Response>> listPlans({ 
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/admin/plans';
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

    ListPlans200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListPlans200Response, ListPlans200Response>(rawData, 'ListPlans200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListPlans200Response>(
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

  /// List Platform Admins
  /// Lists Platform Admin records backed by canonical &#x60;operator&#x60; grants in the wildcard Casbin domain &#x60;*&#x60;, computing &#x60;is_last_active_admin&#x60; dynamically.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_admin, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [includeRevoked] - When true, include revoked Platform Admin records alongside active admins.
  /// * [limit] 
  /// * [cursor] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformAdminListResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformAdminListResponse>> listPlatformAdmins({ 
    bool? includeRevoked,
    int? limit = 50,
    String? cursor,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/admins';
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
      if (includeRevoked != null) r'include_revoked': includeRevoked,
      if (limit != null) r'limit': limit,
      if (cursor != null) r'cursor': cursor,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    PlatformAdminListResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformAdminListResponse, PlatformAdminListResponse>(rawData, 'PlatformAdminListResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformAdminListResponse>(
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

  /// List Platform / System and Cross-Org Audit Events (Platform Admin)
  /// Returns immutable hash-chained audit events from &#x60;platform_admin_audit&#x60; (&#x60;scope&#x3D;platform&#x60;), cross-org &#x60;audit_events&#x60; (&#x60;scope&#x3D;org&#x60;), or a merged chronological view (&#x60;scope&#x3D;all&#x60;, default) with search and filters (&#x60;CR-030&#x60;). Enforced strictly by Casbin &#x60;x-authz: {obj: platform_audit, act: read}&#x60;. 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [scope] - Audit log source scope (`all`, `platform`, or `org`; defaults to `all`).
  /// * [accountId] - Optional tenant account ULID filter when querying `org` or `all` scope.
  /// * [actor] - Filter by exact actor identifier or email.
  /// * [action] - Filter by exact action name.
  /// * [resourceType] - Filter by resource type or kind.
  /// * [outcome] - Filter by event outcome (`allow`, `deny`, `ok`, `error`, `ask`, `rejected`).
  /// * [q] - Case-insensitive substring search across actor, action, resource_type, resource_id, reason, and outcome.
  /// * [since] - Inclusive RFC 3339 lower bound on timestamp.
  /// * [until] - Inclusive RFC 3339 upper bound on timestamp.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformAuditEventList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformAuditEventList>> listPlatformAuditEvents({ 
    String? cursor,
    int? limit = 50,
    String? scope,
    String? accountId,
    String? actor,
    String? action,
    String? resourceType,
    String? outcome,
    String? q,
    String? since,
    String? until,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/audit/events';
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
      if (scope != null) r'scope': scope,
      if (accountId != null) r'account_id': accountId,
      if (actor != null) r'actor': actor,
      if (action != null) r'action': action,
      if (resourceType != null) r'resource_type': resourceType,
      if (outcome != null) r'outcome': outcome,
      if (q != null) r'q': q,
      if (since != null) r'since': since,
      if (until != null) r'until': until,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    PlatformAuditEventList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformAuditEventList, PlatformAuditEventList>(rawData, 'PlatformAuditEventList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformAuditEventList>(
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

  /// List upstream models and their Cloud Bifrost Router enablement state (Platform Admin)
  /// Returns the upstream LLM catalog models along with whether each model is currently enabled on the Cloud Bifrost Router for HuGo Cloud Inference (&#x60;CR-034&#x60;). Subscription plans choose their Cloud Inference models from the models enabled here. Enforced strictly by Casbin &#x60;platform_bifrost:read&#x60;. 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformBifrostModelList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformBifrostModelList>> listPlatformBifrostModels({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/bifrost/models';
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

    PlatformBifrostModelList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformBifrostModelList, PlatformBifrostModelList>(rawData, 'PlatformBifrostModelList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformBifrostModelList>(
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

  /// List Platform Bifrost provider pools
  /// Lists metadata for every platform-managed Bifrost upstream provider pool (&#x60;credential_source&#x3D;platform_managed&#x60;). Returns secret refs, SHA-256 fingerprints, versions, and rotation timestamps only — NEVER plaintext secret values or tenant BYOK credentials.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_bifrost, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformBifrostProviderListResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformBifrostProviderListResponse>> listPlatformBifrostProviders({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/bifrost/providers';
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

    PlatformBifrostProviderListResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformBifrostProviderListResponse, PlatformBifrostProviderListResponse>(rawData, 'PlatformBifrostProviderListResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformBifrostProviderListResponse>(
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

  /// List Platform Default JEV routing profiles
  /// Returns all Platform-scoped JEV routing profiles.  - Enforced by Casbin (&#x60;x-authz: {obj: platform_jev, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [JevRoutingProfileListResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<JevRoutingProfileListResponse>> listPlatformJevProfiles({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/jev/profiles';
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

    JevRoutingProfileListResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<JevRoutingProfileListResponse, JevRoutingProfileListResponse>(rawData, 'JevRoutingProfileListResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<JevRoutingProfileListResponse>(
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

  /// List Teams/Orgs and Personal Workspaces (Platform Admin)
  /// Lists all Teams/Orgs (&#x60;kind&#x3D;org&#x60;) and optionally standalone personal accounts (&#x60;kind&#x3D;personal&#x60; or &#x60;kind&#x3D;all&#x60;) along with member counts, bot counts, and active policy rule counts (&#x60;CR-030&#x60;). Enforced strictly by Casbin &#x60;x-authz: {obj: platform_org, act: read}&#x60; in domain &#x60;*&#x60;. 
  ///
  /// Parameters:
  /// * [kind] - Filter accounts by kind (`org`, `personal`, or `all`; defaults to `all`).
  /// * [q] - Case-insensitive substring filter on account name or slug.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformOrgList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformOrgList>> listPlatformOrgs({ 
    String? kind,
    String? q,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/orgs';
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
      if (kind != null) r'kind': kind,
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

    PlatformOrgList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformOrgList, PlatformOrgList>(rawData, 'PlatformOrgList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformOrgList>(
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

  /// List platform pipeline &amp; prompt releases
  /// Returns the latest active versioned platform agent execution pipeline and multi-stage prompt templates together with immutable version history ordered newest first (CR-035).  - Enforced by Casbin (&#x60;x-authz: {obj: platform_pipeline, act: read}&#x60;) in platform domain &#x60;*&#x60;. 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PipelinePromptReleaseListResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PipelinePromptReleaseListResponse>> listPlatformPipelinePrompts({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/pipeline-prompts';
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

    PipelinePromptReleaseListResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PipelinePromptReleaseListResponse, PipelinePromptReleaseListResponse>(rawData, 'PipelinePromptReleaseListResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PipelinePromptReleaseListResponse>(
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

  /// List Platform subscription plans
  /// Returns all global subscription plans (active and archived) with live assigned &#x60;account_count&#x60;, pricing, quotas/limits, HuGo Inference eligibility, and default/public flags (&#x60;CR-033&#x60;).  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_plan, act: read}&#x60;). - Non-Platform-Admin callers receive &#x60;403 forbidden&#x60;. 
  ///
  /// Parameters:
  /// * [status] - Optional lifecycle filter (`all`, `active`, or `archived`; defaults to `all`).
  /// * [kind] - Optional account kind filter (`all`, `personal`, or `org`; defaults to `all`).
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformPlanListResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformPlanListResponse>> listPlatformPlans({ 
    String? status,
    String? kind,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/plans';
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
      if (status != null) r'status': status,
      if (kind != null) r'kind': kind,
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

    PlatformPlanListResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformPlanListResponse, PlatformPlanListResponse>(rawData, 'PlatformPlanListResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformPlanListResponse>(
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

  /// List platform prompt overrides
  /// Platform Admin view of platform-level overrides for every slot. 
  ///
  /// Parameters:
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
  Future<Response<PromptOverrideList>> listPlatformPromptOverrides({ 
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
    final _path = r'/api/v1/platform/prompt-overrides';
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

  /// List Platform secret metadata
  /// Lists metadata-only records for &#x60;platform_managed&#x60; secrets (&#x60;platform_secrets&#x60;). Never returns plaintext secret values, ciphertext, wrapped DEKs, or tenant BYOK credentials.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_secret, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [provider] - Optional provider filter (e.g. `google_ai_studio`, `vertex_ai`, `openai`, `otel`).
  /// * [service] - Optional service filter (e.g. `bifrost`, `otel-collector`).
  /// * [includeRevoked] - When true, include revoked platform secrets.
  /// * [limit] 
  /// * [cursor] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformSecretListResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformSecretListResponse>> listPlatformSecrets({ 
    String? provider,
    String? service,
    bool? includeRevoked,
    int? limit = 50,
    String? cursor,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/secrets';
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
      if (provider != null) r'provider': provider,
      if (service != null) r'service': service,
      if (includeRevoked != null) r'include_revoked': includeRevoked,
      if (limit != null) r'limit': limit,
      if (cursor != null) r'cursor': cursor,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    PlatformSecretListResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformSecretListResponse, PlatformSecretListResponse>(rawData, 'PlatformSecretListResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformSecretListResponse>(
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

  /// List platform token TTL defaults and hard bounds
  /// Returns platform-wide default lifetimes and hard min/max bounds for all 5 token classes. Enforced by &#x60;x-authz: {obj: platform, act: read}&#x60;. 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformTokenPolicyList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformTokenPolicyList>> listPlatformTokenPolicies({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/token-policies';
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

    PlatformTokenPolicyList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformTokenPolicyList, PlatformTokenPolicyList>(rawData, 'PlatformTokenPolicyList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformTokenPolicyList>(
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

  /// List email-tracked invited users and their assigned plans (Platform Admin)
  /// Lists invited user records tracked by normalized e-mail address alongside each invite&#39;s assigned plan and lifecycle status (&#x60;pending&#x60;, &#x60;claimed&#x60;, &#x60;revoked&#x60;; &#x60;CR-049&#x60;). Enforced strictly by Casbin &#x60;platform_org:read&#x60;. 
  ///
  /// Parameters:
  /// * [status] - Filter invites by status (`all`, `pending`, `claimed`, `revoked`).
  /// * [q] - Case-insensitive substring filter on email or display name.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformUserInviteList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformUserInviteList>> listPlatformUserInvites({ 
    String? status,
    String? q,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/invites';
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
      if (status != null) r'status': status,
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

    PlatformUserInviteList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformUserInviteList, PlatformUserInviteList>(rawData, 'PlatformUserInviteList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformUserInviteList>(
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

  /// List all users with individual vs Org member classification (Platform Admin)
  /// Lists every user across the platform with explicit &#x60;membership_type&#x60; (&#x60;individual&#x60; vs &#x60;member&#x60;), primary account/org metadata, and full memberships list (&#x60;CR-030&#x60;). Enforced strictly by Casbin &#x60;platform_org:read&#x60;. 
  ///
  /// Parameters:
  /// * [membershipType] - Filter users by tenancy classification (`individual`, `member`, or `all`).
  /// * [tenancyType] - Alias for `membership_type` (`individual`, `member`, or `all`, `CR-034`).
  /// * [orgId] - Optional Team/Org account ULID or slug to filter users belonging to that specific Organization (`CR-034`).
  /// * [q] - Case-insensitive substring filter on email or display name.
  /// * [status] - Optional lifecycle status filter (`all`, `active`, `invited`, `blocked`, `suspended`, `disabled`; `CR-049`).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformUserList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformUserList>> listPlatformUsers({ 
    String? membershipType,
    String? tenancyType,
    String? orgId,
    String? q,
    String? status,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/users';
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
      if (membershipType != null) r'membership_type': membershipType,
      if (tenancyType != null) r'tenancy_type': tenancyType,
      if (orgId != null) r'org_id': orgId,
      if (q != null) r'q': q,
      if (status != null) r'status': status,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    PlatformUserList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformUserList, PlatformUserList>(rawData, 'PlatformUserList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformUserList>(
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

  /// Publish new immutable platform pipeline &amp; prompts release
  /// Publishes a new immutable, monotonically versioned platform agent pipeline configuration and multi-stage prompt template set (&#x60;version &#x3D; N+1&#x60;), computes its canonical SHA-256 content digest, writes a hash-chained &#x60;platform_admin_audit&#x60; record, and makes it immediately available to members, companions, and &#x60;hugod&#x60; nodes via &#x60;/api/v1/runtime/pipeline-prompts/latest&#x60; (CR-035).  - Enforced by Casbin (&#x60;x-authz: {obj: platform_pipeline, act: write}&#x60;) in platform domain &#x60;*&#x60;. 
  ///
  /// Parameters:
  /// * [publishPipelinePromptRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PipelinePromptRelease] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PipelinePromptRelease>> publishPlatformPipelinePrompts({ 
    required PublishPipelinePromptRequest publishPipelinePromptRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/pipeline-prompts/publish';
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
      _bodyData = jsonEncode(publishPipelinePromptRequest);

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

  /// Put client version policy
  /// Creates or updates the global force-update version policy for a client or daemon platform (&#x60;client_version_policies&#x60;) without rebuilding binaries, and writes a hash-chained &#x60;audit_events&#x60; row (&#x60;VERSIONING.md#V11&#x60;, &#x60;D-051&#x60;).  - Enforced by Casbin (&#x60;x-authz: {obj: platform, act: admin}&#x60;). - Supports &#x60;Idempotency-Key&#x60; header deduplication. 
  ///
  /// Parameters:
  /// * [platform] - Client or daemon platform identifier.
  /// * [putClientVersionPolicyRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ClientVersionPolicy] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ClientVersionPolicy>> putClientVersionPolicy({ 
    required ClientPlatform platform,
    required PutClientVersionPolicyRequest putClientVersionPolicyRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/admin/client-version-policies/{platform}'.replaceAll('{' r'platform' '}', Uri.encodeComponent(platform.toString()),);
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
      _bodyData = jsonEncode(putClientVersionPolicyRequest);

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

    ClientVersionPolicy? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ClientVersionPolicy, ClientVersionPolicy>(rawData, 'ClientVersionPolicy', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ClientVersionPolicy>(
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

  /// Put known connector directory entry
  /// Creates or updates a curated entry in the global signed Known Connectors Directory (&#x60;known_connector_directory&#x60;) used by the multi-protocol integration discovery engine (&#x60;CR-009&#x60;, &#x60;D-058&#x60;).  - Enforced by Casbin (&#x60;x-authz: {obj: platform, act: admin}&#x60;). - Writes a hash-chained &#x60;audit_events&#x60; row and supports &#x60;Idempotency-Key&#x60;. 
  ///
  /// Parameters:
  /// * [entryId] - Stable directory entry identifier (e.g. `dir_github`).
  /// * [putKnownDirectoryEntryRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KnownDirectoryEntry] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KnownDirectoryEntry>> putKnownDirectoryEntry({ 
    required String entryId,
    required PutKnownDirectoryEntryRequest putKnownDirectoryEntryRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/admin/integrations/directory/{entryId}'.replaceAll('{' r'entryId' '}', Uri.encodeComponent(entryId.toString()),);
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
      _bodyData = jsonEncode(putKnownDirectoryEntryRequest);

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

    KnownDirectoryEntry? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KnownDirectoryEntry, KnownDirectoryEntry>(rawData, 'KnownDirectoryEntry', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KnownDirectoryEntry>(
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

  /// Put plan
  /// Creates or updates a global subscription plan (&#x60;plans&#x60;) with its display name and entitlement map, recording a hash-chained &#x60;audit_events&#x60; row.  - Enforced by Casbin (&#x60;x-authz: {obj: platform, act: admin}&#x60;). - Supports &#x60;Idempotency-Key&#x60; header deduplication and conflict detection. 
  ///
  /// Parameters:
  /// * [planId] - Stable plan identifier (e.g. `free`, `pro`, `enterprise`).
  /// * [putPlanRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Plan] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Plan>> putPlan({ 
    required String planId,
    required PutPlanRequest putPlanRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/admin/plans/{planId}'.replaceAll('{' r'planId' '}', Uri.encodeComponent(planId.toString()),);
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
      _bodyData = jsonEncode(putPlanRequest);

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

    Plan? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Plan, Plan>(rawData, 'Plan', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Plan>(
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

  /// Put Platform Bifrost config
  /// Validates and persists a new platform-managed Bifrost configuration revision (&#x60;component&#x3D;bifrost&#x60;) after recording an immutable platform admin audit row BEFORE the side effect. Rejects invalid configs, embedded plaintext API keys, and any &#x60;tenant_byok&#x60; / cross-plane fields with &#x60;422&#x60;.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_bifrost, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [platformBifrostConfig] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformBifrostConfig] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformBifrostConfig>> putPlatformBifrostConfig({ 
    required PlatformBifrostConfig platformBifrostConfig,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/bifrost/config';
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
      _bodyData = jsonEncode(platformBifrostConfig);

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

    PlatformBifrostConfig? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformBifrostConfig, PlatformBifrostConfig>(rawData, 'PlatformBifrostConfig', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformBifrostConfig>(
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

  /// Update enabled models on the Cloud Bifrost Router (Platform Admin)
  /// Replaces the explicit allowlist of upstream catalog models enabled on the Cloud Bifrost Router for HuGo Cloud Inference (&#x60;CR-034&#x60;). Writes an immutable hash-chained &#x60;platform_admin_audit&#x60; row BEFORE persisting a new &#x60;platform_config_revisions&#x60; revision (&#x60;component&#x3D;bifrost&#x60;). Rejects any tenant/personal BYOK model reference (&#x60;422&#x60;). Enforced strictly by Casbin &#x60;platform_bifrost:write&#x60;. 
  ///
  /// Parameters:
  /// * [putPlatformBifrostModelsRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformBifrostModelList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformBifrostModelList>> putPlatformBifrostModels({ 
    required PutPlatformBifrostModelsRequest putPlatformBifrostModelsRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/bifrost/models';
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
      _bodyData = jsonEncode(putPlatformBifrostModelsRequest);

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

    PlatformBifrostModelList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformBifrostModelList, PlatformBifrostModelList>(rawData, 'PlatformBifrostModelList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformBifrostModelList>(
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

  /// Put Platform Bifrost provider secret ref
  /// Creates or rotates a &#x60;platform_managed&#x60; Bifrost upstream provider secret (KMS-backed &#x60;secret_value&#x60; or external &#x60;secret_ref&#x60;) after recording an immutable platform admin audit row BEFORE the side effect. Rejects any &#x60;tenant_byok&#x60; or cross-plane fields with &#x60;422&#x60;. Returns metadata, fingerprint, version, and timestamps only — NEVER plaintext secret material.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_bifrost, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [providerId] - Platform Bifrost provider pool identifier (`openai`, `anthropic`, `xai`, `google`, `google_vertex`, `google_ai_studio`).
  /// * [putPlatformBifrostProviderSecretRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformBifrostProvider] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformBifrostProvider>> putPlatformBifrostProviderSecret({ 
    required String providerId,
    required PutPlatformBifrostProviderSecretRequest putPlatformBifrostProviderSecretRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/bifrost/providers/{providerId}/secret'.replaceAll('{' r'providerId' '}', Uri.encodeComponent(providerId.toString()),);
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
      _bodyData = jsonEncode(putPlatformBifrostProviderSecretRequest);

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

    PlatformBifrostProvider? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformBifrostProvider, PlatformBifrostProvider>(rawData, 'PlatformBifrostProvider', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformBifrostProvider>(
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

  /// Update Platform JEV decisioning settings and mandatory dip fee pricing
  /// Updates Platform JEV enabled state, decisioning classifier model, and mandatory &#x60;dip_fee_micros&#x60; (atomically synchronized to &#x60;price_list&#x60; SKU &#x60;jev-decision-dip&#x60;) with optimistic concurrency and immutable &#x60;platform_admin_audit&#x60; logging.  - Enforced by Casbin (&#x60;x-authz: {obj: platform_jev, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [putPlatformJevSettingsRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformJevSettings] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformJevSettings>> putPlatformJevSettings({ 
    required PutPlatformJevSettingsRequest putPlatformJevSettingsRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/jev/settings';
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
      _bodyData = jsonEncode(putPlatformJevSettingsRequest);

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

    PlatformJevSettings? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformJevSettings, PlatformJevSettings>(rawData, 'PlatformJevSettings', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformJevSettings>(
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

  /// Update Platform maintenance state
  /// Updates platform maintenance mode, drain workflow state, and cache state inside a single transaction, recording an immutable platform admin audit row BEFORE the mutation and appending a &#x60;maintenance&#x60; config revision.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_maintenance, act: write}&#x60;). - Supports optional &#x60;Idempotency-Key&#x60; header deduplication and optimistic &#x60;expected_version&#x60; CAS (&#x60;409&#x60;). 
  ///
  /// Parameters:
  /// * [putPlatformMaintenanceRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformMaintenanceState] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformMaintenanceState>> putPlatformMaintenance({ 
    required PutPlatformMaintenanceRequest putPlatformMaintenanceRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/maintenance';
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
      _bodyData = jsonEncode(putPlatformMaintenanceRequest);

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

    PlatformMaintenanceState? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformMaintenanceState, PlatformMaintenanceState>(rawData, 'PlatformMaintenanceState', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformMaintenanceState>(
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

  /// Update default plans for new user sign-up and OIDC JIT provisioning (Platform Admin)
  /// Updates the default subscription plans assigned to uninvited new users on self-service sign-up and Google/OIDC JIT provisioning (&#x60;CR-049&#x60;). Accepts any active plan slug including &#x60;blocked&#x60; (&#x60;Blocked / Deactivated&#x60;) and appends an immutable &#x60;platform_admin_audit&#x60; record. Enforced strictly by Casbin &#x60;platform_plan:write&#x60;. 
  ///
  /// Parameters:
  /// * [platformOnboardingSettingsUpdateRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformOnboardingSettings] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformOnboardingSettings>> putPlatformOnboardingSettings({ 
    required PlatformOnboardingSettingsUpdateRequest platformOnboardingSettingsUpdateRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/settings/onboarding';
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
      _bodyData = jsonEncode(platformOnboardingSettingsUpdateRequest);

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

    PlatformOnboardingSettings? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformOnboardingSettings, PlatformOnboardingSettings>(rawData, 'PlatformOnboardingSettings', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformOnboardingSettings>(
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

  /// Put Platform OTel Collector config
  /// Deterministically validates and persists a new Platform OpenTelemetry Collector configuration revision in &#x60;platform_config_revisions&#x60; (&#x60;component &#x3D; &#39;otel&#39;&#x60;) with an immutable &#x60;platform_admin_audit&#x60; record written before mutation. Invalid YAML, missing required collector sections, invalid GCP project IDs, or embedded plaintext secrets are rejected with &#x60;422&#x60; without mutating the active revision.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_otel, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [platformOtelConfig] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformOtelConfig] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformOtelConfig>> putPlatformOtelConfig({ 
    required PlatformOtelConfig platformOtelConfig,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/otel/config';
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
      _bodyData = jsonEncode(platformOtelConfig);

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

    PlatformOtelConfig? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformOtelConfig, PlatformOtelConfig>(rawData, 'PlatformOtelConfig', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformOtelConfig>(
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

  /// Replace the platform default of a slot
  /// Platform Admin creates and activates a new platform-level version of one slot (including locked slots). Every account inherits it unless a lower level overrides an unlocked slot. 
  ///
  /// Parameters:
  /// * [slotId] - Prompt slot id from the catalog (`docs/spec/PROMPTS.md`).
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
  Future<Response<PromptOverride>> putPlatformPromptOverride({ 
    required String slotId,
    required PromptOverrideUpdateRequest promptOverrideUpdateRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/prompt-overrides/{slotId}'.replaceAll('{' r'slotId' '}', Uri.encodeComponent(slotId.toString()),);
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

  /// Update platform token TTL defaults and hard bounds
  /// Updates platform-wide default lifetimes and hard min/max bounds for one &#x60;TokenClass&#x60;. Enforced by &#x60;x-authz: {obj: platform, act: admin}&#x60; and writes an immutable platform audit row. 
  ///
  /// Parameters:
  /// * [tokenClass] - Token class to configure at platform scope.
  /// * [platformTokenPolicyPutRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformTokenPolicy] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformTokenPolicy>> putPlatformTokenPolicy({ 
    required TokenClass tokenClass,
    required PlatformTokenPolicyPutRequest platformTokenPolicyPutRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/token-policies/{tokenClass}'.replaceAll('{' r'tokenClass' '}', Uri.encodeComponent(tokenClass.toString()),);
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
      _bodyData = jsonEncode(platformTokenPolicyPutRequest);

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

    PlatformTokenPolicy? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformTokenPolicy, PlatformTokenPolicy>(rawData, 'PlatformTokenPolicy', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformTokenPolicy>(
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

  /// Put versioned SKU price list entry
  /// Publishes a new versioned rate-card window in &#x60;price_list&#x60; for an LLM model or non-LLM SKU (&#x60;CR-012&#x60;, &#x60;D-074&#x60;). When an active row already exists for &#x60;model&#x60;, the prior rate-card window is archived with its &#x60;effective_to&#x60; closed at the new &#x60;effective_from&#x60; timestamp, and the new active row is stored with per-bucket micro-dollar rates and &#x60;markup_bps&#x60; without mutating any historical &#x60;usage_ledger&#x60; rows.  - Enforced by Casbin (&#x60;x-authz: {obj: platform, act: admin}&#x60;). - Writes a hash-chained &#x60;audit_events&#x60; row and supports &#x60;Idempotency-Key&#x60;. 
  ///
  /// Parameters:
  /// * [putPriceListEntryRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PriceListEntry] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PriceListEntry>> putPriceListEntry({ 
    required PutPriceListEntryRequest putPriceListEntryRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/operator/price-list';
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
      _bodyData = jsonEncode(putPriceListEntryRequest);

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

    PriceListEntry? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PriceListEntry, PriceListEntry>(rawData, 'PriceListEntry', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PriceListEntry>(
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

  /// Reload Platform Bifrost config
  /// Records an immutable platform admin audit row BEFORE the side effect, attempts a live Bifrost config reload, automatically falls back to supervised restart if reload is unsupported or fails, and requires post-action &#x60;/healthz&#x60; verification to pass before reporting &#x60;200 OK&#x60; (failing closed with &#x60;503&#x60; if &#x60;/healthz&#x60; is unhealthy).  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_bifrost, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformBifrostStatus] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformBifrostStatus>> reloadPlatformBifrostConfig({ 
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/bifrost/reload';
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

    PlatformBifrostStatus? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformBifrostStatus, PlatformBifrostStatus>(rawData, 'PlatformBifrostStatus', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformBifrostStatus>(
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

  /// Reload Platform OTel Collector config
  /// Atomically writes the latest validated Platform OpenTelemetry Collector configuration (&#x60;tmp&#x60; + &#x60;fsync&#x60; + &#x60;rename&#x60;), attempts hot reload (&#x60;SIGHUP&#x60; or reload hook) first, falls back to a supervised restart if hot reload fails or is unsupported, and verifies post-action collector &#x60;/healthz&#x60; before reporting &#x60;health: ok&#x60;. If &#x60;/healthz&#x60; remains unhealthy, rolls back to the prior known-good configuration and fails closed with &#x60;503&#x60;.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_otel, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformOtelStatus] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformOtelStatus>> reloadPlatformOtelConfig({ 
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/otel/reload';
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

    PlatformOtelStatus? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformOtelStatus, PlatformOtelStatus>(rawData, 'PlatformOtelStatus', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformOtelStatus>(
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

  /// Remove a Platform Admin
  /// Revokes a Platform Admin grant and its canonical Casbin &#x60;role:operator&#x60; binding in domain &#x60;*&#x60;, writing an immutable audit row BEFORE revoking.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_admin, act: admin}&#x60;). - Last-active-Platform-Admin protection: refuses with &#x60;409 Conflict&#x60; and   persists an immutable audit refusal row if removing &#x60;adminId&#x60; would leave   zero active Platform Admins. 
  ///
  /// Parameters:
  /// * [adminId] - Platform Admin record identifier.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformAdminRecord] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformAdminRecord>> removePlatformAdmin({ 
    required String adminId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/admins/{adminId}'.replaceAll('{' r'adminId' '}', Uri.encodeComponent(adminId.toString()),);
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

    PlatformAdminRecord? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformAdminRecord, PlatformAdminRecord>(rawData, 'PlatformAdminRecord', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformAdminRecord>(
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

  /// Restart Platform Bifrost
  /// Records an immutable platform admin audit row BEFORE the side effect, triggers a supervised restart of the platform-managed Bifrost router, and requires post-action &#x60;/healthz&#x60; verification to pass before reporting &#x60;200 OK&#x60; (failing closed with &#x60;503&#x60; if &#x60;/healthz&#x60; is unhealthy).  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_bifrost, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformBifrostStatus] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformBifrostStatus>> restartPlatformBifrost({ 
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/bifrost/restart';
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

    PlatformBifrostStatus? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformBifrostStatus, PlatformBifrostStatus>(rawData, 'PlatformBifrostStatus', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformBifrostStatus>(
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

  /// Restart Platform OTel Collector
  /// Performs a supervised restart of the Platform OpenTelemetry Collector process, writes an immutable &#x60;platform_admin_audit&#x60; record before the restart, and verifies post-action &#x60;/healthz&#x60; before reporting &#x60;health: ok&#x60;. Fails closed with &#x60;503&#x60; if the collector fails to become healthy.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_otel, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformOtelStatus] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformOtelStatus>> restartPlatformOtel({ 
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/otel/restart';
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

    PlatformOtelStatus? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformOtelStatus, PlatformOtelStatus>(rawData, 'PlatformOtelStatus', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformOtelStatus>(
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

  /// Restore an earlier pipeline &amp; prompts release as a new immutable version
  /// Publishes a new immutable release (&#x60;version &#x3D; latest + 1&#x60;) whose &#x60;pipeline_config&#x60; and &#x60;stages&#x60; copy the specified earlier version, recording &#x60;restored_from_version&#x60; and a &#x60;platform_admin_audit&#x60; entry (CR-035).  - Enforced by Casbin (&#x60;x-authz: {obj: platform_pipeline, act: write}&#x60;) in platform domain &#x60;*&#x60;. 
  ///
  /// Parameters:
  /// * [version] - Historical release version to restore.
  /// * [idempotencyKey] 
  /// * [restorePipelinePromptRequest] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PipelinePromptRelease] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PipelinePromptRelease>> restorePlatformPipelinePromptVersion({ 
    required int version,
    String? idempotencyKey,
    RestorePipelinePromptRequest? restorePipelinePromptRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/pipeline-prompts/versions/{version}/restore'.replaceAll('{' r'version' '}', Uri.encodeComponent(version.toString()),);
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
      _bodyData = jsonEncode(restorePipelinePromptRequest);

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

  /// Revoke Platform Bifrost provider secret ref
  /// Revokes the active &#x60;platform_managed&#x60; secret backing a Bifrost upstream provider pool, scrubbing ciphertext and wrapped DEK blobs after writing an immutable platform admin audit row BEFORE the side effect.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_bifrost, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [providerId] - Platform Bifrost provider pool identifier.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformBifrostProvider] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformBifrostProvider>> revokePlatformBifrostProviderSecret({ 
    required String providerId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/bifrost/providers/{providerId}/revoke'.replaceAll('{' r'providerId' '}', Uri.encodeComponent(providerId.toString()),);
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

    PlatformBifrostProvider? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformBifrostProvider, PlatformBifrostProvider>(rawData, 'PlatformBifrostProvider', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformBifrostProvider>(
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

  /// Revoke a Platform secret
  /// Revokes a &#x60;platform_managed&#x60; secret, scrubbing encrypted ciphertext and wrapped DEK blobs at rest after recording an immutable platform admin audit row BEFORE the side effect.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_secret, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [secretId] - Platform secret identifier.
  /// * [reason] - Optional audit reason for revoking the secret.
  /// * [plane] - Optional plane isolation guard; if provided must be `platform_managed`.
  /// * [idempotencyKey] 
  /// * [revokePlatformSecretRequest] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformSecretMetadata] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformSecretMetadata>> revokePlatformSecret({ 
    required String secretId,
    String? reason,
    String? plane,
    String? idempotencyKey,
    RevokePlatformSecretRequest? revokePlatformSecretRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/secrets/{secretId}/revoke'.replaceAll('{' r'secretId' '}', Uri.encodeComponent(secretId.toString()),);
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

    final _queryParameters = <String, dynamic>{
      if (reason != null) r'reason': reason,
      if (plane != null) r'plane': plane,
    };

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(revokePlatformSecretRequest);

    } catch(error, stackTrace) {
      throw DioException(
         requestOptions: _options.compose(
          _dio.options,
          _path,
          queryParameters: _queryParameters,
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
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    PlatformSecretMetadata? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformSecretMetadata, PlatformSecretMetadata>(rawData, 'PlatformSecretMetadata', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformSecretMetadata>(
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

  /// Revoke a pending platform user invite (Platform Admin)
  /// Revokes a pending user invite (&#x60;status: revoked&#x60;) and disables the locked &#x60;INVITED&#x60; user record (&#x60;users.status &#x3D; &#39;disabled&#39;&#x60;) so the email can no longer claim the invite (&#x60;CR-049&#x60;). Enforced strictly by Casbin &#x60;platform_org:write&#x60;. 
  ///
  /// Parameters:
  /// * [inviteId] - Target user invite ULID.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformUserInvite] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformUserInvite>> revokePlatformUserInvite({ 
    required String inviteId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/invites/{inviteId}'.replaceAll('{' r'inviteId' '}', Uri.encodeComponent(inviteId.toString()),);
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

    PlatformUserInvite? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformUserInvite, PlatformUserInvite>(rawData, 'PlatformUserInvite', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformUserInvite>(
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

  /// Rotate a Platform secret
  /// Rotates a &#x60;platform_managed&#x60; secret with a fresh per-version KMS-wrapped DEK, appending a new &#x60;platform_secret_versions&#x60; row and writing an immutable audit row BEFORE mutation. Returns metadata/fingerprint/version/ timestamps only and never echoes plaintext secret material.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_secret, act: write}&#x60;). - Unknown or non-platform secret IDs return &#x60;404&#x60;; revoked secrets return &#x60;409&#x60;. 
  ///
  /// Parameters:
  /// * [secretId] - Platform secret identifier.
  /// * [rotatePlatformSecretRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformSecretMetadata] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformSecretMetadata>> rotatePlatformSecret({ 
    required String secretId,
    required RotatePlatformSecretRequest rotatePlatformSecretRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/secrets/{secretId}/rotate'.replaceAll('{' r'secretId' '}', Uri.encodeComponent(secretId.toString()),);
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
      _bodyData = jsonEncode(rotatePlatformSecretRequest);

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

    PlatformSecretMetadata? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformSecretMetadata, PlatformSecretMetadata>(rawData, 'PlatformSecretMetadata', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformSecretMetadata>(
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

  /// Test Platform Bifrost provider connectivity
  /// Probes connectivity and readiness for a &#x60;platform_managed&#x60; Bifrost upstream provider pool (including Vertex AI ADC / &#x60;aiplatform.googleapis.com&#x60; enablement and IAM verification when &#x60;google_backend_mode&#x3D;google_vertex&#x60;, or KMS secret ref resolution when &#x60;google_ai_studio&#x60;). Never echoes plaintext secret material.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_bifrost, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [providerId] - Platform Bifrost provider pool identifier.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformConfigValidationResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformConfigValidationResult>> testPlatformBifrostProvider({ 
    required String providerId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/bifrost/providers/{providerId}/test'.replaceAll('{' r'providerId' '}', Uri.encodeComponent(providerId.toString()),);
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
      validateStatus: validateStatus,
    );

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    PlatformConfigValidationResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformConfigValidationResult, PlatformConfigValidationResult>(rawData, 'PlatformConfigValidationResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformConfigValidationResult>(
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

  /// Update Platform Admin metadata
  /// Updates metadata (&#x60;note&#x60;, &#x60;role_label&#x60;, optional status transition) for a Platform Admin record, recording an immutable platform admin audit row BEFORE the mutation. Enforces last-active-Platform-Admin protection (&#x60;409&#x60;) if a status transition would disable the last active admin.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_admin, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [adminId] - Platform Admin record identifier.
  /// * [updatePlatformAdminRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformAdminRecord] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformAdminRecord>> updatePlatformAdmin({ 
    required String adminId,
    required UpdatePlatformAdminRequest updatePlatformAdminRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/admins/{adminId}'.replaceAll('{' r'adminId' '}', Uri.encodeComponent(adminId.toString()),);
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
      _bodyData = jsonEncode(updatePlatformAdminRequest);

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

    PlatformAdminRecord? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformAdminRecord, PlatformAdminRecord>(rawData, 'PlatformAdminRecord', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformAdminRecord>(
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

  /// Update a Platform Default JEV routing profile
  /// Updates routing weights, complexity thresholds, enabled status, candidate models, or metadata on a Platform-scoped JEV routing profile.  - Enforced by Casbin (&#x60;x-authz: {obj: platform_jev, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [profileId] - ULID of the JEV routing profile.
  /// * [updateJevRoutingProfileRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [JevRoutingProfile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<JevRoutingProfile>> updatePlatformJevProfile({ 
    required String profileId,
    required UpdateJevRoutingProfileRequest updateJevRoutingProfileRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/jev/profiles/{profileId}'.replaceAll('{' r'profileId' '}', Uri.encodeComponent(profileId.toString()),);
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
      _bodyData = jsonEncode(updateJevRoutingProfileRequest);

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

    JevRoutingProfile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<JevRoutingProfile, JevRoutingProfile>(rawData, 'JevRoutingProfile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<JevRoutingProfile>(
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

  /// Update a Team/Org (Platform Admin)
  /// Updates a Team/Org&#39;s &#x60;name&#x60;, &#x60;slug&#x60;, &#x60;plan_id&#x60;, or &#x60;kind&#x60; (&#x60;org&#x60; | &#x60;personal&#x60;) and records an immutable &#x60;platform_admin_audit&#x60; entry (&#x60;CR-030&#x60;). 
  ///
  /// Parameters:
  /// * [accountId] - Target account ULID.
  /// * [platformOrgUpdateRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformOrg] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformOrg>> updatePlatformOrg({ 
    required String accountId,
    required PlatformOrgUpdateRequest platformOrgUpdateRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/orgs/{accountId}'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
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
      _bodyData = jsonEncode(platformOrgUpdateRequest);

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

    PlatformOrg? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformOrg, PlatformOrg>(rawData, 'PlatformOrg', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformOrg>(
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

  /// Update a Platform subscription plan
  /// Updates an existing global subscription plan&#39;s display name, description, pricing, quotas/limits, HuGo Inference eligibility, default/public flags, or lifecycle status (&#x60;active&#x60; / &#x60;archived&#x60;), recording a hash-chained &#x60;audit_events&#x60; row (&#x60;CR-033&#x60;). Plans referenced by accounts are never destructively deleted and can be archived or reactivated cleanly. When &#x60;is_default: true&#x60; is set, clears &#x60;is_default&#x60; on any other plan of the same &#x60;kind&#x60;.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_plan, act: write}&#x60;). - Unknown plan IDs return &#x60;404 Not Found&#x60;. - Supports &#x60;Idempotency-Key&#x60; header deduplication. 
  ///
  /// Parameters:
  /// * [planId] - Stable plan identifier / slug (e.g. `free`, `pro`, `team`).
  /// * [updatePlatformPlanRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformPlan] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformPlan>> updatePlatformPlan({ 
    required String planId,
    required UpdatePlatformPlanRequest updatePlatformPlanRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/plans/{planId}'.replaceAll('{' r'planId' '}', Uri.encodeComponent(planId.toString()),);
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
      _bodyData = jsonEncode(updatePlatformPlanRequest);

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

    PlatformPlan? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformPlan, PlatformPlan>(rawData, 'PlatformPlan', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformPlan>(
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

  /// Update a Platform User display name or status (Platform Admin)
  /// Updates a user&#39;s display name or lifecycle status (&#x60;active&#x60;, &#x60;suspended&#x60;, &#x60;disabled&#x60;) from Platform Admin (&#x60;S57&#x60; Manage Users, &#x60;CR-034&#x60;), writing an immutable audit entry. Enforced strictly by Casbin &#x60;platform_org:write&#x60;. 
  ///
  /// Parameters:
  /// * [userId] - Target user ULID.
  /// * [platformUserUpdateRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformUser] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformUser>> updatePlatformUser({ 
    required String userId,
    required PlatformUserUpdateRequest platformUserUpdateRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/users/{userId}'.replaceAll('{' r'userId' '}', Uri.encodeComponent(userId.toString()),);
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
      _bodyData = jsonEncode(platformUserUpdateRequest);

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

    PlatformUser? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformUser, PlatformUser>(rawData, 'PlatformUser', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformUser>(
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

  /// Update or resend a pending platform user invite (Platform Admin)
  /// Updates the assigned plan, display name, or note on a pending invited user record, or resends the invite (&#x60;resend: true&#x60;, &#x60;CR-049&#x60;). Rejects claimed or revoked invites with &#x60;409 Conflict&#x60;. Enforced strictly by Casbin &#x60;platform_org:write&#x60;. 
  ///
  /// Parameters:
  /// * [inviteId] - Target user invite ULID.
  /// * [platformUserInviteUpdateRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformUserInvite] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformUserInvite>> updatePlatformUserInvite({ 
    required String inviteId,
    required PlatformUserInviteUpdateRequest platformUserInviteUpdateRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/invites/{inviteId}'.replaceAll('{' r'inviteId' '}', Uri.encodeComponent(inviteId.toString()),);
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
      _bodyData = jsonEncode(platformUserInviteUpdateRequest);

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

    PlatformUserInvite? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformUserInvite, PlatformUserInvite>(rawData, 'PlatformUserInvite', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformUserInvite>(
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

  /// Validate Platform Bifrost config
  /// Performs deterministic validation of a candidate platform-managed Bifrost config payload (syntax, &#x60;google_backend_mode&#x60;, Vertex project/region, routing/fallback/circuit-breaker bounds, no embedded plaintext keys, and strict &#x60;platform_managed&#x60; plane isolation) without mutating the active revision.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_bifrost, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [platformBifrostConfig] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformConfigValidationResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformConfigValidationResult>> validatePlatformBifrostConfig({ 
    required PlatformBifrostConfig platformBifrostConfig,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/bifrost/validate';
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
      _bodyData = jsonEncode(platformBifrostConfig);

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

    PlatformConfigValidationResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformConfigValidationResult, PlatformConfigValidationResult>(rawData, 'PlatformConfigValidationResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformConfigValidationResult>(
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

  /// Validate Platform OTel Collector config
  /// Performs deterministic validation of a candidate Platform OpenTelemetry Collector configuration without mutating the active revision, collector config file, or running process. Rejects malformed YAML, missing required sections (&#x60;health_check&#x60;, &#x60;otlp&#x60;, &#x60;exporters&#x60;, &#x60;service.pipelines&#x60;), invalid exporter/project settings, and embedded plaintext secrets. Never echoes or logs secret values.  - Enforced strictly by Casbin (&#x60;x-authz: {obj: platform_otel, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [platformOtelConfig] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PlatformConfigValidationResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PlatformConfigValidationResult>> validatePlatformOtelConfig({ 
    required PlatformOtelConfig platformOtelConfig,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/platform/otel/validate';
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
      _bodyData = jsonEncode(platformOtelConfig);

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

    PlatformConfigValidationResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PlatformConfigValidationResult, PlatformConfigValidationResult>(rawData, 'PlatformConfigValidationResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PlatformConfigValidationResult>(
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
