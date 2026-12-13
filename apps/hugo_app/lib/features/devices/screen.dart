import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/router.dart';
import '../../app/screen_state.dart';
import '../../app/shell.dart';
import 'controller.dart';

/// `S16 Devices` (`/devices`) — inspect linked hosts, companions, phones, and
/// browser extensions, approve device link codes, handle token re-auth requests
/// (`CR-017`), and revoke compromised devices.
class DevicesScreen extends ConsumerStatefulWidget {
  const DevicesScreen({
    super.key,
    this.animateSkeleton = true,
  });

  final bool animateSkeleton;

  @override
  ConsumerState<DevicesScreen> createState() => _DevicesScreenState();
}

class _DevicesScreenState extends ConsumerState<DevicesScreen> {
  final TextEditingController _codeController = TextEditingController();
  final TextEditingController _deviceNameController = TextEditingController();

  @override
  void dispose() {
    _codeController.dispose();
    _deviceNameController.dispose();
    super.dispose();
  }

  Future<void> _confirmRevoke(Device device) async {
    final id = device.id;
    if (id == null || id.isEmpty) return;
    final confirmed = await showHugoDialog<bool>(
      context: context,
      builder: (BuildContext dialogContext) => HugoDialog(
        title: 'Revoke device?',
        description:
            'Revoke ${device.name ?? id}. Its tunnel credential will stop working immediately.',
        actions: <Widget>[
          HugoButton(
            label: 'Cancel',
            variant: HugoButtonVariant.secondary,
            onPressed: () => Navigator.of(dialogContext).pop(false),
          ),
          HugoButton(
            key: const ValueKey<String>('device-revoke-confirm'),
            label: 'Revoke',
            variant: HugoButtonVariant.danger,
            onPressed: () => Navigator.of(dialogContext).pop(true),
          ),
        ],
      ),
    );
    if (confirmed == true && mounted) {
      await ref.read(devicesControllerProvider.notifier).revokeDevice(id);
    }
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(devicesControllerProvider);
    final controller = ref.read(devicesControllerProvider.notifier);
    final permissions = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );

    final canWrite = permissions.can('device', 'write');
    final canAdmin = permissions.can('device', 'admin');
    final canReauth = permissions.can('self', 'write');
    final isOffline = state.status == HugoScreenStatus.offline;

