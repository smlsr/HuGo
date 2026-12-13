//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/list_showcase_templates200_response.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/showcase_plan.dart';
import 'package:hugo_api/src/model/showcase_plan_request.dart';
import 'package:hugo_api/src/model/showcase_realm.dart';
import 'package:hugo_api/src/model/showcase_template.dart';

class ShowcaseApi {

  final Dio _dio;

  const ShowcaseApi(this._dio);

  /// Get a showcase template
  /// Returns one template: the verbatim website copy, variables, resolved tool bindings (with the policy action kind each tool is gated as), skills, prerequisites, bots, optional channel, routines (triggers, multi-stage DAG steps), policy rules and outputs.  - Enforced by Casbin (&#x60;x-authz: {obj: showcase_template, act: read}&#x60;). - Unknown &#x60;templateId&#x60; returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [templateId] - Showcase template id, for example `founder-ops`.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ShowcaseTemplate] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ShowcaseTemplate>> getShowcaseTemplate({ 
    required String templateId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/showcase-templates/{templateId}'.replaceAll('{' r'templateId' '}', Uri.encodeComponent(templateId.toString()),);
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

    ShowcaseTemplate? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ShowcaseTemplate, ShowcaseTemplate>(rawData, 'ShowcaseTemplate', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ShowcaseTemplate>(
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

  /// List showcase bot task templates
  /// Lists the first-class bot and task templates for every hugo.smldev.net use case (AT HOME, AT WORK, FOR BUILDERS, FOR FOUNDERS), in the website&#39;s order.  - Templates are a read-only, versioned catalog compiled into the cloud binary   (&#x60;internal/roster/showcase/manifests/_*.yaml&#x60;); every template is validated against   the integration catalog, schedule parser, DAG validator and CEL compiler at load. - Enforced by Casbin (&#x60;x-authz: {obj: showcase_template, act: read}&#x60;) in domain &#x60;acct:&lt;account_id&gt;&#x60;. - &#x60;realm&#x60; filters to one website realm; an unknown realm returns &#x60;422 validation_failed&#x60;. 
  ///
  /// Parameters:
  /// * [realm] - Website realm to filter by.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListShowcaseTemplates200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListShowcaseTemplates200Response>> listShowcaseTemplates({ 
    ShowcaseRealm? realm,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/showcase-templates';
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
      if (realm != null) r'realm': realm,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    ListShowcaseTemplates200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListShowcaseTemplates200Response, ListShowcaseTemplates200Response>(rawData, 'ListShowcaseTemplates200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListShowcaseTemplates200Response>(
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

  /// Render a showcase template into a creation plan
  /// Renders a template with variable overrides into the ordered list of existing API calls that instantiate it: &#x60;importBot&#x60; for each bot, one &#x60;putPolicyRules&#x60; (applied before any channel or routine so org &#x60;ask&#x60;/&#x60;deny&#x60; guardrails are live first; &#x60;D-079&#x60;), optional &#x60;createChannel&#x60;, and &#x60;createRoutine&#x60; for each routine. Rendering has no side effects; the caller (Web, Flutter, &#x60;hugo showcase create&#x60;, or any API client) executes the steps with its own credentials, so each step is authorized by that step&#39;s own &#x60;x-authz&#x60;.  - Bodies may contain &#x60;{{bots.&lt;key&gt;.id}}&#x60; / &#x60;{{channel.id}}&#x60; references to ids   created by earlier steps (listed in &#x60;requires&#x60;); the client substitutes them. - Credentials and secrets are never part of a plan; they are listed in &#x60;prerequisites&#x60;. - Enforced by Casbin (&#x60;x-authz: {obj: showcase_template, act: read}&#x60;). - Unknown &#x60;templateId&#x60; returns &#x60;404 not_found&#x60;; an unknown variable, a wrong type,   template delimiters (&#x60;{{&#x60;/&#x60;}}&#x60;), an invalid rendered schedule/DAG/check, or a value   unsafe inside a policy expression returns &#x60;422 validation_failed&#x60;. 
  ///
  /// Parameters:
  /// * [templateId] - Showcase template id, for example `founder-ops`.
  /// * [showcasePlanRequest] - Optional typed variable overrides; omitted variables use their defaults.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ShowcasePlan] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ShowcasePlan>> planShowcaseTemplate({ 
    required String templateId,
    ShowcasePlanRequest? showcasePlanRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/showcase-templates/{templateId}/plan'.replaceAll('{' r'templateId' '}', Uri.encodeComponent(templateId.toString()),);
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
      _bodyData = jsonEncode(showcasePlanRequest);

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

    ShowcasePlan? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ShowcasePlan, ShowcasePlan>(rawData, 'ShowcasePlan', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ShowcasePlan>(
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
