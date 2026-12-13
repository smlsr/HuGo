import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

/// Platform-normalized global hotkey chord used to summon HUGO Quick Chat.
@immutable
class HugoHotkeyChord {
  const HugoHotkeyChord({
    required this.key,
    this.meta = false,
    this.control = false,
    this.shift = false,
    this.alt = false,
  });

  static const HugoHotkeyChord defaultMacOS = HugoHotkeyChord(
    key: 'H',
    meta: true,
    shift: true,
  );

  static const HugoHotkeyChord defaultWindowsLinux = HugoHotkeyChord(
    key: 'H',
    control: true,
    shift: true,
  );

  final String key;
  final bool meta;
  final bool control;
  final bool shift;
  final bool alt;

  String get displayLabel {
    final parts = <String>[
      if (meta) 'Cmd',
      if (control) 'Ctrl',
      if (alt) 'Alt',
      if (shift) 'Shift',
      key.toUpperCase(),
    ];
    return parts.join('+');
  }

  Map<String, Object?> toJson() => <String, Object?>{
    'key': key.toUpperCase(),
    'meta': meta,
    'control': control,
    'shift': shift,
    'alt': alt,
  };

  @override
  bool operator ==(Object other) {
    return identical(this, other) ||
        (other is HugoHotkeyChord &&
            other.key.toUpperCase() == key.toUpperCase() &&
            other.meta == meta &&
            other.control == control &&
            other.shift == shift &&
            other.alt == alt);
  }

  @override
  int get hashCode => Object.hash(key.toUpperCase(), meta, control, shift, alt);
}

/// Platform adapter that registers/unregisters OS-level global shortcuts.
abstract interface class HugoHotkeyAdapter {
  Future<void> registerHotkey(String id, HugoHotkeyChord chord);
  Future<void> unregisterHotkey(String id);
  Future<void> summonAndFocusWindow();
}

/// MethodChannel desktop global hotkey bridge.
class MethodChannelHugoHotkeyAdapter implements HugoHotkeyAdapter {
  MethodChannelHugoHotkeyAdapter({MethodChannel? channel})
      : _channel = channel ?? const MethodChannel('ai.hugo.app/desktop_hotkey');

  final MethodChannel _channel;

  @override
  Future<void> registerHotkey(String id, HugoHotkeyChord chord) async {
    await _channel.invokeMethod<void>('registerHotkey', <String, Object?>{
      'id': id,
      'chord': chord.toJson(),
    });
  }

  @override
  Future<void> unregisterHotkey(String id) async {
    await _channel.invokeMethod<void>('unregisterHotkey', <String, Object?>{
      'id': id,
    });
  }

  @override
  Future<void> summonAndFocusWindow() async {
    await _channel.invokeMethod<void>('summonAndFocusWindow');
  }
}

/// Deterministic in-memory global hotkey adapter for tests.
class FakeHugoHotkeyAdapter implements HugoHotkeyAdapter {
  final Map<String, HugoHotkeyChord> registered = <String, HugoHotkeyChord>{};
  int summonCount = 0;
  bool failNextRegister = false;

  @override
  Future<void> registerHotkey(String id, HugoHotkeyChord chord) async {
    if (failNextRegister) {
      failNextRegister = false;
      throw StateError('Simulated hotkey registration failure');
    }
    registered[id] = chord;
  }

  @override
  Future<void> unregisterHotkey(String id) async {
    registered.remove(id);
  }

  @override
  Future<void> summonAndFocusWindow() async {
    summonCount += 1;
  }
}

/// Manages the desktop global summon shortcut (`Cmd+Shift+H` / `Ctrl+Shift+H`).
class HugoGlobalHotkeyController {
  HugoGlobalHotkeyController({
    required this.adapter,
    required this.onSummonComposer,
    HugoHotkeyChord? initialChord,
  }) : _defaultChord = initialChord ?? HugoHotkeyChord.defaultMacOS;

  static const String summonShortcutId = 'hugo.summon';

  final HugoHotkeyAdapter adapter;
  final VoidCallback onSummonComposer;
  final HugoHotkeyChord _defaultChord;

  HugoHotkeyChord? _activeChord;
  bool _registered = false;

  HugoHotkeyChord? get activeChord => _activeChord;
  bool get isRegistered => _registered;

  Future<void> register([HugoHotkeyChord? chord]) async {
    final target = chord ?? _activeChord ?? _defaultChord;
    if (target.key.trim().isEmpty || (!target.meta && !target.control && !target.alt)) {
      throw ArgumentError('Global shortcut requires a modifier (Cmd/Ctrl/Alt) and key');
    }
    if (_registered) {
      await adapter.unregisterHotkey(summonShortcutId);
      _registered = false;
      _activeChord = null;
    }
    await adapter.registerHotkey(summonShortcutId, target);
    _activeChord = target;
    _registered = true;
  }

  Future<void> unregister() async {
    if (!_registered) return;
    await adapter.unregisterHotkey(summonShortcutId);
    _registered = false;
    _activeChord = null;
  }

  Future<void> handleTriggered(String id) async {
    if (id != summonShortcutId) return;
    await adapter.summonAndFocusWindow();
    onSummonComposer();
  }
}
