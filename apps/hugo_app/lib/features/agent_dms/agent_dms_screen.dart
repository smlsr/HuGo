import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/repos/bot_repository.dart';
import '../../data/repos/collab_repositories.dart';

String peerInboundModeLabel(PeerInboundMode mode) {
  switch (mode) {
    case PeerInboundMode.allowAll:
      return 'Allow all';
    case PeerInboundMode.approveRequests:
      return 'Approve requests';
    case PeerInboundMode.denyAll:
      return 'Deny all';
  }
}

String peerDeliveryStatusLabel(PeerDelivery? delivery) {
  switch (delivery) {
    case PeerDelivery.delivered:
    case null:
      return 'Delivered';
    case PeerDelivery.pendingApproval:
      return 'Waiting for approval';
    case PeerDelivery.refused:
      return 'Refused';
  }
}

/// S49 — Agent DMs, Peer Policy, Standing Grants, and Pending Peer Requests.
class AgentDmsScreen extends ConsumerStatefulWidget {
  const AgentDmsScreen({
    super.key,
    required this.botId,
    this.initialDmId,
  });

  final String botId;
  final String? initialDmId;

  @override
  ConsumerState<AgentDmsScreen> createState() => _AgentDmsScreenState();
}

class _AgentDmsScreenState extends ConsumerState<AgentDmsScreen> {
  bool _loading = true;
  String? _error;
  String? _deliveryBanner;

  List<DirectMessage> _dms = const <DirectMessage>[];
  String? _selectedDmId;
  List<DirectMessageEntry> _messages = const <DirectMessageEntry>[];
  BotPeerPolicy? _policy;
  List<PeerRequest> _requests = const <PeerRequest>[];

  bool _showNewDm = false;
  bool _maxInboundDirty = false;
  int _loadGen = 0;
  int _selectionEpoch = 0;
  int _messagesGen = 0;
  final TextEditingController _toAddressCtrl = TextEditingController();
  final TextEditingController _newDmTextCtrl = TextEditingController();
  final TextEditingController _replyCtrl = TextEditingController();
  final TextEditingController _maxInboundCtrl = TextEditingController();

  @override
  void initState() {
    super.initState();
    _selectedDmId = widget.initialDmId;
    _load();
  }