    return SizedBox.expand(
      key: const ValueKey<String>('devices-page'),
      child: HugoScreenStateView(
        status: state.status,
        title: 'No linked devices yet',
        emptyMessage:
            'Link a desktop host, companion, phone, or browser extension to connect it to this account.',
        errorMessage: state.errorMessage ?? 'Unable to load devices.',
        animateSkeleton: widget.animateSkeleton,
        onRetry: () => controller.load(force: true),
        emptyAction: canWrite
            ? Column(
                mainAxisSize: MainAxisSize.min,
                children: <Widget>[
                  if (state.bannerMessage != null &&
                      state.bannerMessage!.isNotEmpty) ...<Widget>[
                    SizedBox(
                      width: 340,
                      child: _DevicesFeedbackBanner(
                        message: state.bannerMessage!,
                      ),
                    ),
                    const SizedBox(height: 10),
                  ],
                  SizedBox(
                    width: 340,
                    child: HugoTextField(
                      key: const ValueKey<String>('device-approve-code'),
                      controller: _codeController,
                      label: 'Device link code',
                      hintText: 'ABCD-1234',
                      errorText: state.approveError,
                    ),
                  ),
                  const SizedBox(height: 10),
                  HugoButton(
                    key: const ValueKey<String>('device-approve'),
                    label: 'Approve device',
                    loading: state.isSubmitting,
                    onPressed: state.isSubmitting
                        ? null
                        : () => controller.approveLink(
                              userCode: _codeController.text,
                              deviceName: _deviceNameController.text,
                            ),
                  ),
                ],
              )
            : null,
        readyChild: LayoutBuilder(
          builder: (BuildContext context, BoxConstraints constraints) {
            final isWide = constraints.maxWidth >= kShellWideBreakpoint;
            return SingleChildScrollView(
              padding: const EdgeInsets.all(20),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: <Widget>[
                  _DevicesHeader(
                    canWrite: canWrite,
                    isSubmitting: state.isSubmitting,
                    onRefresh: () => controller.load(force: true),
                    onOpenLinkPage: () =>
                        GoRouter.maybeOf(context)?.go(HugoRoutes.link),
                  ),
                  if (state.bannerMessage != null &&
                      state.bannerMessage!.isNotEmpty) ...<Widget>[
                    const SizedBox(height: 12),
                    _DevicesFeedbackBanner(message: state.bannerMessage!),
                  ],
                  if (canWrite) ...<Widget>[
                    const SizedBox(height: 14),
                    _ApproveDeviceCard(
                      codeController: _codeController,
                      nameController: _deviceNameController,
                      errorText: state.approveError,
                      isSubmitting: state.isSubmitting,
                      isOffline: isOffline,
                      onApprove: () async {
                        final ok = await controller.approveLink(
                          userCode: _codeController.text,
                          deviceName: _deviceNameController.text,
                        );
                        if (ok && mounted) {
                          _codeController.clear();
                          _deviceNameController.clear();
                        }
                      },
                    ),
                  ],
                  if (state.pendingReauthRequests.isNotEmpty) ...<Widget>[
                    const SizedBox(height: 14),
                    _PendingReauthSection(
                      requests: state.pendingReauthRequests,
                      canApprove: canReauth && !isOffline,
                      isSubmitting: state.isSubmitting,
                      onApprove: (String id) => controller.approveReauth(
                        id,
                        decision: ReauthDecision.ReauthDecisionApprove,
                      ),
                      onDeny: (String id) => controller.approveReauth(
                        id,
                        decision: ReauthDecision.ReauthDecisionDeny,
                      ),
                    ),
                  ],
                  const SizedBox(height: 16),
                  if (isWide)
                    Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: <Widget>[
                        Expanded(
                          flex: 5,
                          child: _DeviceList(
                            devices: state.devices,
                            selectedId: state.selectedDevice?.id,
                            onSelect: controller.selectDevice,
                          ),
                        ),
                        const SizedBox(width: 16),
                        if (state.selectedDevice != null)
                          Expanded(
                            flex: 6,
                            child: _DeviceDetailCard(
                              device: state.selectedDevice!,
                              canAdmin: canAdmin,
                              isSubmitting: state.isSubmitting,
                              isOffline: isOffline,
                              onRevoke: () =>
                                  _confirmRevoke(state.selectedDevice!),
                            ),
                          ),
                      ],
                    )
                  else
                    Column(
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      children: <Widget>[
                        _DeviceList(
                          devices: state.devices,
                          selectedId: state.selectedDevice?.id,
                          onSelect: controller.selectDevice,
                        ),
                        if (state.selectedDevice != null) ...<Widget>[
                          const SizedBox(height: 16),
                          _DeviceDetailCard(
                            device: state.selectedDevice!,
                            canAdmin: canAdmin,
                            isSubmitting: state.isSubmitting,
                            isOffline: isOffline,
                            onRevoke: () =>
                                _confirmRevoke(state.selectedDevice!),
                          ),
                        ],
                      ],
                    ),
                ],
              ),
            );
          },
        ),
      ),
    );
  }
}

class _DevicesHeader extends StatelessWidget {
  const _DevicesHeader({
    required this.canWrite,
    required this.isSubmitting,
    required this.onRefresh,
    required this.onOpenLinkPage,
  });

  final bool canWrite;
  final bool isSubmitting;
  final VoidCallback onRefresh;
  final VoidCallback onOpenLinkPage;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Wrap(
      alignment: WrapAlignment.spaceBetween,
      crossAxisAlignment: WrapCrossAlignment.center,
      spacing: 12,
      runSpacing: 10,
      children: <Widget>[
        Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Text(
              'Devices',
              style: Theme.of(context).textTheme.headlineSmall,
            ),
            const SizedBox(height: 4),
            Text(
              'Hosts, companions, phones, and browser extensions linked to this account.',
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
          ],
        ),
        Row(
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            HugoButton(
              label: 'Refresh',
              variant: HugoButtonVariant.secondary,
              size: HugoButtonSize.sm,
              onPressed: isSubmitting ? null : onRefresh,
            ),
            if (canWrite) ...<Widget>[
              const SizedBox(width: 8),
              HugoButton(
                key: const ValueKey<String>('devices-open-link'),
                label: 'Link via QR / code',
                size: HugoButtonSize.sm,
                onPressed: isSubmitting ? null : onOpenLinkPage,
              ),
            ],
          ],
        ),
      ],
    );
  }
}

