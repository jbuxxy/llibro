# Llibro — UI/UX & Brand Style Guide

## 1. Brand Identity & Ecosystem Context
- **App Name:** `Llibro`, capitalized like any name, in all text: headings, sentences, buttons, the page title and the installed app name. The wordmark is the one exception: it is set in Bebas Neue, which only has capitals, so it reads `LLIBRO`. Play on *llama* + *libro* (Spanish for book). Lowercase `llibro` only in technical identifiers: paths, URLs, the download category, the database name.
- **Ecosystem Family:** Companion web app/PWA to **DJ Llama** and **LlamaAmp** (audio/music suite). Must feel like a sibling product sharing the same dark-mode architecture, geometric flatness, and snappy PWA ergonomics, distinguished by its own warm literary accent color.
- **Visual Direction:** Clean, flat-vector, dark-mode-first UI. Zero skeuomorphism, zero drop-shadow clutter, zero glossy gradients. Use crisp 1px borders, subtle surface elevation shifts, and bold typographic hierarchy.

---

## 2. Color System (CSS Custom Properties)

### Base Surfaces (Shared Ecosystem Dark Mode)
- `--bg-canvas`: `#16191E` — Primary app background (matches DJ Llama / LlamaAmp).
- `--bg-surface`: `#1E2229` — Cards, book tiles, player bar, sidebar.
- `--bg-elevated`: `#262B34` — Modals, dropdowns, active hover states, search inputs.
- `--border-subtle`: `#2E3440` — 1px structural dividers and card outlines.

### Brand Accent — Warm Amber / Copper Gold
- `--accent-primary`: `#F59E0B` — Primary CTAs ("Play", "Request", "Resume"), active tab indicators, progress bar fill, scrubber thumb.
- `--accent-hover`: `#D97706` — Button hover/pressed states.
- `--accent-soft`: `rgba(245, 158, 11, 0.14)` — Tinted pill badges, active nav row background, selection highlights.
- `--accent-secondary`: `#38BDF8` — Optional secondary badge for eBook / EPUB format tags (contrasts cleanly against Amber `#F59E0B` for Audiobook vs. eBook differentiation).

### Typography & Semantic Colors
- `--text-primary`: `#F3F4F6` — Book titles, headings, primary controls.
- `--text-secondary`: `#9CA3AF` — Author names, narrator credits, chapter titles, metadata.
- `--text-muted`: `#6B7280` — Timestamps, file sizes, ISBN/year labels.
- `--status-success`: `#10B981` — Downloaded / Available in library badge.
- `--status-warning`: `#FBBF24` — Pending request / In progress.
- `--status-error`: `#EF4444` — Failed fetch / Missing metadata.

---

## 3. Typography

### Font Stack
1. **Display / Wordmark / Section Headers:** `'Bebas Neue', sans-serif`
   - *Usage:* App logo (`llibro`), hero banners, major shelf headers (`CONTINUE LISTENING`, `RECENTLY ADDED`).
   - *Tracking:* `letter-spacing: 0.04em` to `0.06em`.
2. **UI & Reading Metadata:** `'Plus Jakarta Sans', 'Inter', system-ui, sans-serif`
   - *Weights:* `400` (Regular), `500` (Medium), `600` (SemiBold), `700` (Bold).
3. **Timestamps, Bitrates & Durations:** `'JetBrains Mono', monospace`
   - *Usage:* Playback scrubbers (`01:24:18 / 11:42:05`), playback speed pills (`1.25x`), sleep timer countdowns, chapter durations. Always use `font-variant-numeric: tabular-nums`.

### Type Scale
- **App Wordmark:** `28px` / `1.75rem` (`Bebas Neue`, which renders `LLIBRO` in capitals, with the double-`ll` styled in `--accent-primary` `#F59E0B` and `ibro` in `#F3F4F6`).
- **Page / Shelf Title:** `22px` / `1.375rem` (`Bebas Neue`, uppercase, `letter-spacing: 0.05em`).
- **Book Card Title:** `15px` / `0.9375rem` (`Plus Jakarta Sans`, `600`, max 2 lines with `-webkit-line-clamp: 2`).
- **Author / Narrator:** `13px` / `0.8125rem` (`Plus Jakarta Sans`, `400`, `--text-secondary`).
- **Badges / Pills:** `11px` / `0.6875rem` (`Plus Jakarta Sans`, `600`, uppercase, `letter-spacing: 0.04em`).

