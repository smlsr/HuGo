import 'dart:io' show zlib;
import 'dart:math' as math;
import 'dart:typed_data';

import 'package:hugo_ui/hugo_ui.dart';

import 'attention_state.dart';
import 'attention_visuals.dart';

/// Target desktop tray surface for icon generation.
enum TrayPlatform {
  macos(22, 'macos_menubar'),
  windows(32, 'windows_tray'),
  linux(24, 'linux_appindicator');

  const TrayPlatform(this.defaultSize, this.slug);

  final int defaultSize;
  final String slug;
}

/// Canonical SVG paths from `assets/brand/hugo-mark.svg` (`CR-006`).
const String hugoMarkBodyPath =
    'M88.8,160.0C103.6,160.0 113.0,170.5 123.9,179.0C130.4,184.1 137.2,188.8 144.1,193.3C184.8,219.9 237.1,233.2 285.5,225.6C318.1,220.5 345.6,209.6 372.8,191.0L391.0,177.3C399.2,170.8 405.5,163.5 416.2,161.1C436.6,156.5 456.1,173.2 456.1,193.7C456.1,208.7 448.0,216.6 437.4,225.8L414.5,245.0C400.4,257.9 389.0,271.7 381.7,289.5C375.4,305.0 373.0,321.1 372.4,337.8C371.8,356.1 372.8,374.7 373.0,393.0C373.2,401.9 374.2,412.3 372.1,420.8C370.4,427.6 366.5,434.5 361.4,439.3C351.6,448.5 339.6,451.9 326.4,449.3C312.2,446.5 300.8,435.3 297.1,421.4C295.1,413.7 295.7,405.4 295.7,397.6C295.6,374.6 298.1,344.8 286.5,324.2C282.6,317.2 277.4,311.5 270.0,308.3C260.6,304.2 249.4,304.6 240.3,309.1C232.8,312.7 227.5,319.2 223.9,326.5C213.4,347.2 215.9,374.2 215.9,396.9C215.9,405.3 216.6,413.9 214.2,422.1C211.9,430.4 206.8,437.6 199.9,442.7C193.3,447.7 184.7,450.3 176.5,450.2C158.8,450.0 142.5,437.1 139.2,419.6C138.0,413.0 138.3,405.6 138.5,398.9L139.0,367.7C139.2,347.0 139.9,326.4 135.1,306.1C130.7,288.1 122.2,271.8 109.8,258.1C100.8,248.0 89.9,239.1 79.6,230.4C73.6,225.3 66.1,219.8 61.6,213.4C57.7,207.8 55.4,201.1 55.3,194.3C55.1,175.4 69.7,160.0 88.8,160.0Z';

const String hugoMarkRightLegPath =
    'M245.0,300.0 C290.0,295.0 370.0,275.0 440.0,218.0 L440.0,460.0 L245.0,460.0 Z';

const String hugoMarkRibbonPath =
    'M214.8,344.3 C220.3,323.6 224.8,306.8 237.5,289.1 C257.5,261.1 286.3,248.8 315.4,233.3 L354.4,209.9 L470.0,150.0 L476.0,224.0 L416.1,242.4 C396.2,256.9 377.4,270.8 354.4,280.0 C322.0,293.0 288.4,294.9 255.7,305.4 C236.0,308.0 222.0,325.0 214.8,344.3 Z';

String _escapeXml(String input) {
  return input
      .replaceAll('&', '&amp;')
      .replaceAll('<', '&lt;')
      .replaceAll('>', '&gt;')
      .replaceAll('"', '&quot;')
      .replaceAll("'", '&apos;');
}