  @override
  void didUpdateWidget(covariant AgentDmsScreen oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.botId != widget.botId) {
      ++_loadGen;
      ++_selectionEpoch;
      ++_messagesGen;
      _maxInboundDirty = false;
      _maxInboundCtrl.clear();
      _toAddressCtrl.clear();
      _newDmTextCtrl.clear();
      _replyCtrl.clear();
      _policy = null;
      _dms = const <DirectMessage>[];
      _messages = const <DirectMessageEntry>[];
      _requests = const <PeerRequest>[];
      _error = null;
      _deliveryBanner = null;
      _showNewDm = false;
      _selectedDmId = widget.initialDmId;
      _load();
    }
  }

  @override
  void dispose() {
    _toAddressCtrl.dispose();
    _newDmTextCtrl.dispose();
    _replyCtrl.dispose();
    _maxInboundCtrl.dispose();
    super.dispose();
  }

  Future<void> _load({bool background = false}) async {
    final gen = ++_loadGen;
    final botId = widget.botId;
    if (!background) {
      setState(() {
        _loading = true;
        _error = null;
      });
    }
    ShellPermissions perms;
    try {
      perms = await ref.read(shellPermissionsProvider.future);
    } catch (_) {
      perms = ShellPermissions.empty();
    }
    if (!mounted || gen != _loadGen || widget.botId != botId) return;
    final canReadDm = perms.can('dm', 'read');
    final canReadBot = perms.can('bot', 'read');
    if (!canReadDm && !canReadBot) {
      if (!background) {
        setState(() => _loading = false);
      }
      return;
    }
    try {
      final repo = ref.read(dmsRepositoryProvider);
      final dms = canReadDm
          ? await repo.listBotDirectMessages(botId)
          : const <DirectMessage>[];
      if (!mounted || gen != _loadGen || widget.botId != botId) return;
      final policy =
          canReadBot ? await repo.getBotPeerPolicy(botId) : null;
      if (!mounted || gen != _loadGen || widget.botId != botId) return;
      final requests = canReadBot
          ? await repo.listPeerRequests(
              botId,
              status: PeerRequestStatus.pending,
            )
          : const <PeerRequest>[];
      if (!mounted || gen != _loadGen || widget.botId != botId) return;

      final selEpochAtChoose = _selectionEpoch;
      String? chosenId = _selectedDmId;
      if (dms.isNotEmpty &&
          (chosenId == null || !dms.any((d) => d.id == chosenId))) {
        chosenId = dms.first.id;
      } else if (dms.isEmpty) {
        chosenId = null;
      }
      int? msgGen;
      List<DirectMessageEntry> messages = const <DirectMessageEntry>[];
      if (chosenId != null &&
          canReadDm &&
          selEpochAtChoose == _selectionEpoch) {
        msgGen = ++_messagesGen;
        try {
          messages = await repo.listDirectMessageMessages(chosenId);
        } catch (_) {
          if (mounted &&
              gen == _loadGen &&
              widget.botId == botId &&
              selEpochAtChoose == _selectionEpoch &&
              msgGen == _messagesGen) {
            rethrow;
          }
        }
      }

      if (!mounted || gen != _loadGen || widget.botId != botId) return;
      if (!_maxInboundDirty) {
        if (policy != null) {
          _maxInboundCtrl.text = '${policy.maxInboundPerHour ?? 20}';
        } else {
          _maxInboundCtrl.clear();
        }
      }
      final applySelection = selEpochAtChoose == _selectionEpoch &&
          (chosenId == null || !canReadDm || msgGen == _messagesGen);
      setState(() {
        _dms = dms;
        if (applySelection) {
          _selectedDmId = chosenId;
          _messages = messages;
        }
        _policy = policy;
        _requests = requests
            .where((r) => r.status == PeerRequestStatus.pending)
            .toList(growable: false);
        _loading = false;
      });
    } catch (e) {
      if (!mounted || gen != _loadGen || widget.botId != botId) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
    }
  }

  Future<void> _selectDm(String dmId) async {
    final botId = widget.botId;
    final selEpoch = ++_selectionEpoch;
    final msgGen = ++_messagesGen;
    setState(() {
      if (_selectedDmId != dmId) {
        _messages = const <DirectMessageEntry>[];
      }
      _selectedDmId = dmId;
      _error = null;
    });
    try {
      final msgs =
          await ref.read(dmsRepositoryProvider).listDirectMessageMessages(dmId);
      if (!mounted ||
          widget.botId != botId ||
          selEpoch != _selectionEpoch ||
          msgGen != _messagesGen) {
        return;
      }
      setState(() {
        _selectedDmId = dmId;
        _messages = msgs;
      });
    } catch (e) {
      if (!mounted ||
          widget.botId != botId ||
          selEpoch != _selectionEpoch ||
          msgGen != _messagesGen) {
        return;
      }
      setState(() => _error = e.toString());
    }
  }

  Future<void> _openNewDm(String botAddress) async {
    final botId = widget.botId;
    final target = _toAddressCtrl.text.trim();
    final text = _newDmTextCtrl.text.trim();
    if (botAddress.isEmpty || target.isEmpty || text.isEmpty) return;
    if (!isValidAgentAddress(target)) {
      setState(() => _error = 'Enter a valid target @address.');
      return;
    }
    try {
      final resp = await ref.read(dmsRepositoryProvider).openDirectMessage(
            DirectMessageOpenRequest(
              fromAddress: botAddress,
              toAddress: target,
              intent: DirectMessageIntent.question,
              text: text,
            ),
          );
      if (!mounted || widget.botId != botId) return;
      _toAddressCtrl.clear();
      _newDmTextCtrl.clear();
      ++_selectionEpoch;
      ++_messagesGen;
      setState(() {
        _showNewDm = false;
        if (_selectedDmId != resp.dm.id) {
          _messages = const <DirectMessageEntry>[];
        }
        _selectedDmId = resp.dm.id;
        _error = null;
        _deliveryBanner = peerDeliveryStatusLabel(resp.delivery);
      });
      await _load(background: true);
    } catch (e) {
      if (!mounted || widget.botId != botId) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _sendReply() async {
    final botId = widget.botId;
    final dmId = _selectedDmId;
    final text = _replyCtrl.text.trim();
    if (dmId == null || text.isEmpty) return;
    try {
      final resp = await ref.read(dmsRepositoryProvider).sendDirectMessage(
            dmId,
            DirectMessageSendRequest(
              intent: DirectMessageIntent.result,
              text: text,
            ),
          );
      if (!mounted || widget.botId != botId) return;
      _replyCtrl.clear();
      setState(() {
        _error = null;
        _deliveryBanner = peerDeliveryStatusLabel(resp.delivery);
      });
      await _load(background: true);
    } catch (e) {
      if (!mounted || widget.botId != botId) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _closeDm() async {
    final botId = widget.botId;
    final dmId = _selectedDmId;
    if (dmId == null) return;
    try {
      await ref.read(dmsRepositoryProvider).closeDirectMessage(dmId);
      if (!mounted || widget.botId != botId) return;
      setState(() {
        _error = null;
        _deliveryBanner = 'Closed direct message.';
      });
      await _load(background: true);
    } catch (e) {
      if (!mounted || widget.botId != botId) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _updatePolicy(PeerInboundMode mode) async {
    final botId = widget.botId;
    final parsedCap = int.tryParse(_maxInboundCtrl.text.trim());
    try {
      final updated = await ref.read(dmsRepositoryProvider).putBotPeerPolicy(
            botId,
            BotPeerPolicyPutRequest(
              inboundMode: mode,
              maxInboundPerHour: parsedCap ?? _policy?.maxInboundPerHour,
              expectedVersion: _policy?.version,
            ),
          );
      if (!mounted || widget.botId != botId) return;
      _maxInboundDirty = false;
      _maxInboundCtrl.text = '${updated.maxInboundPerHour ?? 20}';
      setState(() {
        _policy = updated;
        _error = null;
        _deliveryBanner =
            'Peer inbound mode: ${peerInboundModeLabel(updated.inboundMode)}';
      });
    } catch (e) {
      if (!mounted || widget.botId != botId) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _decideRequest(
    PeerRequest req,
    PeerRequestDecision decision,
  ) async {
    final botId = widget.botId;
    try {
      final decided = await ref
          .read(dmsRepositoryProvider)
          .decidePeerRequest(req.id, decision);
      if (!mounted || widget.botId != botId) return;
      final nextDmId = decided.dmId;
      if (nextDmId != null) {
        ++_selectionEpoch;
        ++_messagesGen;
      }
      setState(() {
        if (nextDmId != null) {
          if (_selectedDmId != nextDmId) {
            _messages = const <DirectMessageEntry>[];
          }
          _selectedDmId = nextDmId;
        }
        _error = null;
        _deliveryBanner = 'Peer request decided: ${decision.value}';
      });
      await _load(background: true);
    } catch (e) {
      if (!mounted || widget.botId != botId) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _revokeGrant(PeerGrant grant) async {
    final botId = widget.botId;
    try {
      await ref
          .read(dmsRepositoryProvider)
          .revokePeerGrant(botId, grant.id);
      if (!mounted || widget.botId != botId) return;
      setState(() {
        _error = null;
        _deliveryBanner = 'Revoked grant for ${grant.peerAddress}.';
      });
      await _load(background: true);
    } catch (e) {
      if (!mounted || widget.botId != botId) return;
      setState(() => _error = e.toString());
    }
  }

  @override
  Widget build(BuildContext context) {
    ref.listen<AsyncValue<CollabPushEvent>>(collabPushRefreshProvider, (_, next) {
      if (next.hasValue && mounted) {
        _load(background: true);
      }
    });

    final online = ref.watch(collabOnlineProvider);
    final permsAsync = ref.watch(shellPermissionsProvider);
    if (permsAsync.isLoading) {
      return const KeyedSubtree(
        key: Key('screen-agent-dms'),
        child: HugoScreenStateView(
          status: HugoScreenStatus.loading,
          title: 'Agent DMs & Peer Policy',
          animateSkeleton: false,
          readyChild: SizedBox.shrink(),
        ),
      );
    }
    final perms = permsAsync.maybeWhen(
      data: (p) => p,
      orElse: ShellPermissions.empty,
    );
    final canRead = perms.can('dm', 'read') || perms.can('bot', 'read');
    final canWriteDm = perms.can('dm', 'write');
    final canManagePeer = perms.can('bot', 'admin') || perms.can('bot', 'write');
    final canAnswerPeer = perms.can('approval', 'answer');

    if (!canRead) {
      return const KeyedSubtree(
        key: Key('screen-agent-dms'),
        child: HugoScreenStateView(
          status: HugoScreenStatus.error,
          errorMessage: 'You do not have permission to view Agent DMs.',
          readyChild: SizedBox.shrink(),
        ),
      );
    }

    final bot = perms.can('bot', 'read')
        ? ref.watch(botSnapshotProvider(widget.botId)).asData?.value.data
        : null;
    final botAddress = (bot?.address != null && bot!.address!.isNotEmpty)
        ? bot.address!
        : (bot?.handle != null && bot!.handle!.isNotEmpty)
            ? '@${bot.handle}'
            : '';
    final botLabel = botAddress.isNotEmpty
        ? botAddress
        : (bot?.name != null && bot!.name!.isNotEmpty ? bot.name! : 'Bot');

    final HugoScreenStatus status;
    if (!online) {
      status = HugoScreenStatus.offline;
    } else if (_loading) {
      status = HugoScreenStatus.loading;
    } else if (_error != null && _policy == null && _dms.isEmpty) {
      status = HugoScreenStatus.error;
    } else if (_dms.isEmpty && _policy == null && _requests.isEmpty) {
      status = HugoScreenStatus.empty;
    } else {
      status = HugoScreenStatus.ready;
    }

    final policy = _policy;

    return KeyedSubtree(
      key: const Key('screen-agent-dms'),
      child: HugoScreenStateView(
        status: status,
        title: 'Agent DMs & Peer Policy',
        emptyMessage: 'No direct messages or peer requests yet.',
        errorMessage: _error ?? 'Unable to load Agent DMs.',
        onRetry: _load,
        animateSkeleton: false,
        readyChild: SingleChildScrollView(
          padding: const EdgeInsets.all(16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: <Widget>[
              Wrap(
                spacing: 8,
                runSpacing: 8,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: <Widget>[
                  Text(
                    'Agent DMs · $botLabel',
                    style: Theme.of(context).textTheme.headlineSmall,
                  ),
                  if (policy != null)
                    HugoStatusPill(
                      key: const Key('peer-mode-pill'),
                      kind: HugoStatusKind.info,
                      label: peerInboundModeLabel(policy.inboundMode),
                    ),
                  if (canWriteDm)
                    HugoButton(
                      key: const Key('dm-new'),
                      label: 'New DM',
                      size: HugoButtonSize.sm,
                      onPressed: botAddress.isNotEmpty
                          ? () => setState(() => _showNewDm = !_showNewDm)
                          : null,
                    ),
                ],
              ),
              if (_deliveryBanner != null) ...<Widget>[
                const SizedBox(height: 8),
                HugoStatusPill(
                  key: const Key('dm-delivery-status'),
                  kind: HugoStatusKind.info,
                  label: _deliveryBanner!,
                ),
              ],
              if (_error != null) ...<Widget>[
                const SizedBox(height: 8),
                HugoStatusPill(kind: HugoStatusKind.error, label: _error!),
              ],
              if (canWriteDm && _showNewDm) ...<Widget>[
                const SizedBox(height: 12),
                HugoTextField(
                  key: const Key('dm-to-address'),
                  controller: _toAddressCtrl,
                  label: 'To address',
                  hintText: '@scout',
                ),
                const SizedBox(height: 8),
                HugoTextField(
                  key: const Key('dm-new-text'),
                  controller: _newDmTextCtrl,
                  label: 'Message',
                  maxLines: 2,
                ),
                const SizedBox(height: 8),
                HugoButton(
                  key: const Key('dm-new-submit'),
                  label: 'Send DM',
                  size: HugoButtonSize.sm,
                  onPressed: botAddress.isNotEmpty
                      ? () => _openNewDm(botAddress)
                      : null,
                ),
              ],
              const SizedBox(height: 16),
              Text(
                'Pending Peer Requests (${_requests.length})',
                style: Theme.of(context).textTheme.titleMedium,
              ),
              const SizedBox(height: 8),
              if (_requests.isEmpty)
                HugoStatusPill(
                  kind: HugoStatusKind.idle,
                  label: 'No pending peer requests',
                )
              else
                for (final req in _requests)
                  Padding(
                    key: ValueKey<String>('pr-${req.id}'),
                    padding: const EdgeInsets.only(bottom: 10),
                    child: Column(
                      key: const Key('peer-request-card'),
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: <Widget>[
                        Wrap(
                          spacing: 8,
                          children: <Widget>[
                            Text(
                              '${req.fromAddress} wants to message ${req.toAddress ?? botLabel}',
                              style: Theme.of(context).textTheme.labelLarge,
                            ),
                            HugoStatusPill(
                              kind: HugoStatusKind.warn,
                              label: 'Untrusted preview',
                            ),
                          ],
                        ),
                        if (req.preview != null) ...<Widget>[
                          const SizedBox(height: 4),
                          Text(req.preview!),
                        ],
                        if (canAnswerPeer) ...<Widget>[
                          const SizedBox(height: 6),
                          Wrap(
                            spacing: 6,
                            runSpacing: 6,
                            children: <Widget>[
                              HugoButton(
                                key: const Key('peer-request-allow-once'),
                                label: 'Allow once',
                                size: HugoButtonSize.sm,
                                onPressed: () => _decideRequest(
                                  req,
                                  PeerRequestDecision.allowOnce,
                                ),
                              ),
                              HugoButton(
                                key: const Key('peer-request-always'),
                                label: 'Always allow',
                                variant: HugoButtonVariant.secondary,
                                size: HugoButtonSize.sm,
                                onPressed: () => _decideRequest(
                                  req,
                                  PeerRequestDecision.alwaysAllow,
                                ),
                              ),
                              HugoButton(
                                key: const Key('peer-request-deny'),
                                label: 'Deny',
                                variant: HugoButtonVariant.secondary,
                                size: HugoButtonSize.sm,
                                onPressed: () => _decideRequest(
                                  req,
                                  PeerRequestDecision.deny,
                                ),
                              ),
                              HugoButton(
                                key: const Key('peer-request-block'),
                                label: 'Block',
                                variant: HugoButtonVariant.danger,
                                size: HugoButtonSize.sm,
                                onPressed: () => _decideRequest(
                                  req,
                                  PeerRequestDecision.block,
                                ),
                              ),
                            ],
                          ),
                        ],
                      ],
                    ),
                  ),
              const SizedBox(height: 16),
              Text(
                'Inbound Peer Policy',
                style: Theme.of(context).textTheme.titleMedium,
              ),
              const SizedBox(height: 8),
              if (policy != null) ...<Widget>[
                if (canManagePeer) ...<Widget>[
                  Wrap(
                    key: const Key('peer-mode-select'),
                    spacing: 6,
                    runSpacing: 6,
                    children: <Widget>[
                      for (final mode in PeerInboundMode.values)
                        HugoChip(
                          label: peerInboundModeLabel(mode),
                          selected: policy.inboundMode == mode,
                          onTap: () => _updatePolicy(mode),
                        ),
                    ],
                  ),
                  const SizedBox(height: 8),
                  Row(
                    children: <Widget>[
                      Expanded(
                        child: HugoTextField(
                          key: const Key('peer-max-inbound'),
                          controller: _maxInboundCtrl,
                          label: 'Max inbound per hour',
                          onChanged: (_) => _maxInboundDirty = true,
                        ),
                      ),
                      const SizedBox(width: 8),
                      HugoButton(
                        label: 'Save cap',
                        variant: HugoButtonVariant.secondary,
                        size: HugoButtonSize.sm,
                        onPressed: () => _updatePolicy(policy.inboundMode),
                      ),
                    ],
                  ),
                ],
                if (policy.grants != null && policy.grants!.isNotEmpty) ...<Widget>[
                  const SizedBox(height: 10),
                  for (final grant in policy.grants!)
                    Padding(
                      key: ValueKey<String>('grant-${grant.id}'),
                      padding: const EdgeInsets.only(bottom: 6),
                      child: Wrap(
                        spacing: 8,
                        crossAxisAlignment: WrapCrossAlignment.center,
                        children: <Widget>[
                          Text(grant.peerAddress),
                          HugoStatusPill(
                            kind: grant.status == PeerGrantStatus.approved
                                ? HugoStatusKind.ok
                                : HugoStatusKind.error,
                            label: grant.status.value,
                          ),
                          if (canManagePeer)
                            HugoButton(
                              key: const Key('peer-grant-revoke'),
                              label: 'Revoke',
                              variant: HugoButtonVariant.danger,
                              size: HugoButtonSize.sm,
                              onPressed: () => _revokeGrant(grant),
                            ),
                        ],
                      ),
                    ),
                ],
              ],
              const SizedBox(height: 16),
              Text(
                'Direct Messages (${_dms.length})',
                style: Theme.of(context).textTheme.titleMedium,
              ),
              const SizedBox(height: 8),
              if (_dms.isEmpty)
                HugoStatusPill(
                  kind: HugoStatusKind.idle,
                  label: 'No direct messages yet',
                )
              else ...<Widget>[
                for (final dm in _dms)
                  Padding(
                    key: ValueKey<String>('dm-${dm.id}'),
                    padding: const EdgeInsets.only(bottom: 6),
                    child: HugoListRow(
                      key: const Key('dm-row'),
                      title: dm.initiator.botId == widget.botId
                          ? 'Messaged ${dm.recipient.address}'
                          : 'Message from ${dm.initiator.address}',
                      subtitle:
                          '${dm.status.value}${dm.hop != null ? ' · hops: ${dm.hop}' : ''}',
                      selected: _selectedDmId == dm.id,
                      onTap: () => _selectDm(dm.id),
                    ),
                  ),
                const SizedBox(height: 10),
                for (final msg in _messages)
                  Padding(
                    key: ValueKey<String>('msg-${msg.id}'),
                    padding: const EdgeInsets.only(bottom: 6),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: <Widget>[
                        Wrap(
                          spacing: 6,
                          children: <Widget>[
                            Text(
                              msg.fromAddress,
                              style: Theme.of(context).textTheme.labelMedium,
                            ),
                            HugoStatusPill(
                              kind: HugoStatusKind.ok,
                              label: peerDeliveryStatusLabel(msg.delivery),
                            ),
                            if (msg.tainted ?? false)
                              HugoStatusPill(
                                kind: HugoStatusKind.warn,
                                label: 'Untrusted',
                              ),
                          ],
                        ),
                        Text(msg.text ?? ''),
                      ],
                    ),
                  ),
                if (canWriteDm && _selectedDmId != null) ...<Widget>[
                  const SizedBox(height: 8),
                  HugoTextField(
                    key: const Key('dm-reply-input'),
                    controller: _replyCtrl,
                    label: 'Reply as owner',
                  ),
                  const SizedBox(height: 8),
                  Wrap(
                    spacing: 8,
                    children: <Widget>[
                      HugoButton(
                        key: const Key('dm-send'),
                        label: 'Send',
                        size: HugoButtonSize.sm,
                        onPressed: _sendReply,
                      ),
                      HugoButton(
                        key: const Key('dm-close'),
                        label: 'Close DM',
                        variant: HugoButtonVariant.danger,
                        size: HugoButtonSize.sm,
                        onPressed: _closeDm,
                      ),
                    ],
                  ),
                ],
              ],
            ],
          ),
        ),
      ),
    );
  }
}
