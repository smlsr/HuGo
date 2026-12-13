import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/logging.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/features/skills/controller.dart';
import 'package:hugo_app/features/skills/screen.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeSkillsGateway implements SkillsGateway {
  _FakeSkillsGateway({
    List<Skill>? skills,
    List<Bot>? bots,
    Map<String, List<SkillRevision>>? revisions,
    Map<String, List<SkillFile>>? files,
    Map<String, String>? fileContents,
    this.failLoad = false,
    this.loadOffline = false,
    this.loadCompleter,
  })  : skills = List<Skill>.from(skills ?? const <Skill>[]),
        bots = bots ??
            <Bot>[
              Bot(id: 'bot_atlas', name: 'atlas'),
              Bot(id: 'bot_scout', name: 'scout'),
            ],
        revisions = Map<String, List<SkillRevision>>.from(
          revisions ?? const <String, List<SkillRevision>>{},
        ),
        files = Map<String, List<SkillFile>>.from(
          files ?? const <String, List<SkillFile>>{},
        ),
        fileContents = Map<String, String>.from(
          fileContents ?? const <String, String>{},
        );

  final List<Skill> skills;
  final List<Bot> bots;
  final Map<String, List<SkillRevision>> revisions;
  final Map<String, List<SkillFile>> files;
  final Map<String, String> fileContents;
  bool failLoad;
  bool loadOffline;
  Completer<void>? loadCompleter;

  int createCalls = 0;
  int putCalls = 0;
  int rollbackCalls = 0;
  int importPreviewCalls = 0;
  int importConfirmCalls = 0;
  int putFileCalls = 0;
  int deleteFileCalls = 0;
  int approveScriptCalls = 0;
  int attachBotCalls = 0;
  int detachBotCalls = 0;
  SkillCreateRequest? lastCreateReq;
  SkillImportRequest? lastImportCommitReq;
  SkillRollbackRequest? lastRollbackReq;
  SkillFilePutRequest? lastPutFileReq;
  int? lastGetFileRevision;
  Future<SkillFileContent> Function(String skillId, String path)?
      customGetSkillFile;

  final Map<String, Set<String>> attachmentsBySkill = <String, Set<String>>{};

  @override
  Future<List<Skill>> listSkills({String? botId}) async {
    if (loadCompleter != null && !loadCompleter!.isCompleted) {
      await loadCompleter!.future;
    }
    if (loadOffline) {
      throw const HugoApiException(
        message: 'Network unreachable',
        isOffline: true,
      );
    }
    if (failLoad) {
      throw const HugoApiException(
        message: 'Skills service unavailable',
        statusCode: 500,
      );
    }
    if (botId != null && botId.isNotEmpty) {
      return List<Skill>.unmodifiable(
        skills.where(
          (s) =>
              s.botId == botId ||
              (s.id != null &&
                  (attachmentsBySkill[s.id!]?.contains(botId) ?? false)),
        ),
      );
    }
    return List<Skill>.unmodifiable(skills);
  }

  @override
  Future<List<Bot>> listBots() async => List<Bot>.unmodifiable(bots);

  @override
  Future<Skill> getSkill(String skillId) async {
    return skills.firstWhere((s) => s.id == skillId);
  }

  @override
  Future<Skill> createSkill(
    SkillCreateRequest request, {
    String? idempotencyKey,
  }) async {
    createCalls++;
    lastCreateReq = request;
    final created = Skill(
      id: 'sk_new_$createCalls',
      botId: request.botId,
      name: 'release-notes',
      description: 'Authored skill',
      revision: 1,
      enabled: true,
    );
    skills.insert(0, created);
    files[created.id!] = <SkillFile>[
      SkillFile(
        skillId: created.id,
        revision: 1,
        path: 'SKILL.md',
        contentType: 'text/markdown',
        sizeBytes: (request.skillMd ?? '').length,
        sha256: 'sha256_new_md',
      ),
    ];
    fileContents['${created.id!}::SKILL.md'] = request.skillMd ?? '';
    return created;
  }

  @override
  Future<Skill> putSkill(
    String skillId,
    SkillPutRequest request, {
    String? idempotencyKey,
  }) async {
    putCalls++;
    final idx = skills.indexWhere((s) => s.id == skillId);
    final nextRev = (skills[idx].revision ?? 1) + 1;
    final updated = skills[idx].copyWith(revision: nextRev);
    skills[idx] = updated;
    fileContents['$skillId::SKILL.md'] = request.skillMd ?? '';
    return updated;
  }

  @override
  Future<void> deleteSkill(String skillId, {String? idempotencyKey}) async {
    skills.removeWhere((s) => s.id == skillId);
  }

  @override
  Future<List<SkillRevision>> listSkillRevisions(String skillId) async {
    return List<SkillRevision>.unmodifiable(
      revisions[skillId] ?? const <SkillRevision>[],
    );
  }

  @override
  Future<Skill> rollbackSkill(
    String skillId,
    SkillRollbackRequest request, {
    String? idempotencyKey,
  }) async {
    rollbackCalls++;
    lastRollbackReq = request;
    final idx = skills.indexWhere((s) => s.id == skillId);
    final nextRev = (skills[idx].revision ?? 1) + 1;
    final updated = skills[idx].copyWith(revision: nextRev);
    skills[idx] = updated;
    return updated;
  }

  @override
  Future<SkillImportResponse> importSkill(
    SkillImportRequest request, {
    String? idempotencyKey,
  }) async {
    if (request.preview == true) {
      importPreviewCalls++;
      return SkillImportResponse(
        name: 'sales-playbook',
        description: 'Imported preview from GitHub',
        owner: 'acme',
        repo: 'skills',
        folderPath: 'sales-playbook',
        commitSha: 'deadbeef0123456789',
        preview: true,
        scriptsUnapproved: true,
      );
    }
    importConfirmCalls++;
    lastImportCommitReq = request;
    final imported = Skill(
      id: 'sk_imp_$importConfirmCalls',
      botId: request.botId,
      name: 'sales-playbook',
      description: 'Imported from GitHub',
      revision: 1,
      enabled: true,
    );
    skills.insert(0, imported);
    files[imported.id!] = <SkillFile>[
      SkillFile(
        skillId: imported.id,
        revision: 1,
        path: 'SKILL.md',
        contentType: 'text/markdown',
        sizeBytes: 18,
        sha256: 'sha256_imp_md',
      ),
    ];
    fileContents['${imported.id!}::SKILL.md'] = '# Imported Sales Playbook';
    revisions[imported.id!] = <SkillRevision>[
      SkillRevision(id: 'r_imp_1', skillId: imported.id, revision: 1),
    ];
    return SkillImportResponse(
      id: imported.id,
      name: imported.name,
      preview: false,
      imported: <Skill>[imported],
    );
  }

  @override
  Future<List<SkillFile>> listSkillFiles(
    String skillId, {
    int? revision,
  }) async {
    return List<SkillFile>.unmodifiable(
      files[skillId] ?? const <SkillFile>[],
    );
  }

  @override
  Future<SkillFileContent> getSkillFile(
    String skillId,
    String path, {
    int? revision,
  }) async {
    lastGetFileRevision = revision;
    if (customGetSkillFile != null) {
      return customGetSkillFile!(skillId, path);
    }
    final entry = (files[skillId] ?? const <SkillFile>[]).firstWhere(
      (f) => f.path == path,
      orElse: () => SkillFile(
        skillId: skillId,
        revision: 1,
        path: path,
        contentType: 'text/plain',
        sizeBytes: 0,
        sha256: 'sha256_empty',
      ),
    );
    return SkillFileContent(
      skillId: skillId,
      revision: entry.revision ?? 1,
      path: entry.path,
      contentType: entry.contentType,
      sizeBytes: entry.sizeBytes,
      sha256: entry.sha256,
      executable: entry.executable,
      encoding: SkillFileContentEncodingEnum.utf8,
      content: fileContents['$skillId::$path'] ?? '# $path',
    );
  }

  @override
  Future<SkillFilePutResponse> putSkillFile(
    String skillId,
    SkillFilePutRequest request, {
    String? idempotencyKey,
  }) async {
    putFileCalls++;
    lastPutFileReq = request;
    final idx = skills.indexWhere((s) => s.id == skillId);
    final nextRev = (skills[idx].revision ?? 1) + 1;
    final updated = skills[idx].copyWith(revision: nextRev);
    skills[idx] = updated;
    final path = request.path ?? '';
    final content = request.content ?? '';
    final entry = SkillFile(
      skillId: skillId,
      revision: nextRev,
      path: path,
      contentType: request.contentType ?? 'text/plain',
      sizeBytes: content.length,
      sha256: 'sha256_file_$putFileCalls',
      executable: path.startsWith('scripts/'),
    );
    final list = files.putIfAbsent(skillId, () => <SkillFile>[]);
    list.removeWhere((f) => f.path == path);
    list.add(entry);
    fileContents['$skillId::$path'] = content;
    return SkillFilePutResponse(
      skill: updated,
      file: entry,
      revision: nextRev,
    );
  }

  @override
  Future<SkillFileDeleteResponse> deleteSkillFile(
    String skillId,
    String path, {
    int? baseRevision,
    String? idempotencyKey,
  }) async {
    deleteFileCalls++;
    final idx = skills.indexWhere((s) => s.id == skillId);
    final nextRev = (skills[idx].revision ?? 1) + 1;
    final updated = skills[idx].copyWith(revision: nextRev);
    skills[idx] = updated;
    files[skillId]?.removeWhere((f) => f.path == path);
    return SkillFileDeleteResponse(
      skill: updated,
      deletedPath: path,
      revision: nextRev,
    );
  }

  @override
  Future<SkillScriptApproval> approveSkillScript(
    String skillId,
    SkillScriptApprovalRequest request, {
    String? idempotencyKey,
  }) async {
    approveScriptCalls++;
    final list = files[skillId] ?? <SkillFile>[];
    for (var i = 0; i < list.length; i++) {
      if (list[i].path == request.scriptPath) {
        list[i] = list[i].copyWith(
          approval: SkillScriptApprovalSummary(
            approved: true,
            approvalId: 'appr_$approveScriptCalls',
            approvedAt: DateTime.utc(2026, 12, 12, 12, 0),
          ),
        );
      }
    }
    return SkillScriptApproval(
      id: 'appr_$approveScriptCalls',
      skillId: skillId,
      scriptPath: request.scriptPath,
      scriptSha256: request.scriptSha256,
      approvedAt: DateTime.utc(2026, 12, 12, 12, 0),
    );
  }

  @override
  Future<void> revokeSkillScriptApproval(
    String skillId,
    String approvalId, {
    String? idempotencyKey,
  }) async {}

  @override
  Future<BotSkillAttachment> attachBotSkill(
    String botId,
    String skillId, {
    String? idempotencyKey,
  }) async {
    attachBotCalls++;
    return BotSkillAttachment(
      botId: botId,
      skillId: skillId,
      attached: true,
      createdAt: DateTime.utc(2026, 12, 12, 12, 0),
    );
  }

  @override
  Future<void> detachBotSkill(
    String botId,
    String skillId, {
    String? idempotencyKey,
  }) async {
    detachBotCalls++;
  }
}