/// Generates a deterministic, self-contained SVG tray icon wrapping the official
/// `hugo-mark` in the state's token-mapped rim (`D-052`).
String generateTrayIconSvg(
  AttentionSnapshot snapshot, {
  HugoThemeMode mode = HugoThemeMode.dark,
  TrayPlatform platform = TrayPlatform.macos,
  int? size,
  bool reducedMotion = false,
}) {
  final px = (size ?? platform.defaultSize).clamp(16, 512);
  final visuals = AttentionVisualSpec.resolve(snapshot.state, mode: mode);
  final rimHex = AttentionVisualSpec.toHexRgb(visuals.rimColor);
  final secondaryHex = AttentionVisualSpec.toHexRgb(visuals.secondaryRimColor);
  final badgeFgHex = AttentionVisualSpec.toHexRgb(visuals.badgeForegroundColor);
  final bgHex = mode == HugoThemeMode.light ? '#F8F9FB' : '#0A1628';
  final badge = snapshot.badgeText ?? formatAttentionBadge(snapshot.badgeCount);
  final ringStrokeWidth = visuals.doubleStaticRing && reducedMotion ? 22 : 28;

  final innerRing = visuals.doubleStaticRing && reducedMotion
      ? '<circle cx="256" cy="256" r="204" fill="none" stroke="$rimHex" stroke-width="14"/>'
      : '';

  final ringAnim = (!reducedMotion &&
          visuals.animationStyle == AttentionAnimationStyle.pulseFast)
      ? '<animate attributeName="stroke-opacity" values="1;0.45;1" dur="0.9s" repeatCount="indefinite"/>'
      : (!reducedMotion &&
              visuals.animationStyle == AttentionAnimationStyle.breathe)
          ? '<animate attributeName="stroke-opacity" values="1;0.55;1" dur="2s" repeatCount="indefinite"/>'
          : '';

  final sweepArc =
      (snapshot.state == AttentionState.working && !reducedMotion)
          ? '<circle cx="256" cy="256" r="232" fill="none" stroke="$secondaryHex" stroke-width="28" stroke-linecap="round" stroke-dasharray="360 1100"><animateTransform attributeName="transform" type="rotate" from="0 256 256" to="360 256 256" dur="1.4s" repeatCount="indefinite"/></circle>'
          : '';

  final markOpacity = visuals.desaturateMark ? '0.55' : '1';
  final headFill = visuals.desaturateMark ? rimHex : 'url(#ha-head)';
  final leftFill = visuals.desaturateMark ? rimHex : 'url(#ha-left)';
  final rightFill = visuals.desaturateMark ? rimHex : 'url(#ha-right)';
  final ribbonFill = visuals.desaturateMark ? rimHex : 'url(#ha-ribbon)';

  var badgeMarkup = '';
  if (badge != null) {
    final pillWidth = badge.length >= 3 ? 196 : (badge.length == 2 ? 160 : 128);
    final pillX = 500 - pillWidth;
    final textX = pillX + (pillWidth ~/ 2);
    badgeMarkup =
        '<rect x="$pillX" y="12" width="$pillWidth" height="128" rx="64" fill="$rimHex" stroke="$bgHex" stroke-width="14"/>'
        '<text x="$textX" y="98" text-anchor="middle" font-family="Inter,system-ui,sans-serif" font-size="78" font-weight="700" fill="$badgeFgHex">${_escapeXml(badge)}</text>';
  } else if (snapshot.state == AttentionState.urgent) {
    badgeMarkup =
        '<circle cx="430" cy="82" r="54" fill="$rimHex" stroke="$bgHex" stroke-width="14"/>'
        '<text x="430" y="106" text-anchor="middle" font-family="Inter,system-ui,sans-serif" font-size="76" font-weight="700" fill="$badgeFgHex">!</text>';
  } else if (snapshot.state == AttentionState.offline) {
    badgeMarkup =
        '<circle cx="430" cy="82" r="50" fill="$rimHex" stroke="$bgHex" stroke-width="14"/>'
        '<line x1="406" y1="58" x2="454" y2="106" stroke="$badgeFgHex" stroke-width="14" stroke-linecap="round"/>';
  }

  return '<svg xmlns="http://www.w3.org/2000/svg" width="$px" height="$px" viewBox="0 0 512 512" role="img" aria-label="${_escapeXml(snapshot.accessibleLabel)}">'
      '<defs>'
      '<clipPath id="ha-body-clip"><path d="$hugoMarkBodyPath"/></clipPath>'
      '<linearGradient id="ha-rim" x1="24" y1="24" x2="488" y2="488" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="$rimHex"/><stop offset="100%" stop-color="$secondaryHex"/></linearGradient>'
      '<linearGradient id="ha-head" x1="205" y1="70" x2="312" y2="188" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#00DFC4"/><stop offset="48%" stop-color="#09B8C8"/><stop offset="100%" stop-color="#2366EE"/></linearGradient>'
      '<linearGradient id="ha-left" x1="78" y1="185" x2="215" y2="442" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#00DFCE"/><stop offset="68%" stop-color="#178BC0"/><stop offset="100%" stop-color="#245BB6"/></linearGradient>'
      '<linearGradient id="ha-right" x1="318" y1="278" x2="344" y2="448" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#145E9B"/><stop offset="100%" stop-color="#2357F6"/></linearGradient>'
      '<linearGradient id="ha-ribbon" x1="448" y1="190" x2="225" y2="335" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#00C85E"/><stop offset="72%" stop-color="#0A9A9C"/><stop offset="100%" stop-color="#166DA3"/></linearGradient>'
      '</defs>'
      '<circle cx="256" cy="256" r="244" fill="$bgHex"/>'
      '<circle cx="256" cy="256" r="232" fill="none" stroke="url(#ha-rim)" stroke-width="$ringStrokeWidth">$ringAnim</circle>'
      '$innerRing'
      '$sweepArc'
      '<g transform="translate(82 82) scale(0.68)" opacity="$markOpacity">'
      '<circle cx="256.0" cy="128.1" r="66.4" fill="$headFill"/>'
      '<g clip-path="url(#ha-body-clip)">'
      '<path d="$hugoMarkBodyPath" fill="$leftFill"/>'
      '<path d="$hugoMarkRightLegPath" fill="$rightFill"/>'
      '<path d="$hugoMarkRibbonPath" fill="$ribbonFill"/>'
      '</g>'
      '</g>'
      '$badgeMarkup'
      '</svg>';
}

