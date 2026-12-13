import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import 'controller.dart';

const double _kCredentialsWideBreakpoint = 840.0;

String _kindLabel(CredentialKind kind) {
  switch (kind) {
    case CredentialKind.login:
      return 'Saved login';
    case CredentialKind.password:
      return 'Password';
    case CredentialKind.apiToken:
      return 'API token';
    case CredentialKind.totpSeed:
      return 'TOTP seed';
    case CredentialKind.headerBundle:
      return 'Header bundle';
  }
}

String _scopeLabel(CredentialScope scope) {
  switch (scope) {
    case CredentialScope.user:
      return 'User';
    case CredentialScope.bot:
      return 'Bot';
    case CredentialScope.account:
      return 'Account';
  }
}

String _formatVaultTime(DateTime? timestamp) {
  if (timestamp == null) return 'Never';
  final utc = timestamp.toUtc();
  final y = utc.year.toString().padLeft(4, '0');
  final m = utc.month.toString().padLeft(2, '0');
  final d = utc.day.toString().padLeft(2, '0');
  final hh = utc.hour.toString().padLeft(2, '0');
  final mm = utc.minute.toString().padLeft(2, '0');
  return '$y-$m-$d $hh:$mm UTC';
}

List<String> _splitCsv(String raw) {
  return raw
      .split(',')
      .map((part) => part.trim())
      .where((part) => part.isNotEmpty)
      .toList(growable: false);
}

/// S32 — Credentials & Saved Logins Vault (`/credentials`, `CAP-VAULT-FL`).
///
/// Metadata-only vault management screen honoring `D-044`:
/// - Saved plaintext secret values are NEVER displayed anywhere in the UI.
/// - Create (`credential-new` → `credential-save`) and rotate (`credential-rotate`)
///   forms strictly obscure secret input fields (`obscureText: true`) and clear
///   secret controllers immediately upon submission.
/// - Per-bot authorization grants (`credential-grants-save`) and revocation
///   (`credential-revoke`) are strictly gated via Casbin `credential:write`
///   (plus `credential:admin` for `account`-scoped records).
/// - Supports all five screen states (`loading`, `empty`, `error`, `ready`, `offline`).
class CredentialsScreen extends ConsumerStatefulWidget {
  const CredentialsScreen({
    super.key,
    this.forcedStatus,
  });

  /// Optional forced lifecycle status used by widget tests.
  final HugoScreenStatus? forcedStatus;

  @override
  ConsumerState<CredentialsScreen> createState() => _CredentialsScreenState();
}

class _CredentialsScreenState extends ConsumerState<CredentialsScreen> {
  bool _showCreateForm = false;

  late final TextEditingController _nameController;
  late final TextEditingController _sitesController;
  late final TextEditingController _usernameController;
  late final TextEditingController _secretController;
  late final TextEditingController _rotateSecretController;
  late final TextEditingController _grantsController;

  CredentialKind _createKind = CredentialKind.login;
  CredentialScope _createScope = CredentialScope.user;
  String? _syncedGrantsForId;
  int? _syncedGrantsVersion;
  String? _syncedGrantsValue;
  ProviderSubscription<Credential?>? _selectedCredentialSub;

  @override
  void initState() {
    super.initState();
    _nameController = TextEditingController();
    _sitesController = TextEditingController();
    _usernameController = TextEditingController();
    _secretController = TextEditingController();
    _rotateSecretController = TextEditingController();
    _grantsController = TextEditingController();
    _selectedCredentialSub = ref.listenManual<Credential?>(
      credentialsControllerProvider.select((s) => s.selectedCredential),
      (_, Credential? next) => _syncGrantsController(next),
      fireImmediately: true,
    );
  }

  @override
  void dispose() {
    _selectedCredentialSub?.close();
    _secretController.clear();
    _rotateSecretController.clear();
    _nameController.dispose();
    _sitesController.dispose();
    _usernameController.dispose();
    _secretController.dispose();
    _rotateSecretController.dispose();
    _grantsController.dispose();
    super.dispose();
  }

