<!-- Releases from an indexer search: usable ones (best first) and rejected
     ones with the reason. A blocklisted release can be tried again. -->
<script lang="ts">
  import { untrack } from 'svelte'
  import { bytes, type Releases, type Verdict } from './api'
  import { rise, thumb } from './motion'

  // For a book you already have, each release offers what to do with it
  // (Add as a version, Replace yours) instead of a plain Grab.
  type Use = 'version' | 'replace'
  let {
    releases,
    onGrab,
    failed,
    grabbing = '',
    uses = [],
  }: {
    releases: Releases
    onGrab?: (v: Verdict, opts: { unblock: boolean; as?: Use }) => void
    grabbing?: string
    uses?: Use[]
    // A grab that didn't work: shown on that release.
    failed?: { guid: string; error: string } | null
  } = $props()
  const useLabel: Record<Use, string> = { version: 'Add', replace: 'Replace' }

  const accepted = $derived(releases.releases.filter((r) => !r.reject))
  const rejected = $derived(releases.releases.filter((r) => r.reject))
  let tab = $state<'usable' | 'rejected'>(untrack(() => (releases.releases.some((r) => !r.reject) ? 'usable' : 'rejected')))
  const shown = $derived(tab === 'usable' ? accepted : rejected)

  const indexerName = (n: string) => n.replace(/\s*-\s*jackett$/i, '')
  const blocked = (v: Verdict) => /^blocklisted/i.test(v.reject ?? '')
  const reason = (v: Verdict) => (v.reject ?? '').replace(/^blocklisted:\s*/i, 'Blocked: ').replace(/^./, (c) => c.toUpperCase())
</script>

{#each releases.errors ?? [] as e}
  <p class="mb-2 rounded-lg border border-warn/30 bg-warn/10 px-3 py-2 text-xs text-warn">{e}</p>
{/each}

{#if !releases.releases.length}
  <p class="rounded-lg border border-subtle px-4 py-6 text-center text-sm text-ink-2">No releases found on your indexers.</p>
{:else}
  <div class="mb-3 flex flex-wrap items-center gap-3">
    <div class="segmented" role="group" aria-label="Which releases" use:thumb>
      <button aria-pressed={tab === 'usable'} onclick={() => (tab = 'usable')}>Usable <span class="num opacity-70">{accepted.length}</span></button>
      <button aria-pressed={tab === 'rejected'} onclick={() => (tab = 'rejected')}>Rejected <span class="num opacity-70">{rejected.length}</span></button>
    </div>
    {#if tab === 'usable' && !accepted.length}
      <span class="text-sm text-ink-2">None usable. The Rejected tab says why.</span>
    {/if}
  </div>

  <ul class="space-y-2">
    {#each shown as r, i (r.guid + r.indexer)}
      <li class="rounded-lg border bg-elevated/40 p-3 {tab === 'usable' && i === 0 ? 'border-amber-brand/50' : 'border-subtle'}">
        <div class="flex items-start gap-3">
          <div class="min-w-0 flex-1">
            <p class="path text-sm leading-snug font-medium {tab === 'rejected' ? 'text-ink-2' : 'text-ink'}">{r.title}</p>
            <div class="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-ink-3">
              {#if tab === 'usable' && i === 0}<span class="pill bg-amber-soft text-amber-brand">Best Match</span>{/if}
              {#if r.collection}<span class="pill bg-elevated text-ink-2" title="Several books: Llibro splits it on import">Collection</span>{/if}
              {#if r.format}<span class="pill bg-elevated text-ink-2">{r.format}</span>{/if}
              {#if r.noPeers}<span class="pill bg-warn/15 text-warn" title="No peer answered when Llibro asked for its details, so it's probably dead">No Peers</span>{/if}
              {#if r.size > 0}<span class="num whitespace-nowrap">{bytes(r.size)}</span>{:else}<span class="whitespace-nowrap">Size Unknown</span>{/if}
              {#if r.kbps}<span class="num whitespace-nowrap">{r.kbps} kbps</span>{/if}
              <span class="whitespace-nowrap">{r.protocol === 'usenet' ? 'Usenet' : `${r.seeders} seeder${r.seeders === 1 ? '' : 's'}`}</span>
              <span class="whitespace-nowrap text-ink-2">{indexerName(r.indexer)}</span>
            </div>
            {#if r.reject}
              <p class="mt-1.5 text-xs {blocked(r) ? 'text-warn' : 'text-bad'}">{reason(r)}</p>
            {:else if r.note}
              <p class="mt-1.5 text-xs {r.note.includes('fits') ? 'text-ok' : 'text-warn'}">{r.note}</p>
            {/if}
            {#if failed && failed.guid === r.guid}
              <p in:rise={{ y: 4, duration: 200 }} class="mt-1.5 text-sm text-bad" role="alert">Couldn't grab it: {failed.error}</p>
            {/if}
          </div>
          {#if onGrab}
            <div class="flex shrink-0 flex-col gap-1.5">
              {#if uses.length}
                {#each uses as u, ui}
                  <button
                    class="{ui === 0 && tab === 'usable' && i === 0 ? 'btn-primary' : 'btn-secondary'} btn-sm"
                    disabled={!!grabbing}
                    title={(u === 'version' ? 'Add this release as a new version, beside yours' : 'Replace your copy with this release') + (blocked(r) ? ' (allows it again)' : r.reject ? ' anyway' : '')}
                    onclick={() => onGrab(r, { unblock: blocked(r), as: u })}
                  >
                    {grabbing === r.guid ? 'Grabbing…' : useLabel[u] + (r.reject && !blocked(r) ? ' Anyway' : '')}
                  </button>
                {/each}
              {:else}
                <button
                  class="{tab === 'usable' && i === 0 ? 'btn-primary' : 'btn-secondary'} btn-sm"
                  disabled={!!grabbing}
                  title={blocked(r) ? 'Allow this release again and download it' : r.reject ? 'Download it even though it was rejected: its length is still checked once it’s in' : ''}
                  onclick={() => onGrab(r, { unblock: blocked(r) })}
                >
                  {grabbing === r.guid ? 'Grabbing…' : blocked(r) ? 'Try Again' : r.reject ? 'Grab Anyway' : 'Grab'}
                </button>
              {/if}
            </div>
          {/if}
        </div>
      </li>
    {/each}
  </ul>
{/if}