---

## 4. Iconography & Mascot Direction
- **App Icon / SVG Logo:** A minimalist, flat-vector llama head centered inside a dark, rounded squircle. The llama is styled in `#FFFFFF` with `#F59E0B` (amber) over-ear playback headphones, studious rectangular reading glasses, and is framed at the base by an open open-book vector with a bookmark tail hanging out.
  - See `image_0.png` for reference.

---

## 5. Component & Layout Patterns

### Cover Art Aspect Ratios
- **Audiobooks:** Strict `1:1` square aspect ratio (`aspect-ratio: 1 / 1`, `border-radius: 8px`) with a `1px solid var(--border-subtle)` inner frame and a bottom-edge `3px` progress bar (`--accent-primary`) for in-progress titles.
- **eBooks:** `2:3` vertical aspect ratio (`aspect-ratio: 2 / 3`, `border-radius: 8px`) clearly separated into its own shelf or badged with `--accent-secondary`.

### Key UI Components
- **Book Cards:** Dark surface (`--bg-surface`), subtle border (`--border-subtle`), hover border shift to `--accent-primary`. Keep overlays minimal—only a top-right format/status pill and a centered hover play button.
- **Persistent Mini-Player (Bottom Bar):** Fixed `72px` height on desktop, `64px` above mobile bottom nav. Features square thumbnail, scrolling title + chapter subtitle, `15s` rewind / Play-Pause (`#F59E0B` circle button with `#16191E` icon) / `30s` forward, speed toggle (`1.0x`–`2.5x`), and full-width `3px` top scrubber line.
- **Chapter & Bookmark Drawer:** Clean tabular list on `--bg-surface` with active chapter highlighted via `--accent-soft` background and a `3px` left accent bar in `--accent-primary`.

---

## 6. Tailwind CSS Config Snippet (v3/v4 Reference)
```js
theme: {
  extend: {
    colors: {
      canvas: '#16191E',
      surface: '#1E2229',
      elevated: '#262B34',
      subtle: '#2E3440',
      amber: {
        brand: '#F59E0B',
        hover: '#D97706',
      },
    },
    fontFamily: {
      display: ['"Bebas Neue"', 'sans-serif'],
      sans: ['"Plus Jakarta Sans"', 'Inter', 'sans-serif'],
      mono: ['"JetBrains Mono"', 'monospace'],
    },
  },
}



---

## 7. UI Conventions (how Llibro applies this guide)

- **Name:** `Llibro` in text; the Bebas wordmark reads `LLIBRO`, with `LL` in amber.
- **Titles:** page title 32px Bebas (`.page-title`), one step above the 22px section titles (`.shelf-title`).
- **Casing:** Title Case for every short piece of UI text: page and section headings, buttons, links (including inline ones like "Find It on Discover"), tabs and segmented options, form labels, badges, menu items, short placeholders ("Filter Books") and status values ("Not Connected"). Small words (a, an, the, and, or, of, in, on, to, for, by, as, with) stay lowercase unless first; brand spellings (ntfy) are kept. Only full sentences (descriptions, hints, messages, tooltips) are sentence case, ending with a period.
- **Forms:** every input has a visible label above it (`.field > .label`). Placeholders only show an example value, never instructions; guidance goes in a hint below (`.hint`). A stored secret shows a "Saved" pill and an empty field keeps it.
- **Buttons:** one primary action per form (`.btn-primary`), outlined secondary actions (`.btn-secondary`), quiet text for Cancel/Remove (`.btn-text`, `.danger` turns red on hover). Small variants use `.btn-sm`.
- **Toggles:** on/off settings use `.switch`; checkboxes are for picking items in a list.
- **Alignment:** body text is left-aligned. Center only short standalone content: empty states, the sign-in card.
- **Line breaks:** headings balance, paragraphs avoid orphans. Folder paths and release names wrap at spaces (`.path`), never mid-word; a folder shows its name first and its location muted underneath, with any ASIN/ISBN set apart in mono.
- **Covers:** a missing cover shows a quiet book glyph on `--bg-elevated`, keeping the 1:1 square.