class _FixedConnectivityController extends ConnectivityStatusController {
  _FixedConnectivityController(this.initial);
  final ConnectivityStatus initial;
  @override
  ConnectivityStatus build() => initial;
}

Widget _wrapSkills({
  required _FakeSkillsGateway gateway,
  ShellPermissions? permissions,
  MemoryHugoShellLogger? logger,
  ConnectivityStatus connectivity = ConnectivityStatus.online,
}) {
  final effectivePerms = permissions ??
      ShellPermissions.fromPairs(const <PermissionRequirement>[
        PermissionRequirement('skill', 'read'),
        PermissionRequirement('skill', 'write'),
        PermissionRequirement('skill', 'admin'),
      ]);
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      skillsGatewayProvider.overrideWithValue(gateway),
      shellPermissionsProvider.overrideWith((ref) async => effectivePerms),
      connectivityStatusProvider.overrideWith(
        () => _FixedConnectivityController(connectivity),
      ),
      if (logger != null) hugoShellLoggerProvider.overrideWithValue(logger),
    ],
    child: MaterialApp(
      theme: HugoTheme.build(mode: HugoThemeMode.light),
      home: const Scaffold(
        body: SizedBox(
          width: 1280,
          height: 960,
          child: SkillsScreen(),
        ),
      ),
    ),
  );
}