class _DevicesFeedbackBanner extends StatelessWidget {
  const _DevicesFeedbackBanner({required this.message});

  final String message;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Container(
      key: const ValueKey<String>('devices-feedback-banner'),
      padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
      decoration: BoxDecoration(
        color: tokens.statusInfoSurface,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.statusInfo),
      ),
      child: Text(
        message,
        style: TextStyle(
          fontSize: tokens.typeBodySize,
          color: tokens.inkPrimary,
        ),
      ),
    );
  }
}

class _ApproveDeviceCard extends StatelessWidget {
  const _ApproveDeviceCard({
    required this.codeController,
    required this.nameController,
    required this.errorText,
    required this.isSubmitting,
    required this.isOffline,
    required this.onApprove,
  });

  final TextEditingController codeController;
  final TextEditingController nameController;
  final String? errorText;
  final bool isSubmitting;
  final bool isOffline;
  final VoidCallback onApprove;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Text(
            'Approve a device link code',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 10),
          Wrap(
            spacing: 10,
            runSpacing: 10,
            crossAxisAlignment: WrapCrossAlignment.end,
            children: <Widget>[
              SizedBox(
                width: 220,
                child: HugoTextField(
                  key: const ValueKey<String>('device-approve-code'),
                  controller: codeController,
                  label: 'One-time code',
                  hintText: 'XXXX-XXXX',
                  errorText: errorText,
                  enabled: !isSubmitting && !isOffline,
                ),
              ),
              SizedBox(
                width: 240,
                child: HugoTextField(
                  key: const ValueKey<String>('device-approve-name'),
                  controller: nameController,
                  label: 'Device name (optional)',
                  hintText: 'e.g. Studio MacBook',
                  enabled: !isSubmitting && !isOffline,
                ),
              ),
              HugoButton(
                key: const ValueKey<String>('device-approve'),
                label: 'Approve device',
                leadingIcon: Icons.verified_outlined,
                loading: isSubmitting,
                onPressed: isSubmitting || isOffline ? null : onApprove,
              ),
            ],
          ),
        ],
      ),
    );
  }
}

class _PendingReauthSection extends StatelessWidget {
  const _PendingReauthSection({
    required this.requests,
    required this.canApprove,
    required this.isSubmitting,
    required this.onApprove,
    required this.onDeny,
  });

  final List<ReauthRequest> requests;
  final bool canApprove;
  final bool isSubmitting;
  final ValueChanged<String> onApprove;
  final ValueChanged<String> onDeny;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Container(
      key: const ValueKey<String>('devices-reauth-section'),
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: tokens.statusWarnSurface,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.statusWarn),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Row(
            children: <Widget>[
              HugoStatusPill(
                kind: HugoStatusKind.warn,
                label: 'Re-auth requested',
              ),
              const SizedBox(width: 10),
              Text(
                '${requests.length} headless worker(s) awaiting approval',
                style: Theme.of(context).textTheme.titleSmall,
              ),
            ],
          ),
          const SizedBox(height: 10),
          for (final req in requests)
            Padding(
              padding: const EdgeInsets.only(top: 6),
              child: Row(
                children: <Widget>[
                  Expanded(
                    child: Text(
                      '${req.deviceName ?? req.deviceId ?? req.id} · ${req.tokenClass.value} · ${req.reason}',
                      style: TextStyle(
                        fontSize: tokens.typeBodySize,
                        color: tokens.inkPrimary,
                      ),
                    ),
                  ),
                  if (canApprove) ...<Widget>[
                    HugoButton(
                      key: ValueKey<String>('device-reauth-approve-${req.id}'),
                      label: 'Approve',
                      size: HugoButtonSize.sm,
                      onPressed: isSubmitting ? null : () => onApprove(req.id),
                    ),
                    const SizedBox(width: 6),
                    HugoButton(
                      key: ValueKey<String>('device-reauth-deny-${req.id}'),
                      label: 'Deny',
                      variant: HugoButtonVariant.danger,
                      size: HugoButtonSize.sm,
                      onPressed: isSubmitting ? null : () => onDeny(req.id),
                    ),
                  ],
                ],
              ),
            ),
        ],
      ),
    );
  }
}

