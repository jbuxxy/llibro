<!-- Settings → Library: where books live, the Audible store, scans and trash. -->
<script lang="ts">
  import { untrack } from 'svelte'
  import type { GeneralSettings } from '../api'
  import PrefsForm from './PrefsForm.svelte'
  import RenamePreview from '../RenamePreview.svelte'
  import SeriesMatch from '../SeriesMatch.svelte'

  let { cur }: { cur: GeneralSettings } = $props()
  let mediaDir = $state(untrack(() => cur.mediaDir))
  let audibleRegion = $state(untrack(() => cur.audibleRegion))
  let scanHours = $state(untrack(() => cur.scanHours))
  let trashDays = $state(untrack(() => cur.trashDays))
  let checkAudio = $state(untrack(() => cur.checkAudio))
  let renaming = $state(false)
  let matching = $state(false)

  const regionNames: Record<string, string> = {
    us: 'United States', uk: 'United Kingdom', ca: 'Canada', au: 'Australia', in: 'India',
    de: 'Germany', fr: 'France', it: 'Italy', es: 'Spain', jp: 'Japan',
  }
</script>

<PrefsForm title="Library" changes={() => ({ mediaDir, audibleRegion, scanHours: Number(scanHours), trashDays: Number(trashDays), checkAudio })}>
  <div class="grid gap-5 sm:grid-cols-2">
    <label class="field">
      <span class="label">Library Folder</span>
      <input bind:value={mediaDir} required class="input num" />
      <span class="hint">The audiobook folder as Llibro's container sees it. Saving rescans it.</span>
    </label>
    <label class="field">
      <span class="label">Audible Store</span>
      <select bind:value={audibleRegion} class="input">
        {#each cur.regions as r}<option value={r}>{regionNames[r] ?? r}</option>{/each}
      </select>
      <span class="hint">Where search results, covers and metadata come from.</span>
    </label>
    <label class="field">
      <span class="label">Rescan Every</span>
      <span class="flex items-center gap-2">
        <input bind:value={scanHours} type="number" min="1" max="168" class="input num w-28" />
        <span class="text-sm text-ink-2">hours</span>
      </span>
      <span class="hint">Picks up books added outside Llibro. Imports rescan right away regardless.</span>
    </label>
    <label class="field">
      <span class="label">Keep Trash For</span>
      <span class="flex items-center gap-2">
        <input bind:value={trashDays} type="number" min="1" max="90" class="input num w-28" />
        <span class="text-sm text-ink-2">days</span>
      </span>
      <span class="hint">How long Cleanup keeps what it moves to the trash, so it can be restored.</span>
    </label>
  </div>
  <label class="switch-row">
    <span class="text-sm font-medium">Check Library Audio for Damage</span>
    <input type="checkbox" class="switch" bind:checked={checkAudio} />
    <span class="switch-note">
      Decodes a few seconds at six points across each book, to find files that stop playing partway (a release that was never fully decrypted, say). Each
      book is checked once, and again only when its files change: about 10 seconds a book, in the background. New downloads are always checked when they're
      imported. Damaged books show in Cleanup.
    </span>
  </label>
</PrefsForm>

<section class="card mt-6 flex flex-col items-start gap-4 p-5 sm:flex-row sm:items-center">
  <div class="min-w-0 flex-1">
    <h2 class="font-semibold">Rename Folders and Files</h2>
    <p class="mt-1 text-sm text-ink-2">
      Bring books added outside Llibro, or before it, into its layout: <span class="path text-ink">Author/Series/Book N - Title/Title.m4b</span>. Any audio format; you see every
      change before anything is renamed.
    </p>
  </div>
  <button class="btn-secondary" onclick={() => (renaming = true)}>Preview Rename</button>
</section>

<section class="card mt-6 flex flex-col items-start gap-4 p-5 sm:flex-row sm:items-center">
  <div class="min-w-0 flex-1">
    <h2 class="font-semibold">Match Missing Series</h2>
    <p class="mt-1 text-sm text-ink-2">
      Books Audiobookshelf has with no series or number. Quick Match fills them in from Audible, the same as Quick Match in Audiobookshelf: only empty
      fields change. Then Preview Rename can file them under their series.
    </p>
  </div>
  <button class="btn-secondary" onclick={() => (matching = true)}>Match Missing Series</button>
</section>

{#if renaming}
  <RenamePreview onClose={() => (renaming = false)} onDone={() => {}} />
{/if}
{#if matching}
  <SeriesMatch onClose={() => (matching = false)} />
{/if}