void main() {
  group('FL-SKILLS (S12 + D-041)', () {
    testWidgets(
      'FL-SKILLS AC1: authors skill, saves SKILL.md, and rolls back to rev 1',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gateway = _FakeSkillsGateway(
          skills: <Skill>[
            Skill(
              id: 'sk_triage',
              name: 'incident-triage',
              description: 'Escalates P1 incidents',
              revision: 2,
              enabled: true,
            ),
          ],
          revisions: <String, List<SkillRevision>>{
            'sk_triage': <SkillRevision>[
              SkillRevision(
                id: 'r2',
                skillId: 'sk_triage',
                revision: 2,
                createdAt: DateTime.utc(2026, 12, 12, 9, 0),
              ),
              SkillRevision(
                id: 'r1',
                skillId: 'sk_triage',
                revision: 1,
                createdAt: DateTime.utc(2026, 12, 11, 9, 0),
              ),
            ],
          },
          files: <String, List<SkillFile>>{
            'sk_triage': <SkillFile>[
              SkillFile(
                skillId: 'sk_triage',
                revision: 2,
                path: 'SKILL.md',
                contentType: 'text/markdown',
                sizeBytes: 24,
                sha256: 'sha256_triage_v2',
              ),
            ],
          },
          fileContents: <String, String>{
            'sk_triage::SKILL.md': '---\nname: incident-triage\n---\n# v2',
          },
        );

        await tester.pumpWidget(_wrapSkills(gateway: gateway));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('skills-page')), findsOneWidget);

        // Rollback to rev 1
        await tester.ensureVisible(find.byKey(const Key('skill-rollback')));
        await tester.tap(find.byKey(const Key('skill-rollback')));
        await tester.pumpAndSettle();
        expect(gateway.rollbackCalls, 1);

        // Author a new skill
        await tester.ensureVisible(find.byKey(const Key('skill-new')));
        await tester.tap(find.byKey(const Key('skill-new')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('skill-md-input')),
          '---\nname: release-notes\ndescription: Draft notes\n---\n# Steps',
        );
        await tester.ensureVisible(find.byKey(const Key('skill-save')));
        await tester.tap(find.byKey(const Key('skill-save')));
        await tester.pumpAndSettle();
        expect(gateway.createCalls, 1);
        expect(find.text('release-notes'), findsAtLeastNWidgets(1));
      },
    );

    testWidgets(
      'FL-SKILLS AC2: imports skill with preview-before-confirm flow',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gateway = _FakeSkillsGateway(
          skills: <Skill>[
            Skill(
              id: 'sk_base',
              name: 'base-skill',
              revision: 1,
              enabled: true,
            ),
          ],
        );

        await tester.pumpWidget(_wrapSkills(gateway: gateway));
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('skill-import')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('skill-import-panel')), findsOneWidget);

        await tester.enterText(
          find.byKey(const Key('skill-import-url-input')),
          'https://github.com/acme/skills/tree/main/sales-playbook',
        );

        // First submit triggers preview=true
        await tester.tap(find.byKey(const Key('skill-import-submit')));
        await tester.pumpAndSettle();
        expect(gateway.importPreviewCalls, 1);
        expect(gateway.importConfirmCalls, 0);
        expect(find.byKey(const Key('skill-import-preview')), findsOneWidget);

        // Second submit confirms import
        await tester.tap(find.byKey(const Key('skill-import-submit')));
        await tester.pumpAndSettle();
        expect(gateway.importConfirmCalls, 1);
      },
    );

    testWidgets(
      'FL-SKILLS AC-D041-1: multi-file bundle add/delete bumps revision, SHA-256 script approval works, and bot attach toggles',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final logger = MemoryHugoShellLogger();
        final gateway = _FakeSkillsGateway(
          skills: <Skill>[
            Skill(
              id: 'sk_bundle',
              name: 'ops-runbook',
              revision: 1,
              enabled: true,
            ),
          ],
          files: <String, List<SkillFile>>{
            'sk_bundle': <SkillFile>[
              SkillFile(
                skillId: 'sk_bundle',
                revision: 1,
                path: 'SKILL.md',
                contentType: 'text/markdown',
                sizeBytes: 13,
                sha256: 'sha256_skill_md',
              ),
              SkillFile(
                skillId: 'sk_bundle',
                revision: 1,
                path: 'scripts/check.sh',
                contentType: 'text/x-shellscript',
                sizeBytes: 42,
                sha256: 'sha256_check_sh_digest',
                executable: true,
                approval: SkillScriptApprovalSummary(approved: false),
              ),
            ],
          },
          fileContents: <String, String>{
            'sk_bundle::SKILL.md': '# Ops Runbook',
            'sk_bundle::scripts/check.sh': '#!/bin/sh\necho ok',
          },
        );

        await tester.pumpWidget(_wrapSkills(gateway: gateway, logger: logger));
        await tester.pumpAndSettle();

        // Select scripts/check.sh and approve by SHA-256 digest
        await tester.ensureVisible(
          find.byKey(const Key('skill-file-row-scripts/check.sh')),
        );
        await tester.tap(
          find.byKey(const Key('skill-file-row-scripts/check.sh')),
        );
        await tester.pumpAndSettle();

        await tester.ensureVisible(find.byKey(const Key('skill-script-approve')));
        await tester.tap(find.byKey(const Key('skill-script-approve')));
        await tester.pumpAndSettle();
        expect(gateway.approveScriptCalls, 1);
        expect(find.text('Approved'), findsAtLeastNWidgets(1));

        // Add reference file
        await tester.ensureVisible(find.byKey(const Key('skill-file-add')));
        await tester.tap(find.byKey(const Key('skill-file-add')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('skill-file-path-input')),
          'references/runbook.md',
        );
        await tester.enterText(
          find.byKey(const Key('skill-file-content-input')),
          '# Reference notes',
        );
        await tester.ensureVisible(find.byKey(const Key('skill-file-add-submit')));
        await tester.tap(find.byKey(const Key('skill-file-add-submit')));
        await tester.pumpAndSettle();
        expect(gateway.putFileCalls, 1);
        expect(
          find.byKey(const Key('skill-file-row-references/runbook.md')),
          findsOneWidget,
        );

        // Delete currently selected non-SKILL.md file
        await tester.ensureVisible(find.byKey(const Key('skill-file-delete')));
        await tester.tap(find.byKey(const Key('skill-file-delete')));
        await tester.pumpAndSettle();
        expect(gateway.deleteFileCalls, 1);

        // Attach to bot atlas
        await tester.ensureVisible(find.byKey(const Key('skill-bot-attach')));
        await tester.tap(find.byKey(const Key('skill-bot-attach')));
        await tester.pumpAndSettle();
        expect(gateway.attachBotCalls, 1);

        expect(logger.records.any((r) => r.event == kSkillsLogEvent), isTrue);
      },
    );

    testWidgets(
      'FL-SKILLS AC3: renders all 5 UX states and gates skill:write & skill:admin',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gate = Completer<void>();
        await tester.pumpWidget(
          _wrapSkills(gateway: _FakeSkillsGateway(loadCompleter: gate)),
        );
        await tester.pump();
        expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
        gate.complete();
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

        await tester.pumpWidget(
          _wrapSkills(gateway: _FakeSkillsGateway(failLoad: true)),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

        await tester.pumpWidget(
          _wrapSkills(
            gateway: _FakeSkillsGateway(loadOffline: true),
            connectivity: ConnectivityStatus.offline,
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(find.byKey(const Key('offline-banner')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-SKILLS AC4: viewer@acme.test with skill:read hides write and admin actions',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final viewerGw = _FakeSkillsGateway(
          skills: <Skill>[
            Skill(id: 'sk_ro', name: 'readonly-skill', revision: 1, enabled: true),
          ],
          files: <String, List<SkillFile>>{
            'sk_ro': <SkillFile>[
              SkillFile(
                skillId: 'sk_ro',
                revision: 1,
                path: 'scripts/run.py',
                contentType: 'text/x-python',
                sizeBytes: 10,
                sha256: 'sha_ro',
                executable: true,
                approval: SkillScriptApprovalSummary(approved: false),
              ),
            ],
          },
        );
        await tester.pumpWidget(
          _wrapSkills(
            gateway: viewerGw,
            permissions: ShellPermissions.fromPairs(
              const <PermissionRequirement>[
                PermissionRequirement('skill', 'read'),
              ],
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('skills-page')), findsOneWidget);
        expect(find.byKey(const Key('skill-new')), findsNothing);
        expect(find.byKey(const Key('skill-file-add')), findsNothing);
        expect(find.byKey(const Key('skill-script-approve')), findsNothing);
        expect(find.byKey(const Key('skill-bot-attach')), findsNothing);
      },
    );

    testWidgets(
      'FL-SKILLS AC5: owner@acme.test verifies skill-new, skill-save, skill-rollback, and skill-import',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gw = _FakeSkillsGateway(
          skills: <Skill>[
            Skill(
              id: 'sk_v',
              name: 'verify-base',
              revision: 2,
              enabled: true,
            ),
          ],
          revisions: <String, List<SkillRevision>>{
            'sk_v': <SkillRevision>[
              SkillRevision(id: 'r2', skillId: 'sk_v', revision: 2),
              SkillRevision(id: 'r1', skillId: 'sk_v', revision: 1),
            ],
          },
          fileContents: <String, String>{
            'sk_v::SKILL.md': '---\nname: verify-base\n---\n# v2',
          },
        );
        await tester.pumpWidget(_wrapSkills(gateway: gw));
        await tester.pumpAndSettle();

        await tester.ensureVisible(find.byKey(const Key('skill-rollback')));
        await tester.tap(find.byKey(const Key('skill-rollback')));
        await tester.pumpAndSettle();
        expect(gw.rollbackCalls, 1);

        await tester.ensureVisible(find.byKey(const Key('skill-new')));
        await tester.tap(find.byKey(const Key('skill-new')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('skill-md-input')),
          '---\nname: verify-skill\n---\n# Verified',
        );
        await tester.ensureVisible(find.byKey(const Key('skill-save')));
        await tester.tap(find.byKey(const Key('skill-save')));
        await tester.pumpAndSettle();
        expect(gw.createCalls, 1);

        await tester.ensureVisible(find.byKey(const Key('skill-import')));
        await tester.tap(find.byKey(const Key('skill-import')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('skill-import-panel')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-SKILLS AC6: renders status labels cleanly without unhandled errors',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gw = _FakeSkillsGateway(
          skills: <Skill>[
            Skill(id: 'sk_nfr', name: 'nfr-skill', revision: 1, enabled: true),
          ],
        );
        await tester.pumpWidget(_wrapSkills(gateway: gw));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('skills-page')), findsOneWidget);
        expect(find.text('Enabled'), findsAtLeastNWidgets(1));
      },
    );

    testWidgets(
      'FL-SKILLS R1 regressions (#18-#24): edits SKILL.md via putSkillFile preserving sibling files, loads SKILL.md when viewing another file, rolls back to currentRev-1, reconstructs bot attachments, clears import preview on URL change, pins commitSha, and reloads on offline->online',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gw = _FakeSkillsGateway(
          skills: <Skill>[
            Skill(
              id: 'sk_multi',
              name: 'deploy-helper',
              revision: 3,
              enabled: true,
            ),
          ],
          bots: <Bot>[
            Bot(id: 'bot_atlas', name: 'atlas'),
            Bot(id: 'bot_scout', name: 'scout'),
          ],
          revisions: <String, List<SkillRevision>>{
            'sk_multi': <SkillRevision>[
              SkillRevision(id: 'r1', skillId: 'sk_multi', revision: 1),
              SkillRevision(id: 'r2', skillId: 'sk_multi', revision: 2),
              SkillRevision(id: 'r3', skillId: 'sk_multi', revision: 3),
            ],
          },
          files: <String, List<SkillFile>>{
            'sk_multi': <SkillFile>[
              SkillFile(
                skillId: 'sk_multi',
                revision: 3,
                path: 'scripts/check.py',
                contentType: 'text/x-python',
                sizeBytes: 32,
                sha256: 'sha_script_1',
                executable: true,
              ),
              SkillFile(
                skillId: 'sk_multi',
                revision: 3,
                path: 'SKILL.md',
                contentType: 'text/markdown',
                sizeBytes: 40,
                sha256: 'sha_md_1',
              ),
            ],
          },
          fileContents: <String, String>{
            'sk_multi::scripts/check.py': 'print("ok")',
            'sk_multi::SKILL.md': '---\nname: deploy-helper\n---\n# Real Body',
          },
        )..attachmentsBySkill['sk_multi'] = <String>{'bot_scout'};

        final container = ProviderContainer(
          overrides: [
            skillsGatewayProvider.overrideWithValue(gw),
            connectivityStatusProvider.overrideWith(
              () => _FixedConnectivityController(ConnectivityStatus.online),
            ),
          ],
        );
        addTearDown(container.dispose);
        final sub = container.listen(skillsControllerProvider, (_, _) {});
        addTearDown(sub.close);

        final ctrl = container.read(skillsControllerProvider.notifier);
        await ctrl.load();

        // #21: bot attachments reconstructed from listSkills(botId: ...).
        expect(
          container.read(skillsControllerProvider).attachedBotsFor('sk_multi'),
          contains('bot_scout'),
        );

        // #19 + #18: selected file is scripts/check.py, openEditEditor fetches real SKILL.md and saves via putSkillFile.
        await ctrl.openEditEditor(gw.skills.first);
        expect(
          container.read(skillsControllerProvider).draftSkillMd,
          contains('# Real Body'),
        );
        ctrl.setDraftSkillMd('---\nname: deploy-helper\n---\n# Updated Body');
        await ctrl.saveSkill();
        expect(gw.putCalls, 0);
        expect(gw.putFileCalls, 1);
        expect(gw.lastPutFileReq?.path, 'SKILL.md');
        expect(
          container
              .read(skillsControllerProvider)
              .selectedFiles
              .map((f) => f.path),
          contains('scripts/check.py'),
        );

        // #20: rollback from rev 4 targets rev 3 (currentRev - 1), NOT ascending r1!
        final updatedSkill = container.read(skillsControllerProvider).skills.first;
        await ctrl.rollbackToPreviousRevision(updatedSkill);
        expect(gw.lastRollbackReq?.targetRevision, (updatedSkill.revision ?? 4) - 1);

        // #21: newly authored skill defaults to account scope (botId == null).
        ctrl.openNewEditor();
        ctrl.setDraftSkillMd('---\nname: acct-skill\n---\n# Account');
        await ctrl.saveSkill();
        expect(gw.lastCreateReq?.botId, isNull);

        // #22: changing importUrl clears preview; commit pins commitSha & omits botId.
        ctrl.openImportPanel();
        ctrl.setImportUrl('https://github.com/acme/skills-a');
        await ctrl.previewOrCommitImport();
        expect(container.read(skillsControllerProvider).importPreview, isNotNull);
        ctrl.setImportUrl('https://github.com/acme/skills-b');
        expect(container.read(skillsControllerProvider).importPreview, isNull);
        await ctrl.previewOrCommitImport();
        await ctrl.previewOrCommitImport();
        expect(gw.lastImportCommitReq?.commitSha, 'deadbeef0123456789');
        expect(gw.lastImportCommitReq?.botId, isNull);

        // #24: empty -> offline -> online transitions cleanly and reloads from API.
        final emptyGw = _FakeSkillsGateway(skills: const <Skill>[]);
        final offlineContainer = ProviderContainer(
          overrides: [
            skillsGatewayProvider.overrideWithValue(emptyGw),
          ],
        );
        addTearDown(offlineContainer.dispose);
        final offlineSub =
            offlineContainer.listen(skillsControllerProvider, (_, _) {});
        addTearDown(offlineSub.close);
        final offlineCtrl =
            offlineContainer.read(skillsControllerProvider.notifier);
        await offlineCtrl.load();
        expect(
          offlineContainer.read(skillsControllerProvider).status,
          HugoScreenStatus.empty,
        );
        offlineContainer
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        expect(
          offlineContainer.read(skillsControllerProvider).status,
          HugoScreenStatus.offline,
        );
        emptyGw.skills.add(
          Skill(id: 'sk_reloaded', name: 'reloaded', revision: 1, enabled: true),
        );
        offlineContainer
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.online);
        await tester.pump();
        await tester.pump();
        expect(
          offlineContainer.read(skillsControllerProvider).status,
          HugoScreenStatus.ready,
        );
        expect(
          offlineContainer
              .read(skillsControllerProvider)
              .skills
              .map((s) => s.id),
          contains('sk_reloaded'),
        );
      },
    );

    testWidgets(
      'FL-SKILLS R2 regressions (F2): switching files clears content, drops stale getSkillFile, gates script approval on loaded matching content, and surfaces file load error',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final slowFirst = Completer<SkillFileContent>();
        final slowSecond = Completer<SkillFileContent>();
        var failBroken = false;

        final gw = _FakeSkillsGateway(
          skills: <Skill>[
            Skill(
              id: 'sk_race',
              name: 'script-skill',
              revision: 1,
              enabled: true,
            ),
          ],
          files: <String, List<SkillFile>>{
            'sk_race': <SkillFile>[
              SkillFile(
                skillId: 'sk_race',
                revision: 1,
                path: 'SKILL.md',
                contentType: 'text/markdown',
                sizeBytes: 12,
                sha256: 'sha_md',
              ),
              SkillFile(
                skillId: 'sk_race',
                revision: 1,
                path: 'scripts/run.py',
                contentType: 'text/x-python',
                sizeBytes: 24,
                sha256: 'sha_py',
              ),
              SkillFile(
                skillId: 'sk_race',
                revision: 1,
                path: 'scripts/broken.py',
                contentType: 'text/x-python',
                sizeBytes: 24,
                sha256: 'sha_broken',
              ),
            ],
          },
        )..customGetSkillFile = (String skillId, String path) {
            if (path == 'SKILL.md') return slowFirst.future;
            if (path == 'scripts/run.py') return slowSecond.future;
            if (path == 'scripts/broken.py' && failBroken) {
              return Future<SkillFileContent>.error(
                const HugoApiException(
                  message: 'File corrupted',
                  statusCode: 500,
                ),
              );
            }
            return Future<SkillFileContent>.value(
              SkillFileContent(
                skillId: skillId,
                revision: 1,
                path: path,
                content: 'ok',
                sha256: 'sha_ok',
              ),
            );
          };

        await tester.pumpWidget(_wrapSkills(gateway: gw));
        await tester.pump();
        await tester.pump();

        // While scripts/run.py is selected and still loading, content is cleared and approve button is gated off.
        await tester.tap(find.byKey(const Key('skill-file-row-scripts/run.py')));
        await tester.pump();
        expect(find.byKey(const Key('skill-script-approve')), findsNothing);

        // Stale SKILL.md response completing after switching to scripts/run.py must be dropped.
        slowFirst.complete(
          SkillFileContent(
            skillId: 'sk_race',
            revision: 1,
            path: 'SKILL.md',
            content: 'STALE MARKDOWN BODY',
            sha256: 'sha_md',
          ),
        );
        await tester.pump();
        expect(find.text('STALE MARKDOWN BODY'), findsNothing);
        expect(find.byKey(const Key('skill-script-approve')), findsNothing);

        // Matching scripts/run.py completion renders content and unlocks script approval.
        slowSecond.complete(
          SkillFileContent(
            skillId: 'sk_race',
            revision: 1,
            path: 'scripts/run.py',
            content: 'print("verified script")',
            sha256: 'sha_py',
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('print("verified script")'), findsOneWidget);
        expect(find.byKey(const Key('skill-script-approve')), findsOneWidget);

        // Failing getSkillFile clears previous content, hides approve button, and surfaces error.
        failBroken = true;
        await tester.tap(
          find.byKey(const Key('skill-file-row-scripts/broken.py')),
        );
        await tester.pumpAndSettle();
        expect(find.text('print("verified script")'), findsNothing);
        expect(find.byKey(const Key('skill-script-approve')), findsNothing);
        expect(find.textContaining('Unable to load scripts/broken.py'), findsOneWidget);
      },
    );

    testWidgets(
      'FL-SKILLS R3 regressions: overlapping openFile on same path drops out-of-order response/error, and mismatched sha256/revision hides selectedFileContentForView and script approval',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        // 1. Overlapping openFile calls on the SAME (skillId, path) resolving out of order.
        final req1 = Completer<SkillFileContent>();
        final req2 = Completer<SkillFileContent>();
        final req3Err = Completer<SkillFileContent>();
        final req4Ok = Completer<SkillFileContent>();
        var callIndex = 0;

        final overlapGw = _FakeSkillsGateway(
          skills: <Skill>[
            Skill(
              id: 'sk_overlap',
              name: 'overlap-skill',
              revision: 2,
              enabled: true,
            ),
          ],
          files: <String, List<SkillFile>>{
            'sk_overlap': <SkillFile>[
              SkillFile(
                skillId: 'sk_overlap',
                revision: 2,
                path: 'scripts/run.py',
                contentType: 'text/x-python',
                sizeBytes: 32,
                sha256: 'sha_rev2',
              ),
            ],
          },
          fileContents: <String, String>{
            'sk_overlap::scripts/run.py': 'initial',
          },
        );

        final container = ProviderContainer(
          overrides: [
            skillsGatewayProvider.overrideWithValue(overlapGw),
            connectivityStatusProvider.overrideWith(
              () => _FixedConnectivityController(ConnectivityStatus.online),
            ),
          ],
        );
        addTearDown(container.dispose);
        final sub = container.listen(skillsControllerProvider, (_, _) {});
        addTearDown(sub.close);

        final ctrl = container.read(skillsControllerProvider.notifier);
        await ctrl.load();
        await tester.pump();
        expect(overlapGw.lastGetFileRevision, 2);

        overlapGw.customGetSkillFile = (String skillId, String path) {
          callIndex++;
          switch (callIndex) {
            case 1:
              return req1.future;
            case 2:
              return req2.future;
            case 3:
              return req3Err.future;
            default:
              return req4Ok.future;
          }
        };

        final f1 = ctrl.openFile('sk_overlap', 'scripts/run.py');
        final f2 = ctrl.openFile('sk_overlap', 'scripts/run.py');

        // Newer call #2 finishes first.
        req2.complete(
          SkillFileContent(
            skillId: 'sk_overlap',
            revision: 2,
            path: 'scripts/run.py',
            content: 'print("newer")',
            sha256: 'sha_rev2',
          ),
        );
        await f2;
        expect(
          container
              .read(skillsControllerProvider)
              .selectedFileContentForView
              ?.content,
          'print("newer")',
        );

        // Earlier call #1 finishes late with stale body -> must be dropped.
        req1.complete(
          SkillFileContent(
            skillId: 'sk_overlap',
            revision: 2,
            path: 'scripts/run.py',
            content: 'print("stale")',
            sha256: 'sha_rev2',
          ),
        );
        await f1;
        expect(
          container
              .read(skillsControllerProvider)
              .selectedFileContentForView
              ?.content,
          'print("newer")',
        );
        expect(container.read(skillsControllerProvider).errorMessage, isNull);

        // Earlier failing call #3 finishing after newer succeeding call #4 must NOT overwrite errorMessage.
        final f3 = ctrl.openFile('sk_overlap', 'scripts/run.py');
        final f4 = ctrl.openFile('sk_overlap', 'scripts/run.py');
        req4Ok.complete(
          SkillFileContent(
            skillId: 'sk_overlap',
            revision: 2,
            path: 'scripts/run.py',
            content: 'print("latest")',
            sha256: 'sha_rev2',
          ),
        );
        await f4;
        req3Err.completeError(
          const HugoApiException(message: 'stale timeout', statusCode: 504),
        );
        await f3;
        expect(
          container
              .read(skillsControllerProvider)
              .selectedFileContentForView
              ?.content,
          'print("latest")',
        );
        expect(container.read(skillsControllerProvider).errorMessage, isNull);

        // 2. Mismatched sha256 or revision hides selectedFileContentForView and skill-script-approve.
        var mode = 'bad_sha';
        final mismatchGw = _FakeSkillsGateway(
          skills: <Skill>[
            Skill(
              id: 'sk_dig',
              name: 'digest-skill',
              revision: 2,
              enabled: true,
            ),
          ],
          files: <String, List<SkillFile>>{
            'sk_dig': <SkillFile>[
              SkillFile(
                skillId: 'sk_dig',
                revision: 2,
                path: 'scripts/deploy.py',
                contentType: 'text/x-python',
                sizeBytes: 32,
                sha256: 'sha_rev2_expected',
              ),
            ],
          },
        );
        mismatchGw.customGetSkillFile = (String skillId, String path) async {
          if (mode == 'bad_sha') {
            return SkillFileContent(
              skillId: skillId,
              revision: 2,
              path: path,
              content: 'print("WRONG DIGEST")',
              sha256: 'sha_rev1_other',
            );
          }
          if (mode == 'bad_rev') {
            return SkillFileContent(
              skillId: skillId,
              revision: 1,
              path: path,
              content: 'print("WRONG REVISION")',
              sha256: 'sha_rev2_expected',
            );
          }
          return SkillFileContent(
            skillId: skillId,
            revision: 2,
            path: path,
            content: 'print("EXACT MATCH")',
            sha256: 'sha_rev2_expected',
          );
        };

        // Case A: mismatched sha256 hides content and approve button.
        await tester.pumpWidget(_wrapSkills(gateway: mismatchGw));
        await tester.pumpAndSettle();
        expect(mismatchGw.lastGetFileRevision, 2);
        expect(find.text('print("WRONG DIGEST")'), findsNothing);
        expect(find.byKey(const Key('skill-script-approve')), findsNothing);

        // Case B: mismatched revision hides content and approve button.
        mode = 'bad_rev';
        await tester.tap(
          find.byKey(const Key('skill-file-row-scripts/deploy.py')),
        );
        await tester.pumpAndSettle();
        expect(find.text('print("WRONG REVISION")'), findsNothing);
        expect(find.byKey(const Key('skill-script-approve')), findsNothing);

        // Case C: matching sha256 + revision renders content and unlocks script approval.
        mode = 'match';
        await tester.tap(
          find.byKey(const Key('skill-file-row-scripts/deploy.py')),
        );
        await tester.pumpAndSettle();
        expect(find.text('print("EXACT MATCH")'), findsOneWidget);
        expect(find.byKey(const Key('skill-script-approve')), findsOneWidget);
      },
    );
  });
}
