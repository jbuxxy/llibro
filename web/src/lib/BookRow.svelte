<!-- A library copy as a book: its title, then author and series, and (where
     the folder itself matters) the folder, small. Series folders are named
     "Series/Book 4 - Title" on disk; that's where the series comes from. -->
<script lang="ts">
  import type { Copy } from './api'

  let { copy, path = false }: { copy: Copy; path?: boolean } = $props()
  const parts = $derived(copy.ref.split('/'))
  const leaf = $derived(parts.at(-1) ?? '')
  const numbered = $derived(leaf.match(/^Book ([\d.]+) - (.+)$/))
  const series = $derived(numbered && parts.length >= 3 ? `${parts.at(-2)}, Book ${numbered[1]}` : '')
  // The folder name without its "Book N - " and trailing ASIN/ISBN, when the
  // copy has no title of its own.
  const title = $derived(copy.title || (numbered ? numbered[2] : leaf).replace(/\s((?:B0[0-9A-Z]{8})|(?:\d{9}[\dX])|(?:97[89]\d{10}))$/, ''))
  const details = $derived([copy.author, series].filter(Boolean).join(' · '))
</script>

<div class="min-w-0">
  <div class="text-sm text-ink">{title}</div>
  {#if details}<div class="text-xs text-ink-2">{details}</div>{/if}
  {#if path}<div class="path mt-0.5 text-xs text-ink-3">{copy.ref}</div>{/if}
</div>
