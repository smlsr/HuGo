# HuGo (`HUMANIFYOS`) Brand Kit

Canonical brand artwork, transparent cutouts, vector SVGs, and multi-platform app icons for `smlsr/HuGo` (introduced in `CR-006`). Downstream UI, token, and desktop/mobile packaging tickets (`UIF-TOKENS`, `UIF-WEB-SHELL`, `UIF-FL-SHELL`, `PKG-MACOS`, `PKG-WINDOWS`, `PKG-LINUX`) consume these paths directly rather than duplicating or re-drawing marks.

## Asset Inventory

### Source Masters & Transparent Cutouts (`assets/brand/`)

| File | Format | Dimensions | Background / Alpha | Primary Surface |
| --- | --- | --- | --- | --- |
| `hugo-icon-dark-gradient.jpg` | Progressive JPEG | 2048×2048 | Opaque dark-navy → emerald gradient | App Store / marketing master, icon generation source |
| `hugo-lockup-dark-gradient.jpg` | Progressive JPEG | 2496×1664 | Opaque dark-navy → emerald gradient | Social cards, banners, splash hero artwork |
| `hugo-mark.png` | Lossless PNG (RGBA) | 2048×2048 | True alpha (full square master canvas) | High-res raster mark master |
| `hugo-mark-transparent.png` | Lossless PNG (RGBA) | 1024×1024 | True alpha, edge-decontaminated, centered 8% pad | Light/dark UI badges, notifications, tray/docs |
| `hugo-lockup-light.png` | Lossless PNG (RGBA) | 2050×728 | True alpha, edge-decontaminated, dark-navy type | Light backgrounds (`#FFFFFF` / light surfaces) |
| `hugo-lockup-dark.png` | Lossless PNG (RGBA) | 2050×728 | True alpha, edge-decontaminated, white + ice-slate type | Dark UI headers (`#0A1628` / dark surfaces); 1:1 geometry with `hugo-lockup-light.png` |

### Vector SVG Equivalents (`assets/brand/`)

All lockup SVGs embed outlined vector letterforms (`hugo` + `HUMANIFYOS`) so they render identically on GitHub, browsers, and Flutter (`flutter_svg`) with zero system font dependency.

| File | ViewBox | Background | Primary Surface |
| --- | --- | --- | --- |
| `hugo-mark.svg` | `0 0 512 512` | Transparent | Scalable favicon, compact sidebar mark, loading spinner base |
| `hugo-icon.svg` | `0 0 512 512` | Full-bleed dark-navy → emerald gradient + head glow | Scalable app icon tile, PWA SVG icon |
| `hugo-lockup-light.svg` | `0 0 1025 364` | Transparent (dark-navy `#1A1E3E` wordmark & subtitle) | Light theme headers, light docs, README light mode |
| `hugo-lockup-dark.svg` | `0 0 1025 364` | Transparent (`#FFFFFF` wordmark, `#C9E0F4` subtitle) | Dark theme headers, dark docs, README dark mode |

### Multi-Platform Icon Bundle (`assets/brand/icons/`)

| File | Format | Dimensions | Notes |
| --- | --- | --- | --- |
| `favicon.ico` | Multi-size ICO | 16×16, 32×32, 48×48 | Rounded-square dark-gradient app icon; crisp on light and dark browser tabs |
| `favicon-16x16.png` | PNG (RGBA) | 16×16 | Standard browser tab PNG favicon |
| `favicon-32x32.png` | PNG (RGBA) | 32×32 | HiDPI browser tab PNG favicon |
| `apple-touch-icon.png` | PNG (RGB) | 180×180 | Opaque dark-gradient master for iOS / iPadOS home screen |
| `icon-192.png` | PNG (RGB) | 192×192 | PWA / Android launcher icon (`purpose: "any"`) |
| `icon-512.png` | PNG (RGB) | 512×512 | PWA splash & store icon (`purpose: "any"`) |
| `icon-maskable-512.png` | PNG (RGB) | 512×512 | Full-bleed gradient with foreground mark inside central 80% safe circle (`purpose: "maskable"`) |
| `icon-1024.png` | PNG (RGB) | 1024×1024 | macOS / iOS / Android / Windows / Linux packaging source master |