class _DeviceList extends StatelessWidget {
  const _DeviceList({
    required this.devices,
    required this.selectedId,
    required this.onSelect,
  });

  final List<Device> devices;
  final String? selectedId;
  final ValueChanged<String> onSelect;

  @override
  Widget build(BuildContext context) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: <Widget>[
        for (var i = 0; i < devices.length; i++) ...<Widget>[
          if (i > 0) const SizedBox(height: 8),
          HugoListRow(
            key: ValueKey<String>('device-row-${devices[i].id ?? i}'),
            title: devices[i].name ?? devices[i].id ?? 'Device',
            subtitle: _deviceSubtitle(devices[i]),
            selected: devices[i].id == selectedId,
            trailing: _deviceStatusPill(devices[i]),
            onTap: () {
              final id = devices[i].id;
              if (id != null) onSelect(id);
            },
          ),
        ],
      ],
    );
  }
}

class _DeviceDetailCard extends StatelessWidget {
  const _DeviceDetailCard({
    required this.device,
    required this.canAdmin,
    required this.isSubmitting,
    required this.isOffline,
    required this.onRevoke,
  });

  final Device device;
  final bool canAdmin;
  final bool isSubmitting;
  final bool isOffline;
  final VoidCallback onRevoke;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final isRevoked = device.revokedAt != null;

    return Container(
      key: const ValueKey<String>('device-detail-card'),
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Row(
            children: <Widget>[
              Expanded(
                child: Text(
                  device.name ?? device.id ?? 'Device',
                  style: Theme.of(context).textTheme.titleMedium,
                ),
              ),
              _deviceStatusPill(device),
            ],
          ),
          const SizedBox(height: 10),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: <Widget>[
              HugoChip(label: device.kind ?? 'desktop'),
              if (device.endpointKind != null)
                HugoChip(label: device.endpointKind!.value),
              if (device.tokenClass != null)
                HugoChip(label: device.tokenClass!.value),
            ],
          ),
          const SizedBox(height: 12),
          if (device.version != null && device.version!.isNotEmpty) ...<Widget>[
            Text(
              'Version: ${device.version}',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 4),
          ],
          if (device.lastSeenAt != null)
            Text(
              'Last seen: ${device.lastSeenAt!.toUtc().toIso8601String()}',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkSecondary,
              ),
            ),
          if (device.expiresAt != null) ...<Widget>[
            const SizedBox(height: 4),
            Text(
              'Credential expires: ${device.expiresAt!.toUtc().toIso8601String()}',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkSecondary,
              ),
            ),
          ],
          if (isRevoked) ...<Widget>[
            const SizedBox(height: 4),
            Text(
              'Revoked at: ${device.revokedAt!.toUtc().toIso8601String()}',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.statusError,
              ),
            ),
          ],
          if (canAdmin) ...<Widget>[
            const SizedBox(height: 16),
            HugoButton(
              key: const ValueKey<String>('device-revoke'),
              label: isRevoked ? 'Revoked' : 'Revoke device',
              leadingIcon: Icons.block,
              variant: HugoButtonVariant.danger,
              size: HugoButtonSize.sm,
              loading: isSubmitting,
              onPressed:
                  isRevoked || isSubmitting || isOffline ? null : onRevoke,
            ),
          ],
        ],
      ),
    );
  }
}

String _deviceSubtitle(Device d) {
  final parts = <String>[
    d.kind ?? 'device',
    if (d.tokenClass != null) d.tokenClass!.value,
    if (d.version != null && d.version!.isNotEmpty) 'v${d.version}',
  ];
  return parts.join(' · ');
}

HugoStatusPill _deviceStatusPill(Device d) {
  if (d.revokedAt != null) {
    return HugoStatusPill(kind: HugoStatusKind.error, label: 'Revoked');
  }
  if (d.reauthRequired == true) {
    return HugoStatusPill(kind: HugoStatusKind.warn, label: 'Re-auth required');
  }
  return HugoStatusPill(kind: HugoStatusKind.ok, label: 'Linked');
}