/// Generated tray icon asset pair (SVG + RGBA PNG bytes) for a state/platform.
final class TrayIconAsset {
  const TrayIconAsset({
    required this.state,
    required this.platform,
    required this.size,
    required this.svg,
    required this.pngBytes,
  });

  final AttentionState state;
  final TrayPlatform platform;
  final int size;
  final String svg;
  final Uint8List pngBytes;
}

/// Generates a deterministic, valid RGBA PNG tray icon in pure Dart (zero native
/// FFI dependencies) encoding the dark/light disc, token-mapped glowing/static rim,
/// centered `hugo-mark` figure silhouette, and status/alert badge indicator.
Uint8List generateTrayIconPng(
  AttentionSnapshot snapshot, {
  HugoThemeMode mode = HugoThemeMode.dark,
  TrayPlatform platform = TrayPlatform.macos,
  int? size,
  bool reducedMotion = false,
}) {
  final dim = (size ?? platform.defaultSize).clamp(16, 256);
  final visuals = AttentionVisualSpec.resolve(snapshot.state, mode: mode);

  final rimR = (visuals.rimColor.r * 255.0).round().clamp(0, 255);
  final rimG = (visuals.rimColor.g * 255.0).round().clamp(0, 255);
  final rimB = (visuals.rimColor.b * 255.0).round().clamp(0, 255);

  final secR = (visuals.secondaryRimColor.r * 255.0).round().clamp(0, 255);
  final secG = (visuals.secondaryRimColor.g * 255.0).round().clamp(0, 255);
  final secB = (visuals.secondaryRimColor.b * 255.0).round().clamp(0, 255);

  final bgR = mode == HugoThemeMode.light ? 248 : 10;
  final bgG = mode == HugoThemeMode.light ? 249 : 22;
  final bgB = mode == HugoThemeMode.light ? 251 : 40;

  // Brand cyan-emerald mark colour (muted slate when offline).
  final markR = visuals.desaturateMark ? rimR : 0;
  final markG = visuals.desaturateMark ? rimG : 223;
  final markB = visuals.desaturateMark ? rimB : 196;

  final showBadgeDot = snapshot.badgeCount > 0 ||
      snapshot.state == AttentionState.urgent ||
      snapshot.state == AttentionState.offline;

  // Raw scanlines: each row has 1 filter byte (0 = None) + dim * 4 RGBA bytes.
  final stride = 1 + dim * 4;
  final raw = Uint8List(dim * stride);
  final half = (dim - 1) / 2.0;
  final outerR = dim * 0.48;
  final ringInnerR = dim * 0.36;
  final doubleInnerOuterR = dim * 0.32;
  final doubleInnerInnerR = dim * 0.27;
  final badgeCx = dim * 0.80;
  final badgeCy = dim * 0.20;
  final badgeR = dim * 0.16;

  for (var y = 0; y < dim; y++) {
    final rowOffset = y * stride;
    raw[rowOffset] = 0; // Filter type 0 (None)
    final ny = (y - half) / half; // -1..1

    for (var x = 0; x < dim; x++) {
      final nx = (x - half) / half; // -1..1
      final dist = math.sqrt((x - half) * (x - half) + (y - half) * (y - half));
      var r = 0;
      var g = 0;
      var b = 0;
      var a = 0;

      if (dist <= outerR) {
        final t = ((nx + ny + 2.0) / 4.0).clamp(0.0, 1.0);
        final gradR = (rimR + (secR - rimR) * t).round().clamp(0, 255);
        final gradG = (rimG + (secG - rimG) * t).round().clamp(0, 255);
        final gradB = (rimB + (secB - rimB) * t).round().clamp(0, 255);

        if (dist >= ringInnerR) {
          r = gradR;
          g = gradG;
          b = gradB;
          a = 255;
        } else if (visuals.doubleStaticRing &&
            reducedMotion &&
            dist <= doubleInnerOuterR &&
            dist >= doubleInnerInnerR) {
          r = rimR;
          g = rimG;
          b = rimB;
          a = 255;
        } else {
          r = bgR;
          g = bgG;
          b = bgB;
          a = 255;

          // Centered simplified HuGo mark silhouette (head circle + raised arms + legs).
          final headDist = math.sqrt(nx * nx + (ny + 0.34) * (ny + 0.34));
          final inHead = headDist <= 0.17;
          final inTorso = ny >= -0.10 && ny <= 0.16 && nx.abs() <= 0.34;
          final inArms = ny >= -0.22 && ny <= -0.02 && nx.abs() <= 0.50 && nx.abs() >= 0.18;
          final inLegs = ny >= 0.12 &&
              ny <= 0.46 &&
              ((nx >= -0.28 && nx <= -0.08) || (nx >= 0.08 && nx <= 0.28));

          if (inHead || inTorso || inArms || inLegs) {
            r = markR;
            g = markG;
            b = markB;
            a = visuals.desaturateMark ? 180 : 255;
          }
        }
      }

      if (showBadgeDot) {
        final bd = math.sqrt(
          (x - badgeCx) * (x - badgeCx) + (y - badgeCy) * (y - badgeCy),
        );
        if (bd <= badgeR) {
          r = rimR;
          g = rimG;
          b = rimB;
          a = 255;
        }
      }

      final pxOffset = rowOffset + 1 + x * 4;
      raw[pxOffset] = r;
      raw[pxOffset + 1] = g;
      raw[pxOffset + 2] = b;
      raw[pxOffset + 3] = a;
    }
  }

  return _encodeRgbaPng(dim, dim, raw);
}