## Brand Color Palette & Gradient Stops

Measured directly from the official source masters for consumption by `packages/tokens/tokens.json` (`UIF-TOKENS`), `apps/web/`, and `apps/hugo_app/`:

### Ribbon Mark Gradients

| Role | Stop 0% | Mid Stop(s) | Stop 100% |
| --- | --- | --- | --- |
| **Head sphere** (diagonal TL → BR) | `#00DFC4` (Aqua Cyan) | `48%`: `#09B8C8` (Cyan Teal) | `#2366EE` (Royal Blue) |
| **Head specular highlight** (radial TL) | `#A8FAF0` (`65%` alpha) | `48%`: `#00DFC4` (`12%` alpha) | `#2366EE` (`0%` alpha) |
| **Left arm & left leg** (TL → BL) | `#00DFCE` (Bright Aqua) | `34%`: `#04C4BA`, `68%`: `#178BC0` | `#245BB6` (Cobalt Blue) |
| **Sweeping right-arm ribbon** (TR → arch) | `#00C85E` (Brand Emerald) | `36%`: `#04BA70`, `72%`: `#0A9A9C` | `#166DA3` (Ocean Teal) |
| **Under-fold right leg** (arch → BR) | `#145E9B` (Deep Ocean Blue) | `55%`: `#1F62D6` (Sapphire) | `#2357F6` (Electric Royal Blue) |

### Background & Wordmark Swatches

| Token Role | Hex | Usage |
| --- | --- | --- |
| `brand.bg.navy` | `#11143F` | App icon dark gradient top-left (0%) |
| `brand.bg.slate` | `#0E2942` | App icon dark gradient midpoint (48%) |
| `brand.bg.emerald` | `#083A2E` | App icon dark gradient bottom-right (100%) |
| `brand.surface.dark` | `#0A1628` | PWA `theme_color` / `background_color` & dark lockup canvas |
| `brand.glow.cyan` | `#00E8CE` | Ambient radial glow behind head sphere on dark app icon |
| `brand.ink.light-surface` | `#1A1E3E` | `hugo` + `HUMANIFYOS` dark-navy wordmark on light surfaces |
| `brand.ink.dark-surface` | `#FFFFFF` | `hugo` primary wordmark on dark surfaces |
| `brand.ink.dark-subtitle` | `#C9E0F4` | `HUMANIFYOS` secondary wordmark on dark surfaces |

## Usage Guidelines

- **Theme pairing:** Use `hugo-lockup-dark.svg` / `hugo-lockup-dark.png` on dark backgrounds (default theme) and `hugo-lockup-light.svg` / `hugo-lockup-light.png` on light backgrounds. Both PNGs (`2050×728`) and both SVGs (`1025×364`) share identical geometry and baselines so theme switching produces zero layout shift.
- **Clear space:** Maintain at least `0.25 ×` mark height of clear space around the standalone mark and horizontal lockups.
- **Minimum sizes:** Use `hugo-mark.svg` or `favicon-*.png` below `120px` width; do not render the `HUMANIFYOS` subtitle smaller than `110px` total lockup width.
- **Maskable / adaptive icons:** Always pair `icon-maskable-512.png` with `"purpose": "maskable"` (never `"any maskable"`), and keep `icon-192.png` / `icon-512.png` on `"purpose": "any"`.
- **Web wiring:** `apps/web/public/` carries the web-served subset (`favicon.ico`, `favicon-16x16.png`, `favicon-32x32.png`, `apple-touch-icon.png`, `icon-192.png`, `icon-512.png`, `icon-maskable-512.png`, `hugo-*.svg`, and `manifest.webmanifest`), linked from `apps/web/index.html` and bundled into `hugo-web` by `deploy/docker/web.Dockerfile`.
- **Flutter & desktop packaging:** `UIF-FL-SHELL` registers `assets/brand/hugo-mark.svg`, `hugo-lockup-dark.svg`, and `hugo-lockup-light.svg`; `PKG-MACOS`, `PKG-WINDOWS`, and `PKG-LINUX` derive platform bundles (`.icns`, `.ico`, `.desktop` icons, iOS/Android asset catalogs) from `assets/brand/icons/icon-1024.png` and `icon-maskable-512.png`.
