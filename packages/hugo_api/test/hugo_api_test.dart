import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_api/src/deserialize.dart';
import 'package:test/test.dart';

class _MockAdapter implements HttpClientAdapter {
  _MockAdapter(this._handler);

  final ResponseBody Function(RequestOptions options) _handler;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    return _handler(options);
  }

  @override
  void close({bool force = false}) {}
}

void main() {
  group('HugoApi generated client', () {
    test('constructs client and exposes tag APIs', () {
      final api = HugoApi(basePathOverride: 'https://hugo.localtest.me');
      expect(api.dio.options.baseUrl, equals('https://hugo.localtest.me'));
      expect(api.getBotsApi(), isA<BotsApi>());
      expect(api.getHealthApi(), isA<HealthApi>());
      expect(api.getAuthApi(), isA<AuthApi>());
    });

    test('FleetReport round-trips JSON including build field', () {
      final row = FleetServiceRow(
        service: 'hugo-cloud-api',
        program: 'Platform',
        module: 'API',
        kind: 'gateway',
        status: 'up',
        version: '0.1.0.1.abcdef123',
        build: '1',
        versionMatch: true,
      );
      final report = FleetReport(
        status: 'ok',
        service: 'hugo-cloud-api',
        mode: 'live',
        checkedAt: '2026-12-10T00:00:00Z',
        version: '0.1.0.1.abcdef123',
        build: '1',
        allUp: true,
        allVersionMatch: true,
        totalServices: 1,
        upServices: 1,
        matchedServices: 1,
        services: [row],
        runnerd: const [],
      );

      final decoded = FleetReport.fromJson(report.toJson());
      expect(decoded.version, equals('0.1.0.1.abcdef123'));
      expect(decoded.build, equals('1'));
      expect(decoded.services.single.build, equals('1'));
      expect(decoded.allVersionMatch, isTrue);
    });

    test('Problem round-trips JSON', () {
      final problem = Problem(
        type: 'about:blank',
        title: 'Not Implemented',
        status: 501,
        code: 'not_implemented',
        detail: 'planned',
      );
      final decoded = Problem.fromJson(problem.toJson());
      expect(decoded.status, equals(501));
      expect(decoded.code, equals('not_implemented'));
    });

    test('Me and MyPermissions round-trip typed JSON through MeApi', () async {
      final mePayload = <String, Object?>{
        'id': '01J00000000000000000000001',
        'user_id': '01J00000000000000000000001',
        'sub': 'user:01J00000000000000000000001',
        'email': 'owner@acme.test',
        'display_name': 'Owner Acme',
        'account_id': '01J00000000000000000000010',
        'account_slug': 'acme',
        'acct': '01J00000000000000000000010',
        'domain': 'acct:01J00000000000000000000010',
        'session_id': 'sid_123',
      };
      final permsPayload = <String, Object?>{
        'sub': 'user:01J00000000000000000000001',
        'account_id': '01J00000000000000000000010',
        'domain': 'acct:01J00000000000000000000010',
        'permissions': <Object?>[
          <String, Object?>{'obj': 'bot', 'act': 'read'},
          <String, Object?>{'obj': 'self', 'act': 'read'},
        ],
      };

      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = _MockAdapter((options) {
          expect(options.method, equals('GET'));
          if (options.path == '/api/v1/me') {
            return ResponseBody.fromString(
              jsonEncode(mePayload),
              200,
              headers: <String, List<String>>{
                Headers.contentTypeHeader: <String>[Headers.jsonContentType],
              },
            );
          }
          expect(options.path, equals('/api/v1/me/permissions'));
          return ResponseBody.fromString(
            jsonEncode(permsPayload),
            200,
            headers: <String, List<String>>{
              Headers.contentTypeHeader: <String>[Headers.jsonContentType],
            },
          );
        });

      final api = HugoApi(dio: dio);
      final meResp = await api.getMeApi().getMe();
      expect(meResp.statusCode, equals(200));
      expect(meResp.data, isA<Me>());
      expect(meResp.data!.email, equals('owner@acme.test'));
      expect(meResp.data!.accountId, equals('01J00000000000000000000010'));
      expect(meResp.data!.accountSlug, equals('acme'));

      final permsResp = await api.getMeApi().getMyPermissions();
      expect(permsResp.statusCode, equals(200));
      expect(permsResp.data, isA<MyPermissions>());
      expect(permsResp.data!.permissions, hasLength(2));
      expect(permsResp.data!.permissions.first.obj, equals('bot'));
      expect(permsResp.data!.permissions.first.act, equals('read'));
    });

    test('Entitlements and PutEntitlementOverridesRequest round-trip typed JSON through EntitlementsApi', () async {
      final entPayload = <String, Object?>{
        'account_id': '01J00000000000000000000010',
        'plan_id': 'pro',
        'plan_name': 'Pro',
        'limits': <String, Object?>{
          'max_bots': 10,
          'max_companions': 8,
          'max_always_on': 1,
          'allowed_sizes': <Object?>['small', 'standard', 'large'],
          'allowed_providers': <Object?>['docker', 'e2b', 'fly'],
          'computer_hours_per_mo': 100,
          'max_routines_per_bot': 50,
          'inference_credit_usd': 50.0,
        },
        'plan_defaults': <String, Object?>{
          'max_bots': 10,
          'max_companions': 3,
          'max_always_on': 1,
          'allowed_sizes': <Object?>['small', 'standard'],
          'allowed_providers': <Object?>['docker', 'e2b', 'fly'],
          'computer_hours_per_mo': 100,
          'max_routines_per_bot': 50,
          'inference_credit_usd': 50.0,
        },
        'usage': <String, Object?>{
          'bots': 4,
          'companions': 2,
          'managed_companions': 2,
          'own_provider_companions': 0,
          'local_docker_computers': 1,
          'always_on': 1,
          'computer_hours_used': 12.5,
          'routines_max_per_bot': 2,
          'inference_credit_used_usd': 8.25,
        },
        'overrides': <Object?>[
          <String, Object?>{
            'key': 'max_companions',
            'value': 8,
            'set_by': 'user:01J00000000000000000000011',
            'reason': 'Q4 pilot expansion',
            'set_at': '2026-12-12T15:00:00Z',
          },
        ],
        'member_allocations': <Object?>[
          <String, Object?>{
            'user_id': '01J00000000000000000000003',
            'max_companions': 2,
          },
        ],
      };

      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = _MockAdapter((options) {
          if (options.method == 'GET') {
            expect(options.path, equals('/api/v1/entitlements'));
          } else {
            expect(options.method, equals('PUT'));
            expect(
              options.path,
              equals('/api/v1/admin/accounts/01J00000000000000000000010/entitlement-overrides'),
            );
          }
          return ResponseBody.fromString(
            jsonEncode(entPayload),
            200,
            headers: <String, List<String>>{
              Headers.contentTypeHeader: <String>[Headers.jsonContentType],
            },
          );
        });

      final api = HugoApi(dio: dio);
      final getResp = await api.getEntitlementsApi().getEntitlements();
      expect(getResp.statusCode, equals(200));
      expect(getResp.data, isA<Entitlements>());
      expect(getResp.data!.planId, equals('pro'));
      expect(getResp.data!.limits.maxCompanions, equals(8));
      expect(getResp.data!.planDefaults.maxCompanions, equals(3));
      expect(getResp.data!.usage.companions, equals(2));
      expect(getResp.data!.overrides.single.key, equals('max_companions'));
      expect(getResp.data!.memberAllocations.single.maxCompanions, equals(2));

      final putResp = await api.getEntitlementsApi().putEntitlementOverrides(
        accountId: '01J00000000000000000000010',
        putEntitlementOverridesRequest: PutEntitlementOverridesRequest(
          reason: 'Q4 pilot expansion',
          overrides: <String, Object?>{'max_companions': 8},
        ),
      );
      expect(putResp.statusCode, equals(200));
      expect(putResp.data, isA<Entitlements>());
      expect(putResp.data!.limits.maxCompanions, equals(8));
    });

    test('untyped type: object API responses deserialize nested objects, arrays, primitives, and nulls', () async {
      final payload = <String, Object?>{
        'id': 'usr_acme_owner',
        'email': 'owner@acme.test',
        'active': true,
        'login_count': 7,
        'score': 99.5,
        'avatar_url': null,
        'account': <String, Object?>{
          'slug': 'acme',
          'plan': 'pro',
          'deleted_at': null,
          'limits': <String, Object?>{'max_companions': 5, 'allow_null': null},
        },
        'roles': <Object?>[
          'owner',
          null,
          42,
          <String, Object?>{'scope': 'org', 'override': null},
        ],
      };

      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = _MockAdapter((options) {
          expect(options.method, equals('GET'));
          expect(options.path, equals('/api/v1/public/openapi.json'));
          return ResponseBody.fromString(
            jsonEncode(payload),
            200,
            headers: <String, List<String>>{
              Headers.contentTypeHeader: <String>[Headers.jsonContentType],
            },
          );
        });

      final api = HugoApi(dio: dio);
      final response = await api.getPublicApi().getPublicOpenAPIJSON();

      expect(response.statusCode, equals(200));
      expect(response.data, isA<Map<String, Object?>>());
      expect(response.data, equals(payload));
      expect(response.data!['avatar_url'], isNull);
      expect(response.data!['active'], isTrue);
      expect(response.data!['login_count'], equals(7));
      expect(response.data!['score'], equals(99.5));
      expect(
        (response.data!['account'] as Map<String, Object?>)['deleted_at'],
        isNull,
      );
      expect(
        (response.data!['roles'] as List<Object?>)[1],
        isNull,
      );
    });

    test('untyped type: object request bodies and list-of-object models preserve null values', () async {
      Map<String, Object?>? capturedRequest;
      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = _MockAdapter((options) {
          if (options.path == '/api/v1/inference/chat/completions') {
            final decodedReq = options.data is String
                ? jsonDecode(options.data as String) as Map<String, dynamic>
                : options.data as Map<String, dynamic>;
            capturedRequest = decodedReq.cast<String, Object?>();
            return ResponseBody.fromString(
              jsonEncode(<String, Object?>{
                'id': 'chatcmpl_1',
                'choices': <Object?>[
                  <String, Object?>{
                    'index': 0,
                    'finish_reason': null,
                    'message': <String, Object?>{'role': 'assistant', 'content': 'ok'},
                  },
                ],
                'usage': null,
              }),
              200,
              headers: <String, List<String>>{
                Headers.contentTypeHeader: <String>[Headers.jsonContentType],
              },
            );
          }
          return ResponseBody.fromString(
            jsonEncode(<String, Object?>{
              'items': <Object?>[
                <String, Object?>{
                  'id': 'plan_pro',
                  'name': 'Pro',
                  'entitlements': <String, Object?>{
                    'cost_micros': 1200,
                    'error': null,
                    'meta': <String, Object?>{'model': 'claude', 'note': null},
                  },
                },
              ],
            }),
            200,
            headers: <String, List<String>>{
              Headers.contentTypeHeader: <String>[Headers.jsonContentType],
            },
          );
        });

      final api = HugoApi(dio: dio);

      final chatResp = await api.getInferenceApi().createChatCompletion(
        requestBody: <String, Object?>{
          'model': 'gpt-4.1',
          'stop': null,
          'messages': <Object?>[
            <String, Object?>{'role': 'user', 'content': 'hello'},
          ],
        },
      );
      expect(capturedRequest?['stop'], isNull);
      expect(chatResp.data?['id'], equals('chatcmpl_1'));
      expect(chatResp.data?['usage'], isNull);

      final plansResp = await api.getPlatformApi().listPlans();
      expect(plansResp.data, isNotNull);
      expect(plansResp.data!.items.single.entitlements['error'], isNull);
      expect(plansResp.data!.items.single.entitlements['cost_micros'], equals(1200));
    });

    test('deserialize handles untyped List<Object?> and Set<Object?> with primitives, nulls, and nested maps', () {
      final rawList = <dynamic>[
        1,
        'two',
        null,
        <String, dynamic>{'k': null},
      ];
      final decodedList = deserialize<List<Object?>, Object?>(rawList, 'List<Object?>');
      expect(decodedList, isA<List<Object?>>());
      expect(decodedList, equals(<Object?>[1, 'two', null, <String, Object?>{'k': null}]));
      expect(decodedList[2], isNull);
      expect((decodedList[3] as Map<String, dynamic>)['k'], isNull);

      final rawSet = <dynamic>{1, 'two', null};
      final decodedSet = deserialize<Set<Object?>, Object?>(rawSet, 'Set<Object?>');
      expect(decodedSet, isA<Set<Object?>>());
      expect(decodedSet, equals(<Object?>{1, 'two', null}));

      final jsonDecodedSet = deserialize<Set<Object?>, Object?>(
        jsonDecode('["two", 1, null]'),
        'Set<Object?>',
      );
      expect(jsonDecodedSet, isA<Set<Object?>>());
      expect(jsonDecodedSet, equals(<Object?>{'two', 1, null}));
    });

    test('deserialize decodes ClientPlatform enum without falling through to ClientVersionPolicy', () {
      expect(
        deserialize<ClientPlatform, ClientPlatform>('web', 'ClientPlatform'),
        equals(ClientPlatform.web),
      );
      expect(
        deserialize<ClientPlatform, ClientPlatform>('hugod', 'ClientPlatform'),
        equals(ClientPlatform.hugod),
      );
      expect(
        deserialize<ClientPlatform, ClientPlatform>(ClientPlatform.macos, 'ClientPlatform'),
        equals(ClientPlatform.macos),
      );
      expect(
        () => deserialize<ClientPlatform, ClientPlatform>('unknown-os', 'ClientPlatform'),
        throwsFormatException,
      );
    });

    test('LoginRequest, 202 ChooserChallenge, ChooseAccountRequest, and Session round-trip over Dio', () async {
      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = _MockAdapter((options) {
          if (options.path == '/api/v1/auth/login') {
            return ResponseBody.fromString(
              jsonEncode(<String, Object?>{
                'chooser_ticket': 'ct_roundtrip_1',
                'expires_in': 300,
                'expires_at': '2026-12-12T12:05:00Z',
                'accounts': <Object?>[
                  <String, Object?>{
                    'account_id': '01J00000000000000000000010',
                    'account_slug': 'acme',
                    'user_id': '01J00000000000000000000002',
                  },
                  <String, Object?>{
                    'account_id': '01J00000000000000000000020',
                    'account_slug': 'globex',
                    'user_id': '01J00000000000000000000002',
                  },
                ],
              }),
              202,
              headers: <String, List<String>>{
                Headers.contentTypeHeader: <String>[Headers.jsonContentType],
              },
            );
          }
          return ResponseBody.fromString(
            jsonEncode(<String, Object?>{
              'session_id': '01J00000000000000000000099',
              'account_id': '01J00000000000000000000020',
              'account_slug': 'globex',
              'user_id': '01J00000000000000000000002',
              'access_token': 'at_chosen_1',
              'refresh_token': 'rt_chosen_1',
              'token_type': 'Bearer',
              'expires_in': 900,
            }),
            200,
            headers: <String, List<String>>{
              Headers.contentTypeHeader: <String>[Headers.jsonContentType],
            },
          );
        });

      final api = HugoApi(dio: dio);
      final req = LoginRequest.fromJson(<String, dynamic>{
        'auth_type': 'sso',
        'idp': 'fake',
        'id_token': 'fake_tok',
        'nonce': 'n1',
      });
      final rawLoginResp = await api.dio.request<Object>(
        r'/api/v1/auth/login',
        data: jsonEncode(req),
        options: Options(method: 'POST', contentType: 'application/json'),
      );
      expect(rawLoginResp.statusCode, equals(202));
      final challenge = ChooserChallenge.fromJson(
        Map<String, dynamic>.from(rawLoginResp.data! as Map),
      );
      expect(challenge.chooserTicket, equals('ct_roundtrip_1'));
      expect(challenge.expiresIn, equals(300));
      expect(challenge.accounts, hasLength(2));
      expect(challenge.accounts[1].accountSlug, equals('globex'));

      final chosenResp = await api.getAuthApi().chooseAccount(
        chooseAccountRequest: ChooseAccountRequest.fromJson(<String, dynamic>{
          'chooser_ticket': challenge.chooserTicket,
          'account_id': challenge.accounts[1].accountId,
        }),
        idempotencyKey: 'idem_dart_choose_1',
      );
      expect(chosenResp.statusCode, equals(200));
      expect(chosenResp.data?.accessToken, equals('at_chosen_1'));
      expect(chosenResp.data?.accountId, equals('01J00000000000000000000020'));
    });
  });
}