  void _syncGrantsController(Credential? selected) {
    if (selected == null || selected.revokedAt != null) {
      if (_syncedGrantsForId != null ||
          _rotateSecretController.text.isNotEmpty ||
          _grantsController.text.isNotEmpty) {
        _syncedGrantsForId = null;
        _syncedGrantsVersion = null;
        _syncedGrantsValue = null;
        _rotateSecretController.clear();
        _grantsController.clear();
      }
      return;
    }
    final nextGrants = selected.allowedBotIds.join(', ');
    if (_syncedGrantsForId != selected.id) {
      _syncedGrantsForId = selected.id;
      _syncedGrantsVersion = selected.version;
      _syncedGrantsValue = nextGrants;
      _grantsController.text = nextGrants;
      _rotateSecretController.clear();
    } else if (_syncedGrantsVersion != selected.version ||
        _syncedGrantsValue != nextGrants) {
      _syncedGrantsVersion = selected.version;
      _syncedGrantsValue = nextGrants;
      _grantsController.text = nextGrants;
    }
  }

  Future<void> _submitCreate() async {
    final secret = _secretController.text;
    final created = await ref
        .read(credentialsControllerProvider.notifier)
        .createCredential(
          name: _nameController.text,
          kind: _createKind,
          scope: _createScope,
          sitePatterns: _splitCsv(_sitesController.text),
          usernameHint: _usernameController.text,
          secretValue: secret,
        );
    _secretController.clear();
    if (created && mounted) {
      _nameController.clear();
      _sitesController.clear();
      _usernameController.clear();
      setState(() {
        _showCreateForm = false;
      });
    }
  }

  Future<void> _submitRotate(Credential credential) async {
    final secret = _rotateSecretController.text;
    await ref.read(credentialsControllerProvider.notifier).rotateCredential(
          credential: credential,
          newSecretValue: secret.isEmpty ? null : secret,
        );
    _rotateSecretController.clear();
  }

  Future<void> _submitGrants(Credential credential) async {
    await ref.read(credentialsControllerProvider.notifier).saveBotGrants(
          credential: credential,
          allowedBotIds: _splitCsv(_grantsController.text),
        );
  }

  Future<void> _confirmRevoke(Credential credential) async {
    final confirmed = await showHugoDialog<bool>(
      context: context,
      builder: (BuildContext dialogContext) {
        return HugoDialog(
          key: const Key('credential-revoke-dialog'),
          title: 'Revoke credential?',
          content: Text(
            'Revoking "${credential.name}" immediately prevents all bots and daemons from resolving this credential.',
          ),
          actions: <Widget>[
            HugoButton(
              key: const Key('credential-revoke-dismiss'),
              label: 'Cancel',
              variant: HugoButtonVariant.ghost,
              size: HugoButtonSize.sm,
              onPressed: () => Navigator.of(dialogContext).pop(false),
            ),
            HugoButton(
              key: const Key('credential-revoke-confirm'),
              label: 'Revoke',
              variant: HugoButtonVariant.danger,
              size: HugoButtonSize.sm,
              onPressed: () => Navigator.of(dialogContext).pop(true),
            ),
          ],
        );
      },
    );

    if (confirmed == true) {
      await ref
          .read(credentialsControllerProvider.notifier)
          .revokeCredential(credential);
    }
  }

