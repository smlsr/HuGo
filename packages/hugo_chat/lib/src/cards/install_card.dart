import 'dart:async';

import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import 'card_shell.dart';

/// Permission requested by a plugin on [HugoInstallCard].
@immutable
class HugoPluginPermission {
  const HugoPluginPermission({
    required this.name,
    required this.description,
    this.isNew = false,
  });

  final String name;
  final String description;
  final bool isNew;
}

/// Plugin install / permission-diff consent card carrying `Key('install-consent')`
/// (SCREENS.md S13).
class HugoInstallCard extends StatefulWidget {
  const HugoInstallCard({
    super.key,
    required this.pluginName,
    required this.version,
    required this.publisher,
    required this.permissions,
    required this.onConsent,
    this.onCancel,
    this.isUpdate = false,
    this.installed = false,
    this.canInstall = true,
  });

  final String pluginName;
  final String version;
  final String publisher;
  final List<HugoPluginPermission> permissions;
  final FutureOr<void> Function() onConsent;
  final FutureOr<void> Function()? onCancel;
  final bool isUpdate;
  final bool installed;
  final bool canInstall;

  @override
  State<HugoInstallCard> createState() => _HugoInstallCardState();
}

class _HugoInstallCardState extends State<HugoInstallCard> {
  bool _submitting = false;
  bool _localInstalled = false;
  bool _cancelled = false;
  String? _errorMessage;

  bool get _isInstalled => widget.installed || _localInstalled;

  Future<void> _consent() async {
    if (_submitting || _isInstalled || _cancelled || !widget.canInstall) return;
    setState(() {
      _submitting = true;
      _errorMessage = null;
    });
    try {
      await widget.onConsent();
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _localInstalled = true;
      });
    } catch (err) {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _errorMessage = err.toString();
      });
    }
  }

  Future<void> _cancel() async {
    if (_submitting || _isInstalled || _cancelled || widget.onCancel == null) {
      return;
    }
    setState(() {
      _submitting = true;
      _errorMessage = null;
    });
    try {
      await widget.onCancel!();
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _cancelled = true;
      });
    } catch (err) {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _errorMessage = err.toString();
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final enabled =
        !_isInstalled && !_cancelled && !_submitting && widget.canInstall;

    final HugoStatusKind statusKind;
    final String statusLabel;
    if (_isInstalled) {
      statusKind = HugoStatusKind.ok;
      statusLabel = 'Installed';
    } else if (_cancelled) {
      statusKind = HugoStatusKind.idle;
      statusLabel = 'Cancelled';
    } else {
      statusKind = HugoStatusKind.warn;
      statusLabel = widget.isUpdate ? 'Permission update' : 'Consent required';
    }

    return HugoChatCardShell(
      key: const Key('install-card'),
      title: '${widget.isUpdate ? 'Update' : 'Install'} ${widget.pluginName}',
      subtitle: 'Version ${widget.version} · Published by ${widget.publisher}',
      statusKind: statusKind,
      statusLabel: statusLabel,
      errorMessage: _errorMessage,
      body: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          Text(
            'Requested permissions (${widget.permissions.length})',
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              fontWeight: hugoFontWeight(tokens.typeTitleWeight),
              color: tokens.inkSecondary,
            ),
          ),
          const SizedBox(height: 6),
          for (final perm in widget.permissions)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 3),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: <Widget>[
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: <Widget>[
                        Text(
                          perm.name,
                          style: TextStyle(
                            fontSize: tokens.typeCaptionSize,
                            fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                            color: tokens.inkPrimary,
                          ),
                        ),
                        Text(
                          perm.description,
                          style: TextStyle(
                            fontSize: tokens.typeCaptionSize,
                            color: tokens.inkSecondary,
                          ),
                        ),
                      ],
                    ),
                  ),
                  if (perm.isNew)
                    HugoStatusPill(kind: HugoStatusKind.warn, label: 'New'),
                ],
              ),
            ),
        ],
      ),
      actions: <Widget>[
        HugoButton(
          key: const Key('install-consent'),
          label: _isInstalled
              ? 'Installed'
              : (widget.isUpdate ? 'Approve update' : 'Allow & install'),
          size: HugoButtonSize.sm,
          variant: HugoButtonVariant.primary,
          onPressed: enabled ? _consent : null,
        ),
        if (widget.onCancel != null)
          HugoButton(
            key: const Key('install-cancel'),
            label: 'Cancel',
            size: HugoButtonSize.sm,
            variant: HugoButtonVariant.secondary,
            onPressed: enabled ? _cancel : null,
          ),
      ],
    );
  }
}