/// Generates SVG + PNG tray icon assets for all 5 [AttentionState] values.
Map<AttentionState, TrayIconAsset> generateAllTrayIconAssets({
  HugoThemeMode mode = HugoThemeMode.dark,
  TrayPlatform platform = TrayPlatform.macos,
  int? size,
  bool reducedMotion = false,
}) {
  final px = size ?? platform.defaultSize;
  final result = <AttentionState, TrayIconAsset>{};
  for (final state in AttentionState.values) {
    final snapshot = switch (state) {
      AttentionState.urgent =>
        computeAttentionState(const AttentionSignals(failedRuns: 1)),
      AttentionState.attentionNeeded =>
        computeAttentionState(const AttentionSignals(pendingApprovals: 1)),
      AttentionState.working =>
        computeAttentionState(const AttentionSignals(activeRuns: 1)),
      AttentionState.idle =>
        computeAttentionState(const AttentionSignals(online: true)),
      AttentionState.offline =>
        computeAttentionState(const AttentionSignals(online: false)),
    };
    result[state] = TrayIconAsset(
      state: state,
      platform: platform,
      size: px,
      svg: generateTrayIconSvg(
        snapshot,
        mode: mode,
        platform: platform,
        size: px,
        reducedMotion: reducedMotion,
      ),
      pngBytes: generateTrayIconPng(
        snapshot,
        mode: mode,
        platform: platform,
        size: px,
        reducedMotion: reducedMotion,
      ),
    );
  }
  return Map<AttentionState, TrayIconAsset>.unmodifiable(result);
}