  @override
  Widget build(BuildContext context) {
    final vaultState = ref.watch(credentialsControllerProvider);
    final permissionsAsync = ref.watch(shellPermissionsProvider);
    final permissions = permissionsAsync.maybeWhen(
      data: (ShellPermissions p) => p,
      orElse: ShellPermissions.empty,
    );
    final canRead = permissions.can('credential', 'read');
    final canWrite = permissions.can('credential', 'write');
    final canAdmin = permissions.can('credential', 'admin');
    final effectiveStatus = widget.forcedStatus ?? vaultState.status;

    return KeyedSubtree(
      key: const Key('credentials-page'),
      child: LayoutBuilder(
        builder: (BuildContext context, BoxConstraints constraints) {
          final isWide = constraints.maxWidth >= _kCredentialsWideBreakpoint;
          return Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              _VaultHeader(
                itemCount: vaultState.items.length,
                scopeFilter: vaultState.scopeFilter,
                showCreateForm: _showCreateForm,
                canRead: canRead,
                onScopeFilterChanged: (CredentialScope? scope) {
                  ref
                      .read(credentialsControllerProvider.notifier)
                      .setScopeFilter(scope);
                },
                onToggleCreate: () {
                  setState(() {
                    _showCreateForm = !_showCreateForm;
                    if (!_showCreateForm) {
                      _secretController.clear();
                    }
                  });
                },
                onRefresh: () {
                  ref.read(credentialsControllerProvider.notifier).refresh();
                },
              ),
              if (vaultState.feedbackMessage != null)
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 8, 20, 0),
                  child: HugoToast(
                    key: const Key('credential-feedback'),
                    kind: HugoStatusKind.ok,
                    statusLabel: 'Vault updated',
                    message: vaultState.feedbackMessage!,
                  ),
                ),
              if (vaultState.actionError != null)
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 8, 20, 0),
                  child: HugoToast(
                    key: const Key('credential-action-error'),
                    kind: HugoStatusKind.error,
                    statusLabel: 'Vault error',
                    message: vaultState.actionError!,
                  ),
                ),
              if (_showCreateForm && canWrite)
                ConstrainedBox(
                  constraints: BoxConstraints(
                    maxHeight: constraints.hasBoundedHeight
                        ? constraints.maxHeight * 0.55
                        : double.infinity,
                  ),
                  child: SingleChildScrollView(
                    child: _CreateCredentialForm(
                      isWide: isWide,
                      canAdmin: canAdmin,
                      isSaving: vaultState.isSaving,
                      nameController: _nameController,
                      sitesController: _sitesController,
                      usernameController: _usernameController,
                      secretController: _secretController,
                      selectedKind: _createKind,
                      selectedScope: _createScope,
                      onKindChanged: (CredentialKind kind) {
                        setState(() {
                          _createKind = kind;
                        });
                      },
                      onScopeChanged: (CredentialScope scope) {
                        setState(() {
                          _createScope = scope;
                        });
                      },
                      onSave: _submitCreate,
                      onCancel: () {
                        _secretController.clear();
                        setState(() {
                          _showCreateForm = false;
                        });
                      },
                    ),
                  ),
                ),
              Expanded(
                child: !canRead &&
                        widget.forcedStatus == null &&
                        permissionsAsync.hasValue
                    ? _VaultRestrictedView()
                    : HugoScreenStateView(
                        status: effectiveStatus,
                        title: 'Credentials & Saved Logins Vault',
                        emptyMessage:
                            'No encrypted credentials saved yet. Add a credential to grant bots scoped access without exposing plaintext.',
                        errorMessage: vaultState.errorMessage ??
                            'Unable to load credentials vault.',
                        offlineMessage: vaultState.errorMessage ??
                            'Offline — showing cached vault metadata',
                        animateSkeleton: false,
                        onRetry: () {
                          ref
                              .read(credentialsControllerProvider.notifier)
                              .refresh();
                        },
                        readyChild: _VaultBody(
                          isWide: isWide,
                          state: vaultState,
                          canWrite: canWrite,
                          canAdmin: canAdmin,
                          rotateSecretController: _rotateSecretController,
                          grantsController: _grantsController,
                          onSelect: (String id) {
                            ref
                                .read(credentialsControllerProvider.notifier)
                                .selectCredential(id);
                          },
                          onRotate: _submitRotate,
                          onSaveGrants: _submitGrants,
                          onRevoke: _confirmRevoke,
                        ),
                      ),
              ),
            ],
          );
        },
      ),
    );
  }
}

