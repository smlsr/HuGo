import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/router.dart';
import '../../app/screen_state.dart';
import '../../app/shell.dart';
import 'controller.dart';

/// `S30 Link a device` (`/link`) — approve a desktop host, companion, or
/// browser extension by entering its one-time code or scanning a QR code.
class DeviceLinkScreen extends ConsumerStatefulWidget {
  const DeviceLinkScreen({
    super.key,
    this.initialCode,
    this.animateSkeleton = true,
  });

  final String? initialCode;
  final bool animateSkeleton;

  @override
  ConsumerState<DeviceLinkScreen> createState() => _DeviceLinkScreenState();
}

class _DeviceLinkScreenState extends ConsumerState<DeviceLinkScreen> {
  late final TextEditingController _codeController;
  final TextEditingController _nameController = TextEditingController();
  String _selectedKind = 'desktop';

  @override
  void initState() {
    super.initState();
    _codeController = TextEditingController(
      text: widget.initialCode != null
          ? normalizeLinkCode(widget.initialCode!)
          : '',
    );
    Future<void>.microtask(() {
      if (mounted) {
        ref.read(deviceLinkControllerProvider.notifier).clearApproval();
      }
    });
  }

  @override
  void didUpdateWidget(covariant DeviceLinkScreen oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.initialCode != widget.initialCode) {
      final normalized = widget.initialCode != null
          ? normalizeLinkCode(widget.initialCode!)
          : '';
      _codeController.value = TextEditingValue(
        text: normalized,
        selection: TextSelection.collapsed(offset: normalized.length),
      );
      Future<void>.microtask(() {
        if (mounted) {
          ref.read(deviceLinkControllerProvider.notifier).clearApproval();
        }
      });
    }
  }

  @override
  void dispose() {
    _codeController.dispose();
    _nameController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(deviceLinkControllerProvider);
    final controller = ref.read(deviceLinkControllerProvider.notifier);
    final permissions = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );
    final canLink = permissions.can('device', 'write');
    final isOffline = state.status == HugoScreenStatus.offline;
    final tokens = context.hugoTokens;

    return SizedBox.expand(
      key: const ValueKey<String>('link-device-page'),
      child: HugoScreenStateView(
        status: state.status,
        title: 'Waiting for QR code',
        emptyMessage:
            'Point your device camera at the pairing QR code, or switch back to enter the code manually.',
        errorMessage: state.errorMessage ?? 'Unable to approve device link.',
        animateSkeleton: widget.animateSkeleton,
        onRetry: controller.resetError,
        emptyAction: HugoButton(
          key: const ValueKey<String>('link-manual-mode'),
          label: 'Enter code manually',
          onPressed: () =>
              controller.setInputMode(DeviceLinkInputMode.manualCode),
        ),
        readyChild: LayoutBuilder(
          builder: (BuildContext context, BoxConstraints constraints) {
            final isWide = constraints.maxWidth >= kShellWideBreakpoint;
            return SingleChildScrollView(
              padding: const EdgeInsets.all(20),
              child: Center(
                child: ConstrainedBox(
                  constraints: BoxConstraints(maxWidth: isWide ? 620 : 480),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: <Widget>[
                      Row(
                        children: <Widget>[
                          Expanded(
                            child: Text(
                              'Link a device',
                              style: Theme.of(context).textTheme.headlineSmall,
                            ),
                          ),
                          HugoStatusPill(
                            kind: state.approvedResponse != null
                                ? HugoStatusKind.ok
                                : (canLink
                                    ? HugoStatusKind.info
                                    : HugoStatusKind.idle),
                            label: state.approvedResponse != null
                                ? 'Device linked'
                                : (canLink ? 'Ready to pair' : 'Read only'),
                          ),
                        ],
                      ),
                      const SizedBox(height: 6),
                      Text(
                        'Approve a HUGO desktop host, companion, or browser extension using its one-time pairing code.',
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                      const SizedBox(height: 16),
                      if (state.approvedResponse != null) ...<Widget>[
                        Container(
                          key: const ValueKey<String>('link-success-banner'),
                          padding: const EdgeInsets.all(16),
                          decoration: BoxDecoration(
                            color: tokens.statusOkSurface,
                            borderRadius: BorderRadius.circular(tokens.radiusLg),
                            border: Border.all(color: tokens.statusOk),
                          ),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: <Widget>[
                              Row(
                                children: <Widget>[
                                  HugoStatusPill(
                                    kind: HugoStatusKind.ok,
                                    label: 'Linked',
                                  ),
                                  const SizedBox(width: 10),
                                  Text(
                                    'Device linked',
                                    style:
                                        Theme.of(context).textTheme.titleMedium,
                                  ),
                                ],
                              ),
                              const SizedBox(height: 8),
                              Text(
                                state.approvedDeviceName != null &&
                                        state.approvedDeviceName!.isNotEmpty
                                    ? '${state.approvedDeviceName} (${state.approvedResponse!.userCode}) has been approved.'
                                    : 'Code ${state.approvedResponse!.userCode} has been approved. Your device will finish connecting automatically.',
                                style: TextStyle(
                                  fontSize: tokens.typeBodySize,
                                  color: tokens.inkPrimary,
                                ),
                              ),
                              const SizedBox(height: 12),
                              HugoButton(
                                label: 'View linked devices',
                                variant: HugoButtonVariant.secondary,
                                size: HugoButtonSize.sm,
                                onPressed: () => GoRouter.maybeOf(context)
                                    ?.go(HugoRoutes.devices),
                              ),
                            ],
                          ),
                        ),
                        const SizedBox(height: 16),
                      ],
                      if (!canLink)
                        Container(
                          key: const ValueKey<String>('link-permission-notice'),
                          padding: const EdgeInsets.all(16),
                          decoration: BoxDecoration(
                            color: tokens.surfaceCard,
                            borderRadius: BorderRadius.circular(tokens.radiusLg),
                            border: Border.all(color: tokens.fillBorder),
                          ),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: <Widget>[
                              HugoStatusPill(
                                kind: HugoStatusKind.warn,
                                label: 'Permission required',
                              ),
                              const SizedBox(height: 8),
                              Text(
                                'Your account permissions do not include device linking (device:write).',
                                style: TextStyle(
                                  fontSize: tokens.typeBodySize,
                                  color: tokens.inkSecondary,
                                ),
                              ),
                            ],
                          ),
                        )
                      else
                        Container(
                          padding: const EdgeInsets.all(18),
                          decoration: BoxDecoration(
                            color: tokens.surfaceCard,
                            borderRadius: BorderRadius.circular(tokens.radiusLg),
                            border: Border.all(color: tokens.fillBorder),
                          ),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.stretch,
                            children: <Widget>[
                              Wrap(
                                spacing: 8,
                                runSpacing: 8,
                                alignment: WrapAlignment.spaceBetween,
                                crossAxisAlignment: WrapCrossAlignment.center,
                                children: <Widget>[
                                  Text(
                                    'Enter pairing code',
                                    style:
                                        Theme.of(context).textTheme.titleMedium,
                                  ),
                                  HugoButton(
                                    key: const ValueKey<String>('link-qr-mode'),
                                    label: 'Scan QR instead',
                                    leadingIcon: Icons.qr_code_scanner,
                                    variant: HugoButtonVariant.ghost,
                                    size: HugoButtonSize.sm,
                                    onPressed: state.isSubmitting
                                        ? null
                                        : () => controller.setInputMode(
                                              DeviceLinkInputMode.qrScan,
                                            ),
                                  ),
                                ],
                              ),
                              const SizedBox(height: 12),
                              HugoTextField(
                                key: const ValueKey<String>('link-code-input'),
                                controller: _codeController,
                                label: 'Device code',
                                hintText: 'XXXX-XXXX',
                                helperText:
                                    'Codes expire 10 minutes after generation.',
                                errorText: state.validationError,
                                enabled: !state.isSubmitting && !isOffline,
                              ),
                              const SizedBox(height: 12),
                              HugoTextField(
                                key: const ValueKey<String>(
                                  'link-device-name-input',
                                ),
                                controller: _nameController,
                                label: 'Friendly name (optional)',
                                hintText: 'e.g. Work Laptop or Chrome Extension',
                                enabled: !state.isSubmitting && !isOffline,
                              ),
                              const SizedBox(height: 12),
                              Text(
                                'Device type',
                                style: TextStyle(
                                  fontSize: tokens.typeCaptionSize,
                                  color: tokens.inkSecondary,
                                ),
                              ),
                              const SizedBox(height: 6),
                              Wrap(
                                spacing: 8,
                                runSpacing: 8,
                                children: <Widget>[
                                  for (final kind in const <String>[
                                    'desktop',
                                    'server',
                                    'companion',
                                  ])
                                    HugoChip(
                                      key: ValueKey<String>('link-kind-$kind'),
                                      label: kind,
                                      selected: _selectedKind == kind,
                                      enabled: !state.isSubmitting && !isOffline,
                                      onTap: () =>
                                          setState(() => _selectedKind = kind),
                                    ),
                                ],
                              ),
                              const SizedBox(height: 16),
                              HugoButton(
                                key: const ValueKey<String>('link-code-submit'),
                                label: 'Approve and link device',
                                leadingIcon: Icons.link,
                                loading: state.isSubmitting,
                                onPressed: state.isSubmitting || isOffline
                                    ? null
                                    : () => controller.submitCode(
                                          rawCode: _codeController.text,
                                          deviceName: _nameController.text,
                                          kind: _selectedKind,
                                        ),
                              ),
                            ],
                          ),
                        ),
                    ],
                  ),
                ),
              ),
            );
          },
        ),
      ),
    );
  }
}
