import 'dart:async';

import 'package:flutter/gestures.dart';
import 'package:flutter/services.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

/// Stream lifecycle states for [HugoLiveScreen].
enum HugoLiveStreamState { connecting, live, paused, disconnected }

/// Single decoded frame emitted by a companion browser/desktop stream.
@immutable
class HugoLiveFrame {
  const HugoLiveFrame({
    required this.sequence,
    this.width = 1280,
    this.height = 720,
    this.imageBytes,
    this.imageProvider,
    this.caption,
  });

  final int sequence;
  final double width;
  final double height;
  final Uint8List? imageBytes;
  final ImageProvider? imageProvider;
  final String? caption;
}

/// Typed input events captured during live-screen takeover and translated into
/// remote frame coordinates.
sealed class HugoScreenInputEvent {
  const HugoScreenInputEvent();
}

final class HugoPointerDownEvent extends HugoScreenInputEvent {
  const HugoPointerDownEvent({
    required this.x,
    required this.y,
    this.buttons = kPrimaryButton,
  });

  final double x;
  final double y;
  final int buttons;
}

final class HugoPointerMoveEvent extends HugoScreenInputEvent {
  const HugoPointerMoveEvent({required this.x, required this.y});

  final double x;
  final double y;
}

final class HugoPointerUpEvent extends HugoScreenInputEvent {
  const HugoPointerUpEvent({required this.x, required this.y});

  final double x;
  final double y;
}

final class HugoScrollInputEvent extends HugoScreenInputEvent {
  const HugoScrollInputEvent({
    required this.x,
    required this.y,
    required this.deltaX,
    required this.deltaY,
  });

  final double x;
  final double y;
  final double deltaX;
  final double deltaY;
}

final class HugoKeyInputEvent extends HugoScreenInputEvent {
  const HugoKeyInputEvent({
    required this.keyLabel,
    required this.isDown,
    this.ctrl = false,
    this.meta = false,
    this.shift = false,
    this.alt = false,
  });

  final String keyLabel;
  final bool isDown;
  final bool ctrl;
  final bool meta;
  final bool shift;
  final bool alt;
}

/// Live companion frame stream widget with pinch zoom ([InteractiveViewer]),
/// fenced pointer/keyboard input capture during takeover, and SCREENS.md S07
/// keys (`screen-takeover`, `screen-handback`, `browser-restart`).
class HugoLiveScreen extends StatefulWidget {
  const HugoLiveScreen({
    super.key,
    required this.computerName,
    this.streamState = HugoLiveStreamState.live,
    this.takenOver = false,
    this.frameStream,
    this.initialFrame,
    this.onInput,
    this.onTakeOver,
    this.onHandBack,
    this.onRestartBrowser,
    this.canControl = true,
    this.minScale = 1.0,
    this.maxScale = 4.0,
    this.transformationController,
  });

  final String computerName;
  final HugoLiveStreamState streamState;
  final bool takenOver;
  final Stream<HugoLiveFrame>? frameStream;
  final HugoLiveFrame? initialFrame;
  final ValueChanged<HugoScreenInputEvent>? onInput;
  final FutureOr<void> Function()? onTakeOver;
  final FutureOr<void> Function()? onHandBack;
  final FutureOr<void> Function()? onRestartBrowser;
  final bool canControl;
  final double minScale;
  final double maxScale;
  final TransformationController? transformationController;

  @override
  State<HugoLiveScreen> createState() => _HugoLiveScreenState();
}

class _HugoLiveScreenState extends State<HugoLiveScreen> {
  late final TransformationController _transformController;
  late final bool _ownsController;
  final FocusNode _inputFocusNode = FocusNode();
  StreamSubscription<HugoLiveFrame>? _subscription;
  HugoLiveFrame? _currentFrame;
  double _scale = 1.0;

  @override
  void initState() {
    super.initState();
    _currentFrame = widget.initialFrame;
    _ownsController = widget.transformationController == null;
    _transformController =
        widget.transformationController ?? TransformationController();
    _transformController.addListener(_onTransformChanged);
    _subscribe(widget.frameStream);
  }