class _VaultRestrictedView extends StatelessWidget {
  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Center(
      key: const Key('credentials-permission-denied'),
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            HugoStatusPill(kind: HugoStatusKind.warn, label: 'Restricted'),
            const SizedBox(height: 12),
            Text(
              'Credentials vault requires credential:read capability.',
              textAlign: TextAlign.center,
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _VaultHeader extends StatelessWidget {
  const _VaultHeader({
    required this.itemCount,
    required this.scopeFilter,
    required this.showCreateForm,
    required this.canRead,
    required this.onScopeFilterChanged,
    required this.onToggleCreate,
    required this.onRefresh,
  });

  final int itemCount;
  final CredentialScope? scopeFilter;
  final bool showCreateForm;
  final bool canRead;
  final ValueChanged<CredentialScope?> onScopeFilterChanged;
  final VoidCallback onToggleCreate;
  final VoidCallback onRefresh;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        border: Border(bottom: BorderSide(color: tokens.fillBorder)),
      ),
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Wrap(
              spacing: 10,
              runSpacing: 6,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                Text(
                  'Credentials & Saved Logins Vault',
                  style: Theme.of(context).textTheme.headlineSmall,
                ),
                HugoStatusPill(
                  kind: HugoStatusKind.info,
                  label: '$itemCount stored',
                ),
              ],
            ),
            const SizedBox(height: 4),
            Text(
              'Envelope-encrypted credentials and saved logins. Secret values are write-only and never displayed.',
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                PermissionGate(
                  obj: 'credential',
                  act: 'write',
                  child: HugoButton(
                    key: const Key('credential-new'),
                    label: showCreateForm ? 'Close form' : 'New credential',
                    leadingIcon: showCreateForm ? Icons.close : Icons.add,
                    onPressed: onToggleCreate,
                  ),
                ),
                if (canRead)
                  HugoButton(
                    key: const Key('credentials-refresh'),
                    label: 'Refresh',
                    leadingIcon: Icons.refresh,
                    variant: HugoButtonVariant.secondary,
                    onPressed: onRefresh,
                  ),
              ],
            ),
            if (canRead) ...<Widget>[
              const SizedBox(height: 12),
              Wrap(
                spacing: 8,
                runSpacing: 6,
                children: <Widget>[
                  HugoChip(
                    key: const Key('credential-scope-all'),
                    label: 'All scopes',
                    selected: scopeFilter == null,
                    onTap: () => onScopeFilterChanged(null),
                  ),
                  for (final scope in CredentialScope.values)
                    HugoChip(
                      key: Key('credential-scope-${scope.value}'),
                      label: _scopeLabel(scope),
                      selected: scopeFilter == scope,
                      onTap: () => onScopeFilterChanged(scope),
                    ),
                ],
              ),
            ],
          ],
        ),
      ),
    );
  }
}

class _CreateCredentialForm extends StatelessWidget {
  const _CreateCredentialForm({
    required this.isWide,
    required this.canAdmin,
    required this.isSaving,
    required this.nameController,
    required this.sitesController,
    required this.usernameController,
    required this.secretController,
    required this.selectedKind,
    required this.selectedScope,
    required this.onKindChanged,
    required this.onScopeChanged,
    required this.onSave,
    required this.onCancel,
  });

  final bool isWide;
  final bool canAdmin;
  final bool isSaving;
  final TextEditingController nameController;
  final TextEditingController sitesController;
  final TextEditingController usernameController;
  final TextEditingController secretController;
  final CredentialKind selectedKind;
  final CredentialScope selectedScope;
  final ValueChanged<CredentialKind> onKindChanged;
  final ValueChanged<CredentialScope> onScopeChanged;
  final VoidCallback onSave;
  final VoidCallback onCancel;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final availableScopes = <CredentialScope>[
      CredentialScope.user,
      CredentialScope.bot,
      if (canAdmin) CredentialScope.account,
    ];

