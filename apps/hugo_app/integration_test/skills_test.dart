import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/features/skills/controller.dart';
import 'package:material_ui/material_ui.dart';

class _SeededSkillsGateway implements SkillsGateway {
  final List<Skill> _skills = <Skill>[
    Skill(
      id: 'sk_acme_1',
      name: 'acme-triage',
      description: 'Acme incident workflow',
      revision: 2,
      enabled: true,
    ),
  ];

  final List<SkillFile> _files = <SkillFile>[
    SkillFile(
      skillId: 'sk_acme_1',
      revision: 2,
      path: 'SKILL.md',
      contentType: 'text/markdown',
      sizeBytes: 13,
      sha256: 'sha_skill_md',
    ),
    SkillFile(
      skillId: 'sk_acme_1',
      revision: 2,
      path: 'scripts/triage.sh',
      contentType: 'text/x-shellscript',
      sizeBytes: 24,
      sha256: 'sha_triage_script',
      executable: true,
      approval: SkillScriptApprovalSummary(approved: false),
    ),
  ];

  @override
  Future<List<Skill>> listSkills({String? botId}) async {
    if (botId != null && botId.isNotEmpty) {
      return List<Skill>.unmodifiable(
        _skills.where((s) => s.botId == botId),
      );
    }
    return List<Skill>.unmodifiable(_skills);
  }

  @override
  Future<List<Bot>> listBots() async => <Bot>[
        Bot(id: 'bot_atlas', name: 'atlas'),
      ];

  @override
  Future<Skill> getSkill(String skillId) async =>
      _skills.firstWhere((s) => s.id == skillId);

  @override
  Future<Skill> createSkill(
    SkillCreateRequest request, {
    String? idempotencyKey,
  }) async =>
      _skills.first;

  @override
  Future<Skill> putSkill(
    String skillId,
    SkillPutRequest request, {
    String? idempotencyKey,
  }) async =>
      _skills.first;

  @override
  Future<void> deleteSkill(String skillId, {String? idempotencyKey}) async {}

  @override
  Future<List<SkillRevision>> listSkillRevisions(String skillId) async =>
      <SkillRevision>[
        SkillRevision(id: 'rev1', skillId: skillId, revision: 1),
      ];

  @override
  Future<Skill> rollbackSkill(
    String skillId,
    SkillRollbackRequest request, {
    String? idempotencyKey,
  }) async =>
      _skills.first.copyWith(revision: 3);

  @override
  Future<SkillImportResponse> importSkill(
    SkillImportRequest request, {
    String? idempotencyKey,
  }) async =>
      SkillImportResponse(id: _skills.first.id, name: _skills.first.name);

  @override
  Future<List<SkillFile>> listSkillFiles(
    String skillId, {
    int? revision,
  }) async =>
      List<SkillFile>.unmodifiable(_files);

  @override
  Future<SkillFileContent> getSkillFile(
    String skillId,
    String path, {
    int? revision,
  }) async =>
      SkillFileContent(
        skillId: skillId,
        revision: 2,
        path: path,
        contentType: 'text/plain',
        sizeBytes: 24,
        sha256: 'sha_triage_script',
        encoding: SkillFileContentEncodingEnum.utf8,
        content: '#!/bin/sh\necho triage',
      );

  @override
  Future<SkillFilePutResponse> putSkillFile(
    String skillId,
    SkillFilePutRequest request, {
    String? idempotencyKey,
  }) async =>
      SkillFilePutResponse(skill: _skills.first, file: _files.first, revision: 3);

  @override
  Future<SkillFileDeleteResponse> deleteSkillFile(
    String skillId,
    String path, {
    int? baseRevision,
    String? idempotencyKey,
  }) async =>
      SkillFileDeleteResponse(
        skill: _skills.first,
        deletedPath: path,
        revision: 3,
      );

  @override
  Future<SkillScriptApproval> approveSkillScript(
    String skillId,
    SkillScriptApprovalRequest request, {
    String? idempotencyKey,
  }) async {
    _files[1] = _files[1].copyWith(
      approval: SkillScriptApprovalSummary(
        approved: true,
        approvalId: 'appr_int_1',
      ),
    );
    return SkillScriptApproval(
      id: 'appr_int_1',
      skillId: skillId,
      scriptPath: request.scriptPath,
      scriptSha256: request.scriptSha256,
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
  }) async =>
      BotSkillAttachment(botId: botId, skillId: skillId, attached: true);

  @override
  Future<void> detachBotSkill(
    String botId,
    String skillId, {
    String? idempotencyKey,
  }) async {}
}

void main() {
  testWidgets(
    'FL-SKILLS integration AC1: signed-in owner@acme.test routes to /skills and approves script digest',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.skills),
            authStateProvider.overrideWith(() => _SignedInAuthController()),
            shellPermissionsProvider.overrideWith(
              (ref) async => ShellPermissions.fromPairs(
                const <PermissionRequirement>[
                  PermissionRequirement('skill', 'read'),
                  PermissionRequirement('skill', 'write'),
                  PermissionRequirement('skill', 'admin'),
                ],
              ),
            ),
            skillsGatewayProvider.overrideWithValue(_SeededSkillsGateway()),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('skills-page')), findsOneWidget);
      await tester.ensureVisible(
        find.byKey(const Key('skill-file-row-scripts/triage.sh')),
      );
      await tester.tap(
        find.byKey(const Key('skill-file-row-scripts/triage.sh')),
      );
      await tester.pumpAndSettle();
      await tester.ensureVisible(find.byKey(const Key('skill-script-approve')));
      await tester.tap(find.byKey(const Key('skill-script-approve')));
      await tester.pumpAndSettle();
      expect(find.text('Approved'), findsAtLeastNWidgets(1));
    },
  );
}

class _SignedInAuthController extends AuthStateController {
  @override
  AuthState build() => const AuthState.signedIn(
        accountId: 'acme',
        userId: 'usr_owner',
        displayName: 'owner@acme.test',
      );
}