  @override
  void didUpdateWidget(HugoLiveScreen oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.frameStream != widget.frameStream) {
      _subscription?.cancel();
      _subscribe(widget.frameStream);
    }
    if (widget.initialFrame != oldWidget.initialFrame &&
        widget.frameStream == null) {
      _currentFrame = widget.initialFrame;
    }
  }

  void _subscribe(Stream<HugoLiveFrame>? stream) {
    if (stream == null) return;
    _subscription = stream.listen((HugoLiveFrame frame) {
      if (!mounted) return;
      setState(() {
        _currentFrame = frame;
      });
    });
  }

  void _onTransformChanged() {
    final nextScale = _transformController.value.getMaxScaleOnAxis();
    if ((nextScale - _scale).abs() > 0.005) {
      setState(() {
        _scale = nextScale;
      });
    }
  }

  void _resetZoom() {
    _transformController.value = Matrix4.identity();
    setState(() {
      _scale = 1.0;
    });
  }

  @override
  void dispose() {
    _subscription?.cancel();
    _transformController.removeListener(_onTransformChanged);
    if (_ownsController) {
      _transformController.dispose();
    }
    _inputFocusNode.dispose();
    super.dispose();
  }

  (HugoStatusKind, String) _statusBadge() {
    switch (widget.streamState) {
      case HugoLiveStreamState.connecting:
        return (HugoStatusKind.info, 'Connecting');
      case HugoLiveStreamState.paused:
        return (HugoStatusKind.idle, 'Paused');
      case HugoLiveStreamState.disconnected:
        return (HugoStatusKind.error, 'Disconnected');
      case HugoLiveStreamState.live:
        return widget.takenOver
            ? (HugoStatusKind.warn, 'You are in control')
            : (HugoStatusKind.ok, 'Bot driving');
    }
  }

  Offset _toFrameCoords(Offset localPosition, Size viewportSize) {
    final frameW = _currentFrame?.width ?? 1280.0;
    final frameH = _currentFrame?.height ?? 720.0;
    final sx = viewportSize.width > 0 ? frameW / viewportSize.width : 1.0;
    final sy = viewportSize.height > 0 ? frameH / viewportSize.height : 1.0;
    return Offset(
      (localPosition.dx * sx).clamp(0.0, frameW),
      (localPosition.dy * sy).clamp(0.0, frameH),
    );
  }

  KeyEventResult _handleKeyEvent(FocusNode node, KeyEvent event) {
    if (!widget.takenOver || widget.onInput == null) {
      return KeyEventResult.ignored;
    }
    final isDown = event is KeyDownEvent || event is KeyRepeatEvent;
    final isUp = event is KeyUpEvent;
    if (!isDown && !isUp) {
      return KeyEventResult.ignored;
    }
    final keyboard = HardwareKeyboard.instance;
    widget.onInput!(
      HugoKeyInputEvent(
        keyLabel: event.logicalKey.keyLabel,
        isDown: isDown,
        ctrl: keyboard.isControlPressed,
        meta: keyboard.isMetaPressed,
        shift: keyboard.isShiftPressed,
        alt: keyboard.isAltPressed,
      ),
    );
    return KeyEventResult.handled;
  }

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;
    final (statusKind, statusLabel) = _statusBadge();
    final frame = _currentFrame;
    final aspectRatio =
        (frame != null && frame.height > 0) ? frame.width / frame.height : 16 / 9;

    return DecoratedBox(
      key: const Key('live-screen'),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(
          color: widget.takenOver ? tokens.statusWarn : tokens.fillBorderStrong,
          width: hugo.isHighContrast || widget.takenOver ? 2.0 : 1.0,
        ),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
            child: Wrap(
              spacing: 8,
              runSpacing: 8,
              alignment: WrapAlignment.spaceBetween,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                Wrap(
                  spacing: 8,
                  runSpacing: 6,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: <Widget>[
                    Text(
                      widget.computerName,
                      style: TextStyle(
                        fontSize: tokens.typeBodySize,
                        fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                        color: tokens.inkPrimary,
                      ),
                    ),
                    HugoStatusPill(kind: statusKind, label: statusLabel),
                    HugoChip(
                      key: const Key('live-screen-zoom-reset'),
                      label: '${(_scale * 100).round()}%',
                      onTap: _resetZoom,
                    ),
                  ],
                ),
                Wrap(
                  spacing: 8,
                  runSpacing: 6,
                  children: <Widget>[
                    if (!widget.takenOver && widget.onTakeOver != null)
                      HugoButton(
                        key: const Key('screen-takeover'),
                        label: 'Take over',
                        size: HugoButtonSize.sm,
                        variant: HugoButtonVariant.primary,
                        onPressed: widget.canControl &&
                                widget.streamState == HugoLiveStreamState.live
                            ? () {
                                widget.onTakeOver!();
                              }
                            : null,
                      ),
                    if (widget.takenOver && widget.onHandBack != null)
                      HugoButton(
                        key: const Key('screen-handback'),
                        label: 'Hand back',
                        size: HugoButtonSize.sm,
                        variant: HugoButtonVariant.secondary,
                        onPressed: widget.canControl
                            ? () {
                                widget.onHandBack!();
                              }
                            : null,
                      ),
                    if (widget.onRestartBrowser != null)
                      HugoButton(
                        key: const Key('browser-restart'),
                        label: 'Restart browser',
                        size: HugoButtonSize.sm,
                        variant: HugoButtonVariant.ghost,
                        onPressed: widget.canControl
                            ? () {
                                widget.onRestartBrowser!();
                              }
                            : null,
                      ),
                  ],
                ),
              ],
            ),
          ),
          Divider(height: 1, color: tokens.fillBorder),
          ClipRRect(
            borderRadius: BorderRadius.vertical(
              bottom: Radius.circular(tokens.radiusLg),
            ),
            child: AspectRatio(
              aspectRatio: aspectRatio,
              child: ColoredBox(
                color: tokens.surfaceCanvas,
                child: InteractiveViewer(
                  key: const Key('live-screen-viewport'),
                  transformationController: _transformController,
                  minScale: widget.minScale,
                  maxScale: widget.maxScale,
                  scaleEnabled: true,
                  panEnabled: !widget.takenOver || _scale > 1.01,
                  child: LayoutBuilder(
                    builder: (BuildContext ctx, BoxConstraints constraints) {
                      final viewportSize = Size(
                        constraints.maxWidth,
                        constraints.maxHeight,
                      );
                      return Focus(
                        focusNode: _inputFocusNode,
                        onKeyEvent: _handleKeyEvent,
                        child: Listener(
                          key: const Key('live-screen-input-layer'),
                          behavior: HitTestBehavior.opaque,
                          onPointerDown: (PointerDownEvent event) {
                            if (!widget.takenOver || widget.onInput == null) {
                              return;
                            }
                            _inputFocusNode.requestFocus();
                            final pos = _toFrameCoords(
                              event.localPosition,
                              viewportSize,
                            );
                            widget.onInput!(
                              HugoPointerDownEvent(
                                x: pos.dx,
                                y: pos.dy,
                                buttons: event.buttons,
                              ),
                            );
                          },
                          onPointerMove: (PointerMoveEvent event) {
                            if (!widget.takenOver || widget.onInput == null) {
                              return;
                            }
                            final pos = _toFrameCoords(
                              event.localPosition,
                              viewportSize,
                            );
                            widget.onInput!(
                              HugoPointerMoveEvent(x: pos.dx, y: pos.dy),
                            );
                          },
                          onPointerUp: (PointerUpEvent event) {
                            if (!widget.takenOver || widget.onInput == null) {
                              return;
                            }
                            final pos = _toFrameCoords(
                              event.localPosition,
                              viewportSize,
                            );
                            widget.onInput!(
                              HugoPointerUpEvent(x: pos.dx, y: pos.dy),
                            );
                          },
                          onPointerSignal: (PointerSignalEvent signal) {
                            if (!widget.takenOver ||
                                widget.onInput == null ||
                                signal is! PointerScrollEvent) {
                              return;
                            }
                            final pos = _toFrameCoords(
                              signal.localPosition,
                              viewportSize,
                            );
                            widget.onInput!(
                              HugoScrollInputEvent(
                                x: pos.dx,
                                y: pos.dy,
                                deltaX: signal.scrollDelta.dx,
                                deltaY: signal.scrollDelta.dy,
                              ),
                            );
                          },
                          child: _FrameSurface(frame: frame),
                        ),
                      );
                    },
                  ),
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _FrameSurface extends StatelessWidget {
  const _FrameSurface({required this.frame});

  final HugoLiveFrame? frame;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final current = frame;
    if (current == null) {
      return Center(
        key: const Key('live-screen-placeholder'),
        child: Text(
          'Waiting for video frames...',
          style: TextStyle(
            fontSize: tokens.typeBodySize,
            color: tokens.inkMuted,
          ),
        ),
      );
    }

    if (current.imageProvider != null) {
      return Image(
        key: Key('live-screen-frame-${current.sequence}'),
        image: current.imageProvider!,
        fit: BoxFit.contain,
        gaplessPlayback: true,
      );
    }
    if (current.imageBytes != null) {
      return Image.memory(
        current.imageBytes!,
        key: Key('live-screen-frame-${current.sequence}'),
        fit: BoxFit.contain,
        gaplessPlayback: true,
      );
    }

    return Center(
      key: Key('live-screen-frame-${current.sequence}'),
      child: Text(
        current.caption ?? 'Frame #${current.sequence}',
        style: TextStyle(
          fontSize: tokens.typeBodySize,
          color: tokens.inkSecondary,
        ),
      ),
    );
  }
}