    return DecoratedBox(
      key: const Key('credential-create-form'),
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        border: Border(bottom: BorderSide(color: tokens.fillBorder)),
      ),
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Text(
                    'Add encrypted credential',
                    style: Theme.of(context).textTheme.titleSmall,
                  ),
                ),
                HugoStatusPill(
                  kind: HugoStatusKind.info,
                  label: 'Write-only secret',
                ),
              ],
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 12,
              runSpacing: 10,
              children: <Widget>[
                SizedBox(
                  width: isWide ? 240 : double.infinity,
                  child: HugoTextField(
                    key: const Key('credential-name-input'),
                    controller: nameController,
                    label: 'Credential name',
                    hintText: 'e.g. Acme ERP Login',
                  ),
                ),
                SizedBox(
                  width: isWide ? 240 : double.infinity,
                  child: HugoTextField(
                    key: const Key('credential-username-input'),
                    controller: usernameController,
                    label: 'Username hint',
                    hintText: 'e.g. ops@acme.test',
                  ),
                ),
                SizedBox(
                  width: isWide ? 260 : double.infinity,
                  child: HugoTextField(
                    key: const Key('credential-sites-input'),
                    controller: sitesController,
                    label: 'Site patterns (comma-separated)',
                    hintText: 'https://*.acme.test/*',
                  ),
                ),
                SizedBox(
                  width: isWide ? 260 : double.infinity,
                  child: HugoTextField(
                    key: const Key('credential-secret-input'),
                    controller: secretController,
                    label: 'Secret / Password (masked)',
                    hintText: 'Enter write-only secret',
                    obscureText: true,
                  ),
                ),
              ],
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 6,
              children: <Widget>[
                for (final kind in CredentialKind.values)
                  HugoChip(
                    key: Key('credential-kind-${kind.value}'),
                    label: _kindLabel(kind),
                    selected: selectedKind == kind,
                    onTap: () => onKindChanged(kind),
                  ),
              ],
            ),
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 6,
              children: <Widget>[
                for (final scope in availableScopes)
                  HugoChip(
                    key: Key('credential-create-scope-${scope.value}'),
                    label: 'Scope: ${_scopeLabel(scope)}',
                    selected: selectedScope == scope,
                    onTap: () => onScopeChanged(scope),
                  ),
              ],
            ),
            const SizedBox(height: 14),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                HugoButton(
                  key: const Key('credential-save'),
                  label: isSaving ? 'Sealing…' : 'Save credential',
                  leadingIcon: Icons.lock_outline,
                  loading: isSaving,
                  onPressed: onSave,
                ),
                HugoButton(
                  key: const Key('credential-create-cancel'),
                  label: 'Cancel',
                  variant: HugoButtonVariant.ghost,
                  onPressed: onCancel,
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

class _VaultBody extends StatelessWidget {
  const _VaultBody({
    required this.isWide,
    required this.state,
    required this.canWrite,
    required this.canAdmin,
    required this.rotateSecretController,
    required this.grantsController,
    required this.onSelect,
    required this.onRotate,
    required this.onSaveGrants,
    required this.onRevoke,
  });

  final bool isWide;
  final CredentialsState state;
  final bool canWrite;
  final bool canAdmin;
  final TextEditingController rotateSecretController;
  final TextEditingController grantsController;
  final ValueChanged<String> onSelect;
  final ValueChanged<Credential> onRotate;
  final ValueChanged<Credential> onSaveGrants;
  final ValueChanged<Credential> onRevoke;

  @override
  Widget build(BuildContext context) {
    final listView = ListView.separated(
      key: const Key('credentials-list'),
      padding: const EdgeInsets.all(20),
      itemCount: state.items.length,
      separatorBuilder: (_, _) => const SizedBox(height: 8),
      itemBuilder: (BuildContext context, int index) {
        final item = state.items[index];
        final isRevoked = item.revokedAt != null;
        final isSelected = state.selectedCredential?.id == item.id;
        final subtitleParts = <String>[
          _kindLabel(item.kind),
          'Scope: ${_scopeLabel(item.scope)}',
          if ((item.usernameHint ?? '').isNotEmpty)
            'User: ${item.usernameHint}',
          if (item.sitePatterns.isNotEmpty) item.sitePatterns.join(', '),
          'v${item.version} · ${item.keyVersion}',
        ];
        return KeyedSubtree(
          key: Key('credential-row-${item.id}'),
          child: HugoListRow(
            title: item.name,
            subtitle: subtitleParts.join(' · '),
            selected: isSelected,
            onTap: () => onSelect(item.id),
            trailing: HugoStatusPill(
              kind: isRevoked ? HugoStatusKind.error : HugoStatusKind.ok,
              label: isRevoked ? 'Revoked' : 'Active',
            ),
          ),
        );
      },
    );

    final selected = state.selectedCredential;
    if (selected == null) return listView;

    final canMutateSelected = canWrite &&
        (selected.scope != CredentialScope.account || canAdmin);

    final detailView = _CredentialDetailPanel(
      credential: selected,
      canMutate: canMutateSelected,
      isRotating: state.isRotating,
      isSavingGrants: state.isSavingGrants,
      isRevoking: state.isRevoking,
      rotateSecretController: rotateSecretController,
      grantsController: grantsController,
      onRotate: () => onRotate(selected),
      onSaveGrants: () => onSaveGrants(selected),
      onRevoke: () => onRevoke(selected),
    );

    if (isWide) {
      return Row(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: <Widget>[
          Expanded(flex: 5, child: listView),
          VerticalDivider(
            width: 1,
            thickness: 1,
            color: context.hugoTokens.fillBorder,
          ),
          Expanded(flex: 5, child: detailView),
        ],
      );
    }

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: <Widget>[
        Expanded(flex: 4, child: listView),
        Divider(
          height: 1,
          thickness: 1,
          color: context.hugoTokens.fillBorder,
        ),
        Expanded(flex: 6, child: detailView),
      ],
    );
  }
}