final List<int> _crc32Table = List<int>.generate(256, (int n) {
  var c = n;
  for (var k = 0; k < 8; k++) {
    c = (c & 1) != 0 ? (0xEDB88320 ^ (c >>> 1)) : (c >>> 1);
  }
  return c;
}, growable: false);

int _crc32(List<int> bytes) {
  var crc = 0xFFFFFFFF;
  for (final b in bytes) {
    crc = _crc32Table[(crc ^ b) & 0xFF] ^ (crc >>> 8);
  }
  return (crc ^ 0xFFFFFFFF) & 0xFFFFFFFF;
}

void _writeUint32BE(BytesBuilder out, int value) {
  out.add(<int>[
    (value >>> 24) & 0xFF,
    (value >>> 16) & 0xFF,
    (value >>> 8) & 0xFF,
    value & 0xFF,
  ]);
}

void _writePngChunk(BytesBuilder out, String type, List<int> data) {
  final typeBytes = type.codeUnits;
  _writeUint32BE(out, data.length);
  out.add(typeBytes);
  out.add(data);
  final crcInput = Uint8List(typeBytes.length + data.length)
    ..setRange(0, typeBytes.length, typeBytes)
    ..setRange(typeBytes.length, typeBytes.length + data.length, data);
  _writeUint32BE(out, _crc32(crcInput));
}

Uint8List _encodeRgbaPng(int width, int height, Uint8List rawScanlines) {
  final out = BytesBuilder(copy: false);
  // PNG 8-byte signature.
  out.add(const <int>[137, 80, 78, 71, 13, 10, 26, 10]);

  final ihdr = BytesBuilder(copy: false);
  _writeUint32BE(ihdr, width);
  _writeUint32BE(ihdr, height);
  ihdr.add(const <int>[
    8, // bit depth: 8
    6, // color type: RGBA
    0, // compression method: deflate
    0, // filter method: adaptive
    0, // interlace: none
  ]);
  _writePngChunk(out, 'IHDR', ihdr.takeBytes());

  final compressed = zlib.encode(rawScanlines);
  _writePngChunk(out, 'IDAT', compressed);
  _writePngChunk(out, 'IEND', const <int>[]);

  return out.takeBytes();
}
