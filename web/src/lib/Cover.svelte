<!-- Square cover with a quiet placeholder when there's no art. The image fades
     in once loaded (no pop-in while scrolling); data-cover marks it for the
     cover flight into a book's popup (lib/motion.ts). -->
<script lang="ts">
  import { cover } from './api'
  import type { Snippet } from 'svelte'

  let { url, size = 500, class: cls = '', children }: { url?: string; size?: number; class?: string; children?: Snippet } = $props()
  let failed = $state(false)
  let loaded = $state(false)
  // Already in the cache: no fade.
  const seen = (img: HTMLImageElement) => {
    if (img.complete && img.naturalWidth) loaded = true
  }
</script>

<div class="relative aspect-square overflow-hidden bg-elevated {cls}" data-cover>
  {#if url && !failed}
    <img
      src={cover(url, size)}
      alt=""
      loading="lazy"
      decoding="async"
      class="size-full object-cover"
      style:opacity={loaded ? 1 : 0}
      use:seen
      onload={() => (loaded = true)}
      onerror={() => (failed = true)}
    />
  {:else}
    <svg viewBox="0 0 24 24" class="absolute top-1/2 left-1/2 size-1/3 -translate-1/2 fill-subtle" aria-hidden="true">
      <path d="M12 6.5C10.3 5.2 7.9 4.5 5 4.5H3v13h2c2.6 0 4.9.6 6.5 1.8l.5.4.5-.4c1.6-1.2 3.9-1.8 6.5-1.8h2v-13h-2c-2.9 0-5.3.7-7 2Zm-1 10.4C9.4 16 7.4 15.5 5 15.5v-9c2.6 0 4.6.6 6 1.7Zm8-1.4c-2.4 0-4.4.5-6 1.4V8.2c1.4-1.1 3.4-1.7 6-1.7Z" />
    </svg>
  {/if}
  {@render children?.()}
</div>