class _CredentialDetailPanel extends StatelessWidget {
  const _CredentialDetailPanel({
    required this.credential,
    required this.canMutate,
    required this.isRotating,
    required this.isSavingGrants,
    required this.isRevoking,
    required this.rotateSecretController,
    required this.grantsController,
    required this.onRotate,
    required this.onSaveGrants,
    required this.onRevoke,
  });

  final Credential credential;
  final bool canMutate;
  final bool isRotating;
  final bool isSavingGrants;
  final bool isRevoking;
  final TextEditingController rotateSecretController;
  final TextEditingController grantsController;
  final VoidCallback onRotate;
  final VoidCallback onSaveGrants;
  final VoidCallback onRevoke;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final monoFamily = tokens.typeFontMono.split(',').first.trim();
    final isRevoked = credential.revokedAt != null;

    return SingleChildScrollView(
      key: const Key('credential-detail'),
      padding: const EdgeInsets.all(20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Row(
            children: <Widget>[
              Expanded(
                child: Text(
                  credential.name,
                  style: Theme.of(context).textTheme.titleMedium,
                ),
              ),
              HugoStatusPill(
                key: const Key('credential-detail-status'),
                kind: isRevoked ? HugoStatusKind.error : HugoStatusKind.ok,
                label: isRevoked ? 'Revoked' : 'Active',
              ),
            ],
          ),
          const SizedBox(height: 8),
          Text(
            'Secret material is sealed with AES-256-GCM (${credential.keyVersion}) and is never readable in the UI.',
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              color: tokens.inkSecondary,
            ),
          ),
          const SizedBox(height: 12),
          DecoratedBox(
            decoration: BoxDecoration(
              color: tokens.surfaceCard,
              borderRadius: BorderRadius.circular(tokens.radiusLg),
              border: Border.all(color: tokens.fillBorder),
            ),
            child: Padding(
              padding: const EdgeInsets.all(14),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: <Widget>[
                  Text(
                    'Kind: ${_kindLabel(credential.kind)} · Scope: ${_scopeLabel(credential.scope)} · Version: v${credential.version}',
                    style: TextStyle(
                      fontSize: tokens.typeCaptionSize,
                      color: tokens.inkPrimary,
                    ),
                  ),
                  const SizedBox(height: 4),
                  Text(
                    'Username hint: ${credential.usernameHint ?? '—'}',
                    style: TextStyle(
                      fontFamily: monoFamily,
                      fontSize: tokens.typeCaptionSize,
                      color: tokens.inkSecondary,
                    ),
                  ),
                  const SizedBox(height: 4),
                  Text(
                    'Site patterns: ${credential.sitePatterns.isEmpty ? 'Any' : credential.sitePatterns.join(', ')}',
                    style: TextStyle(
                      fontFamily: monoFamily,
                      fontSize: tokens.typeCaptionSize,
                      color: tokens.inkSecondary,
                    ),
                  ),
                  const SizedBox(height: 4),
                  Text(
                    'Rotated: ${_formatVaultTime(credential.rotatedAt)} · Last used: ${_formatVaultTime(credential.lastUsedAt)}',
                    style: TextStyle(
                      fontSize: tokens.typeCaptionSize,
                      color: tokens.inkMuted,
                    ),
                  ),
                  const SizedBox(height: 6),
                  Wrap(
                    spacing: 6,
                    runSpacing: 6,
                    children: <Widget>[
                      if (credential.allowedBotIds.isEmpty)
                        HugoStatusPill(
                          kind: HugoStatusKind.idle,
                          label: 'No bots granted',
                        )
                      else
                        for (final botId in credential.allowedBotIds)
                          HugoChip(
                            label: 'Bot: $botId',
                            selected: true,
                          ),
                    ],
                  ),
                ],
              ),
            ),
          ),
          if (canMutate && !isRevoked) ...<Widget>[
            const SizedBox(height: 16),
            Text(
              'Rotate secret or re-wrap KEK',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 8),
            HugoTextField(
              key: const Key('credential-rotate-secret-input'),
              controller: rotateSecretController,
              label: 'Replacement secret (optional, masked)',
              hintText: 'Leave blank to re-wrap existing DEK',
              obscureText: true,
            ),
            const SizedBox(height: 8),
            HugoButton(
              key: const Key('credential-rotate'),
              label: isRotating ? 'Rotating…' : 'Rotate secret',
              leadingIcon: Icons.sync,
              variant: HugoButtonVariant.secondary,
              size: HugoButtonSize.sm,
              loading: isRotating,
              onPressed: onRotate,
            ),
            const SizedBox(height: 16),
            Text(
              'Bot access grants',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 8),
            HugoTextField(
              key: const Key('credential-grants-input'),
              controller: grantsController,
              label: 'Allowed bot IDs (comma-separated)',
              hintText: 'e.g. bot_atlas, bot_scout',
            ),
            const SizedBox(height: 8),
            HugoButton(
              key: const Key('credential-grants-save'),
              label: isSavingGrants ? 'Saving grants…' : 'Save bot grants',
              leadingIcon: Icons.verified_user_outlined,
              variant: HugoButtonVariant.secondary,
              size: HugoButtonSize.sm,
              loading: isSavingGrants,
              onPressed: onSaveGrants,
            ),
            const SizedBox(height: 16),
            HugoButton(
              key: const Key('credential-revoke'),
              label: isRevoking ? 'Revoking…' : 'Revoke credential',
              leadingIcon: Icons.block,
              variant: HugoButtonVariant.danger,
              size: HugoButtonSize.sm,
              loading: isRevoking,
              onPressed: onRevoke,
            ),
          ],
        ],
      ),
    );
  }
}
