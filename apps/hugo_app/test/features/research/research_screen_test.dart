// Ticket: CAP-RESEARCH-FL
import 'dart:async';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/repos/bot_repository.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/features/research/research.dart';
import 'package:hugo_app/realtime/event_stream.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeResearchApi implements ResearchApi {
  _FakeResearchApi({
    List<ResearchBundle>? initialBundles,
    this.listCompleter,
    this.failWith,
  }) : bundles = List<ResearchBundle>.from(initialBundles ?? <ResearchBundle>[]);

  final List<ResearchBundle> bundles;
  final Completer<ResearchBundleList>? listCompleter;
  Object? failWith;
  CreateResearchBundleRequest? lastCreateRequest;

  Response<T> _ok<T>(T data, String path) => Response<T>(
        data: data,
        statusCode: 200,
        requestOptions: RequestOptions(path: path),
      );

  @override
  Future<Response<ResearchBundleList>> listResearchBundles({
    String? cursor,
    int? limit = 50,
    String? botId,
    ResearchStatus? status,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    if (listCompleter != null) {
      return _ok(await listCompleter!.future, '/api/v1/research/bundles');
    }
    if (failWith != null) throw failWith!;
    return _ok(
      ResearchBundleList(items: List<ResearchBundle>.from(bundles)),
      '/api/v1/research/bundles',
    );
  }

  @override
  Future<Response<ResearchBundleDetail>> getResearchBundle({
    required String id,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final b = bundles.firstWhere((e) => e.id == id);
    final now = DateTime.utc(2026, 12, 12, 12, 0);
    return _ok(
      ResearchBundleDetail(
        id: b.id,
        botId: b.botId,
        title: b.title,
        query: b.query,
        status: b.status,
        subQuestions: b.subQuestions,
        contradictions: b.contradictions,
        artifactFormat: b.artifactFormat,
        storageTier: b.storageTier,
        sourceCount: 2,
        noteCount: 1,
        sources: <GathererSource>[
          GathererSource(
            id: 'src_1',
            bundleId: b.id,
            sourceKind: ResearchSourceKind.web,
            uri: 'https://docs.vendor-a.test/security',
            title: 'Vendor A Security Spec',
            snapshotBlobSha: 'sha256_abc123',
            tainted: false,
            fetchedAt: now,
          ),
          GathererSource(
            id: 'src_2',
            bundleId: b.id,
            sourceKind: ResearchSourceKind.web,
            uri: 'https://blog.thirdparty.test/review',
            title: 'Third-Party Blog',
            snapshotBlobSha: 'sha256_def456',
            tainted: true,
            fetchedAt: now,
          ),
        ],
        notes: <GathererNote>[
          GathererNote(
            id: 'note_1',
            bundleId: b.id,
            sourceId: 'src_1',
            subQuestionIdx: 0,
            claim: 'Vendor A enforces AES-256-GCM at rest.',
            excerpt: 'All tenant volumes use AES-256-GCM.',
            confidence: ResearchNoteConfidence.high,
            createdAt: now,
          ),
        ],
        createdAt: b.createdAt,
        updatedAt: b.updatedAt,
      ),
      '/api/v1/research/bundles/$id',
    );
  }

  @override
  Future<Response<ResearchBundleDetail>> createResearchBundle({
    required CreateResearchBundleRequest createResearchBundleRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final now = DateTime.utc(2026, 12, 12, 12, 30);
    lastCreateRequest = createResearchBundleRequest;
    final detail = ResearchBundleDetail(
      id: 'res_${bundles.length + 1}',
      botId: createResearchBundleRequest.botId,
      title: createResearchBundleRequest.title,
      query: createResearchBundleRequest.query,
      status: ResearchStatus.gathering,
      subQuestions: const <String>['Sub-question 1'],
      contradictions: const <ResearchContradiction>[],
      artifactFormat:
          createResearchBundleRequest.artifactFormat ?? ResearchArtifactFormat.md,
      storageTier: StorageTier.cloud,
      sources: const <GathererSource>[],
      notes: const <GathererNote>[],
      createdAt: now,
      updatedAt: now,
    );
    bundles.insert(
      0,
      ResearchBundle(
        id: detail.id,
        botId: detail.botId,
        title: detail.title,
        query: detail.query,
        status: detail.status,
        subQuestions: detail.subQuestions,
        contradictions: detail.contradictions,
        artifactFormat: detail.artifactFormat,
        storageTier: detail.storageTier,
        createdAt: now,
        updatedAt: now,
      ),
    );
    return _ok(detail, '/api/v1/research/bundles');
  }

  @override
  Future<Response<ResearchBundle>> cancelResearchBundle({
    required String id,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final idx = bundles.indexWhere((b) => b.id == id);
    final updated = bundles[idx].copyWith(status: ResearchStatus.failed);
    bundles[idx] = updated;
    return _ok(updated, '/api/v1/research/bundles/$id/cancel');
  }

  @override
  Future<Response<String>> exportResearchArtifact({
    required String id,
    ResearchArtifactFormat? format,
    bool? redirect,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final f = format ?? ResearchArtifactFormat.md;
    return _ok(
      '# Compiled ${f.value.toUpperCase()} Report for $id',
      '/api/v1/research/bundles/$id/export',
    );
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

List<ResearchBundle> _seededBundles() {
  final now = DateTime.utc(2026, 12, 12, 10, 0);
  return <ResearchBundle>[
    ResearchBundle(
      id: 'res_sec_1',
      botId: 'bot_atlas',
      title: 'Cloud Storage Encryption Audit',
      query: 'Compare encryption and key rotation controls across cloud providers.',
      status: ResearchStatus.gathering,
      subQuestions: const <String>[
        'What cipher is used at rest?',
        'How is customer-managed KMS rotation handled?',
      ],
      contradictions: <ResearchContradiction>[
        ResearchContradiction(
          topic: 'Key Rotation Window',
          claimA: 'Rotates every 90 days',
          sourceA: 'src_1',
          claimB: 'Rotates annually',
          sourceB: 'src_2',
          resolution: 'Official docs supersede blog post.',
        ),
      ],
      artifactFormat: ResearchArtifactFormat.md,
      storageTier: StorageTier.cloud,
      sourceCount: 2,
      noteCount: 1,
      createdAt: now,
      updatedAt: now,
    ),
  ];
}

ShellPermissions _writerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>['research:read', 'research:write'],
      },
    );

ShellPermissions _viewerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>['research:read'],
      },
    );

const String _kAtlasBotUlid = '01J00000000000000000000001';

Future<void> _pumpResearch(
  WidgetTester tester, {
  required _FakeResearchApi api,
  required ShellPermissions perms,
  StreamController<HugoEvent>? eventsController,
  List<Bot>? bots,
}) async {
  tester.view.physicalSize = const Size(1280, 1800);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(() {
    tester.view.resetPhysicalSize();
    tester.view.resetDevicePixelRatio();
  });

  final seededBots = bots ??
      <Bot>[
        Bot(id: _kAtlasBotUlid, name: 'Atlas'),
      ];

  await tester.pumpWidget(
    ProviderScope(
      key: UniqueKey(),
      overrides: [
        researchApiProvider.overrideWithValue(api),
        shellPermissionsProvider.overrideWith((ref) async => perms),
        botsSnapshotProvider.overrideWith(
          (ref) => Stream<CachedSnapshot<List<Bot>>>.value(
            CachedSnapshot<List<Bot>>(
              data: seededBots,
              source: DataSource.network,
            ),
          ),
        ),
        if (eventsController != null)
          allEventsProvider.overrideWith((ref) => eventsController.stream)
        else
          allEventsProvider.overrideWith((ref) => const Stream<HugoEvent>.empty()),
      ],
      child: MaterialApp(
        theme: HugoTheme.dark(),
        home: const Scaffold(body: ResearchScreen()),
      ),
    ),
  );
}

void main() {
  testWidgets(
    'CAP-RESEARCH-FL AC1 renders all 5 states, sub-questions, snapshots, contradictions, live events, and exports MD/HTML/PDF',
    (WidgetTester tester) async {
      final completer = Completer<ResearchBundleList>();
      await _pumpResearch(
        tester,
        api: _FakeResearchApi(listCompleter: completer),
        perms: _writerPerms(),
      );
      await tester.pump();
      expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
      completer.complete(ResearchBundleList(items: _seededBundles()));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);

      // Empty
      await _pumpResearch(
        tester,
        api: _FakeResearchApi(initialBundles: const <ResearchBundle>[]),
        perms: _writerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      // Error
      await _pumpResearch(
        tester,
        api: _FakeResearchApi(failWith: StateError('500')),
        perms: _writerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      // Offline
      await _pumpResearch(
        tester,
        api: _FakeResearchApi(failWith: const SocketException('offline')),
        perms: _writerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);

      // Ready + sub-questions + source snapshots + contradictions + live event + exports
      final events = StreamController<HugoEvent>.broadcast();
      addTearDown(events.close);
      final api = _FakeResearchApi(initialBundles: _seededBundles());
      await _pumpResearch(
        tester,
        api: api,
        perms: _writerPerms(),
        eventsController: events,
      );
      await tester.pumpAndSettle();

      expect(find.textContaining('What cipher is used at rest?'), findsOneWidget);
      expect(find.textContaining('sha256_abc123'), findsOneWidget);
      expect(find.textContaining('Key Rotation Window'), findsOneWidget);
      expect(find.text('Untrusted'), findsOneWidget);
      expect(find.text('Verified'), findsOneWidget);

      // Exports: MD, HTML, PDF
      await tester.tap(find.byKey(const ValueKey<String>('research-export-md')));
      await tester.pumpAndSettle();
      expect(find.textContaining('# Compiled MD Report'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey<String>('research-export-html')));
      await tester.pumpAndSettle();
      expect(find.textContaining('# Compiled HTML Report'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey<String>('research-export-pdf')));
      await tester.pumpAndSettle();
      expect(find.textContaining('# Compiled PDF Report'), findsOneWidget);

      // Live research.bundle.updated stream event updates status to Done
      events.add(
        ResearchBundleUpdatedEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_1',
          seq: 1,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 13, 0),
          data: const ResearchBundleUpdatedData(
            bundleId: 'res_sec_1',
            status: 'done',
            sourcesCount: 4,
            notesCount: 6,
            subQuestionsDone: 2,
            subQuestionsTotal: 2,
            artifactFormat: 'md',
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('Done'), findsWidgets);
    },
  );

  testWidgets(
    'CAP-RESEARCH-FL AC2 exercises every S35 clickable key and enforces viewer permission gating',
    (WidgetTester tester) async {
      final api = _FakeResearchApi(initialBundles: _seededBundles());
      await _pumpResearch(tester, api: api, perms: _writerPerms());
      await tester.pumpAndSettle();

      // ResearchModeLaunchChip toggle
      await tester.tap(
        find.byKey(const ValueKey<String>('chat-mode-research-toggle')),
      );
      await tester.pumpAndSettle();
      expect(find.text('Research Mode: On'), findsOneWidget);

      // research-new-btn -> create bundle
      await tester.tap(find.byKey(const ValueKey<String>('research-new-btn')));
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const ValueKey<String>('research-title-input')),
        'API Gateway Benchmark',
      );
      await tester.enterText(
        find.byKey(const ValueKey<String>('research-query-input')),
        'Compare p99 latency and TLS overhead',
      );
      await tester.tap(
        find.byKey(const ValueKey<String>('research-launch-submit')),
      );
      await tester.pumpAndSettle();
      expect(find.textContaining('API Gateway Benchmark'), findsWidgets);
      expect(api.lastCreateRequest?.botId, equals(_kAtlasBotUlid));

      // Empty state allows opening research-new-form directly
      final emptyApi = _FakeResearchApi(initialBundles: const <ResearchBundle>[]);
      await _pumpResearch(tester, api: emptyApi, perms: _writerPerms());
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey<String>('research-new-btn')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey<String>('research-new-form')), findsOneWidget);

      // Re-pump ready state for cancel & viewer assertions
      await _pumpResearch(tester, api: api, perms: _writerPerms());
      await tester.pumpAndSettle();

      // research-bundle-row-<id> & research-cancel-btn
      await tester.tap(
        find.byKey(const ValueKey<String>('research-bundle-row-res_sec_1')),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey<String>('research-cancel-btn')));
      await tester.pumpAndSettle();
      expect(find.textContaining('Cancelled research run'), findsOneWidget);

      // Viewer permission gating hides write controls
      await _pumpResearch(
        tester,
        api: _FakeResearchApi(initialBundles: _seededBundles()),
        perms: _viewerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey<String>('research-new-btn')), findsNothing);
      expect(
        find.byKey(const ValueKey<String>('research-cancel-btn')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey<String>('research-export-md')),
        findsOneWidget,
      );
    },
  );

  test(
    'CAP-RESEARCH-FL AC3 enforces NFR-1 and feature isolation rules',
    () {
      final dir = Directory('lib/features/research');
      final files = dir
          .listSync(recursive: true)
          .whereType<File>()
          .where((f) => f.path.endsWith('.dart'))
          .toList();
      expect(files, isNotEmpty);
      final forbidden = RegExp(
        r'(\brole\s*==|\bisAdmin\b|\bisOwner\b|factory\s+\w+\.fromJson|package:http/|Dio\s*\(|features/(?!research/))',
      );
      for (final file in files) {
        expect(forbidden.hasMatch(file.readAsStringSync()), isFalse);
      }
    },
  );
}
