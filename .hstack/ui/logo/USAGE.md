# phpship logo — usage guide (Stack Sail, concept B)

## The mark
Three stacked bars (build layers) rise into a sail around a mast. One idea: containers become a ship.

## Files (`final/`)
- `symbol.svg` — master, ink `#1B1E1C` on transparent. Headers, README, light UI.
- `symbol-small.svg` — small-size cut (chunkier bars). Use at 32px and below, including the favicon chain.
- `symbol-black.svg` / `symbol-white.svg` — one-color. Black for print/fax; white for dark backgrounds and the app-icon tile art is derived from it.
- `symbol-mono-bc4b24.svg` — clay one-color. White backgrounds only (5.04:1); never on sand (4.48:1, large graphics only).
- `symbol-square.svg` — padded avatar/social master. `symbol-favicon.svg` — tight tab master.
- `symbol-app-icon.svg` — white mark on ink rounded tile.
- `horizontal.svg` / `stacked.svg` / `wordmark.svg` — lockups, plus `-black`, `-white`, `-mono-bc4b24` variants.
- Web set: `favicon.ico` (16/32/48), `favicon-16/32/48.png`, `apple-touch-icon.png`, `icon-192/512.png`, `maskable-512.png`, `site.webmanifest`, `head-snippet.html`.

## Clear space
One mast-width on all sides (the mast bar = the measuring unit x). Nothing enters it.

## Minimum sizes
- Symbol: 24px digital (use `symbol-small.svg` at 32px and below); print 8mm wide.
- Lockups: horizontal 96px wide, stacked 64px wide. Below that, symbol alone.
- Favicon: `symbol-small.svg` source; verified legible at true 16px.

## Color codes
Ink `#1B1E1C` (RGB 27 30 28) · Clay `#BC4B24` (RGB 188 75 36) · Paper `#F6F1E8` · White `#FFFFFF`.

## Approved backgrounds
White and sand → ink symbol. Ink/dark UI → white symbol. Clay symbol → white only. App icon → white on ink tile.

## Three ways not to use it
1. No gradients, shadows, or outlines on the mark.
2. No rearranging, re-spacing, or recoloring outside the shipped variants.
3. No live-text lockups in production — the lockup wordmarks are live text (Lora/Georgia) and must be outlined to paths first. Assumes the Lora license (OFL) for logo use; a professional trademark search is still recommended.

## Motion
The bars stack in on load (bottom bar first, 120ms stagger, 200ms ease-out); the mast draws downward. Reversed for exit. Never loops.
