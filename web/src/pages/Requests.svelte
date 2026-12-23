<script lang="ts">
  import { ask } from '../lib/ask.svelte'
  import { untrack } from 'svelte'
  import { ago, api, bytes, type BookRequest, type Releases, type Verdict } from '../lib/api'
  import { downloadStatus } from '../lib/status'
  import Cover from '../lib/Cover.svelte'
  import { collapse, rise, thumb } from '../lib/motion'
  import ReleaseList from '../lib/ReleaseList.svelte'

  let { admin }: { admin: boolean } = $props()

  let list = $state<BookRequest[] | null>(null)
  let error = $state('')
  let scope = $state<'all' | 'mine'>(untrack(() => (admin ? 'all' : 'mine')))
  let open = $state<number | null>(null) // request whose releases are shown
  let releases = $state<Releases | null>(null)
  let searching = $state(false)
  let grabbing = $state('')
  let searchingAll = $state(false)

  async function load() {
    try {
      list = (await api.requests(scope)).requests
      error = ''
    } catch (e) {
      error = (e as Error).message
    }
  }

  $effect(() => {
    scope
    load()
    // Live-ish: refresh every 5 s while anything is moving.
    const t = setInterval(() => {
      if (list?.some((r) => ['searching', 'downloading', 'downloaded', 'processing'].includes(r.status))) load()
    }, 5000)
    return () => clearInterval(t)
  })

  async function act(r: BookRequest, action: 'approve' | 'deny' | 'cancel' | 'retry', as?: 'version' | 'replace') {
    if (action === 'cancel' && !(await ask(`Cancel “${r.title}”? Its download is removed too.`))) return
    if (as === 'replace' && !(await ask(`Replace the copy of “${r.title}” in your library with this version? The old copy moves to Cleanup's trash once the new one is in.`))) return
    // Show the result at once; the server confirms behind it.
    const before = list
    const optimistic: Partial<Record<typeof action, BookRequest['status']>> = { cancel: 'cancelled', deny: 'denied', approve: 'searching', retry: 'searching' }
    if (list && optimistic[action]) list = list.map((x) => (x.id === r.id ? { ...x, status: optimistic[action]!, download: action === 'cancel' ? undefined : x.download } : x))
    error = ''
    try {
      await api.requestAction(r.id, action, as)
      await load()
    } catch (e) {
      list = before // the server didn't take it
      error = (e as Error).message
    }
  }

  async function showReleases(r: BookRequest) {
    if (open === r.id) {
      open = null
      return
    }
    open = r.id
    releases = null
    searching = true
    try {
      releases = await api.requestReleases(r.id)
    } catch (e) {
      error = (e as Error).message
      open = null
    } finally {
      searching = false
    }
  }

  // A failed grab says why on the release itself.
  let grabFailed = $state<{ guid: string; error: string } | null>(null)
  async function grab(r: BookRequest, v: Verdict, unblock: boolean) {
    grabbing = v.guid
    grabFailed = null
    try {
      await api.grab(r.id, v.guid, { unblock, title: v.title })
      open = null
      await load()
    } catch (e) {
      grabFailed = { guid: v.guid, error: (e as Error).message }
    } finally {
      grabbing = ''
    }
  }

  // Status filter: chips with counts, remembered per browser. Zero-count
  // chips hide (except All and the one chosen) so the row stays short.
  type Filter = 'all' | 'open' | 'approval' | 'wanted' | 'downloading' | 'available' | 'failed' | 'closed'
  const filters: { id: Filter; label: string; has: BookRequest['status'][] }[] = [
    { id: 'all', label: 'All', has: [] },
    { id: 'open', label: 'Open', has: ['pending', 'searching', 'waiting', 'downloading', 'downloaded', 'processing'] },
    { id: 'approval', label: 'Needs Approval', has: ['pending'] },
    { id: 'wanted', label: 'Wanted', has: ['searching', 'waiting'] },
    { id: 'downloading', label: 'Downloading', has: ['downloading', 'downloaded', 'processing'] },
    { id: 'available', label: 'In Library', has: ['available'] },
    { id: 'failed', label: 'Failed', has: ['failed'] },
    { id: 'closed', label: 'Closed', has: ['cancelled', 'denied'] },
  ]
  let filter = $state<Filter>(
    (() => {
      try {
        const f = localStorage.getItem('llibro.requests.filter')
        if (filters.some((x) => x.id === f)) return f as Filter
      } catch {}
      return 'all'
    })(),
  )
  $effect(() => {
    try {
      localStorage.setItem('llibro.requests.filter', filter)
    } catch {}
  })
  const inFilter = (r: BookRequest, f: Filter) => f === 'all' || filters.find((x) => x.id === f)!.has.includes(r.status)
  const canSearch = (r: BookRequest) => r.status === 'waiting' || r.status === 'failed'
  const searchable = $derived(list?.filter(canSearch).length ?? 0)

  async function searchAll() {
    if (!list || searchingAll || !searchable) return
    const n = searchable
    if (!(await ask(`Search all ${n} requests now? Llibro searches them one at a time.`))) return
    const before = list
    list = list.map((r) => (canSearch(r) ? { ...r, status: 'searching', detail: 'Searching again' } : r))
    searchingAll = true
    error = ''
    try {
      await api.searchRequests(scope)
      await load()
    } catch (e) {
      list = before
      error = (e as Error).message
    } finally {
      searchingAll = false
    }
  }
  const counts = $derived(Object.fromEntries(filters.map((f) => [f.id, list?.filter((r) => inFilter(r, f.id)).length ?? 0])) as Record<Filter, number>)

  // Open requests first: what needs you, then what's moving, then what's
  // still being looked for; the rest newest first, as the server sends them.
  const rank: Partial<Record<BookRequest['status'], number>> = { pending: 0, processing: 1, downloaded: 1, downloading: 1, searching: 2, waiting: 3 }
  const shown = $derived(
    (list ?? [])
      .filter((r) => inFilter(r, filter))
      .map((r, i) => ({ r, i }))
      .sort((a, b) => (rank[a.r.status] ?? 9) - (rank[b.r.status] ?? 9) || a.i - b.i)
      .map((x) => x.r),
  )

</script>

{#if admin}
  <div class="segmented mb-4" role="group" aria-label="Whose requests" use:thumb>
    {#each ['all', 'mine'] as const as s}
      <button aria-pressed={scope === s} onclick={() => (scope = s)}>{s === 'all' ? 'Everyone' : 'Mine'}</button>
    {/each}
  </div>
{/if}

{#if list?.length}
  <div class="mb-4 flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
    <div class="-mx-4 flex gap-2 overflow-x-auto px-4 pb-1 sm:mx-0 sm:flex-1 sm:flex-wrap sm:px-0" role="group" aria-label="Filter by status">
      {#each filters.filter((f) => f.id === 'all' || f.id === filter || counts[f.id] > 0) as f (f.id)}
        <button class="chip shrink-0 transition-colors" aria-pressed={filter === f.id} onclick={() => (filter = f.id)}>{f.label} <span class="num opacity-70">{counts[f.id]}</span></button>
      {/each}
    </div>
    {#if admin && searchable > 0}
      <button class="btn-secondary btn-sm shrink-0 self-start" disabled={searchingAll} onclick={searchAll}>
        {searchingAll ? 'Searching…' : 'Search All'} <span class="num opacity-70">{searchable}</span>
      </button>
    {/if}
  </div>
{/if}

{#if error}<p class="card mb-4 border-bad/40 p-3 text-sm text-bad" role="alert">{error}</p>{/if}

{#if list && !list.length}
  <div class="card flex flex-col items-center gap-3 px-6 py-12 text-center">
    <p class="max-w-sm text-sm text-ink-2">{scope === 'mine' ? "You haven't requested anything yet." : 'No requests yet.'} Find a book on Discover and press Request.</p>
    <a class="btn-primary" href="#/discover">Find a Book</a>
  </div>
{:else if list && !shown.length}
  <div class="card flex flex-col items-center gap-3 px-6 py-10 text-center">
    <p class="text-sm text-ink-2">No {filters.find((f) => f.id === filter)?.label.toLowerCase()} requests{scope === 'mine' ? ' of yours' : ''}.</p>
    <button class="btn-secondary btn-sm" onclick={() => (filter = 'all')}>Show All</button>
  </div>
{:else if list}
  <div class="stagger space-y-3">
    {#each shown as r, i (r.id)}
      {@const canCancel = ['pending', 'searching', 'waiting', 'downloading', 'failed'].includes(r.status) && (admin || r.status === 'pending')}
      {@const canPick = admin && !['available', 'cancelled', 'denied', 'downloaded', 'processing'].includes(r.status)}
      {@const st = downloadStatus(r.status, r.detail ?? '', r.status === 'downloading' && r.download ? Math.round(r.download.progress * 100) : null)}
      <!-- A cancelled request closes up; a new one rises in. -->
      <article class="card overflow-hidden" style:--i={i} in:rise out:collapse>
        <div class="flex gap-4 p-4">
          <Cover url={r.coverUrl} size={252} class="size-20 shrink-0 rounded-lg border border-subtle">
            {#if r.download && ['downloading', 'searching'].includes(r.status) && r.download.progress > 0}
              <div class="absolute inset-x-0 bottom-0 h-[3px] bg-canvas/70">
                <div class="bar-live h-full bg-amber-brand" style:width="{Math.round(r.download.progress * 100)}%"></div>
              </div>
            {/if}
          </Cover>
          <div class="min-w-0 flex-1">
            <!-- Phones: the status under the title, so the title has the full width. -->
            <div class="sm:flex sm:items-start sm:gap-3">
              <h3 class="min-w-0 leading-snug font-semibold sm:flex-1">{r.title}</h3>
              {#key st.text}
                <span class="pill pop-in mt-1 inline-flex sm:mt-0 sm:shrink-0 {st.tone}">{st.text}</span>
              {/key}
            </div>
            <p class="truncate text-[0.8125rem] text-ink-2">{r.authors.join(', ')}</p>
            {#if (r.addVersion || r.replace) && r.narrators[0]}
              <p class="truncate text-xs text-ink-3">{r.replace ? 'Replacement' : 'Another Version'} · Read by {r.narrators[0]}</p>
            {/if}
            {#if r.detail}<p class="mt-1 text-sm {st.tone.includes('text-bad') ? 'text-bad' : 'text-ink-2'}">{r.detail}</p>{/if}
            {#if r.note}
              <p class="mt-2 rounded-lg border-l-2 border-amber-brand/60 bg-elevated px-3 py-1.5 text-sm text-ink-2">
                <span class="sr-only">Note: </span>“{r.note}”
              </p>
            {/if}
            {#if r.download && r.status === 'downloading'}
              <p class="mt-1 truncate text-xs text-ink-3" title={r.download.title}>
                <span class="num">{bytes(r.download.size)}</span> · {r.download.protocol} · {r.download.title}
              </p>
            {/if}
            <p class="mt-1 text-xs text-ink-3">
              {#if admin && r.username}{r.username} · {/if}{ago(new Date(r.createdAt * 1000).toISOString())}
            </p>
          </div>
        </div>
        <!-- Actions span the card on phones; on wider screens they line up with the text. -->
        {#if (admin && r.status === 'pending') || canPick || canCancel}
          <div class="flex flex-wrap items-center gap-2 px-4 pb-4 sm:pl-28">
            {#if admin && r.status === 'pending' && (r.addVersion || r.replace)}
              <button class="btn-primary btn-sm" onclick={() => act(r, 'approve', 'version')}>Add as Version</button>
              <button class="btn-secondary btn-sm" onclick={() => act(r, 'approve', 'replace')}>Replace</button>
              <button class="btn-secondary btn-sm" onclick={() => act(r, 'deny')}>Deny</button>
            {:else if admin && r.status === 'pending'}
              <button class="btn-primary btn-sm" onclick={() => act(r, 'approve')}>Approve</button>
              <button class="btn-secondary btn-sm" onclick={() => act(r, 'deny')}>Deny</button>
            {/if}
            {#if admin && ['waiting', 'failed'].includes(r.status)}
              <button class="btn-secondary btn-sm" onclick={() => act(r, 'retry')}>Search Again</button>
            {/if}
            {#if canPick}
              <button class="btn-secondary btn-sm" aria-expanded={open === r.id} onclick={() => showReleases(r)}>{open === r.id ? 'Hide Releases' : 'Pick a Release'}</button>
            {/if}
            {#if canCancel}
              <button class="btn-secondary danger btn-sm ml-auto" onclick={() => act(r, 'cancel')}>Cancel</button>
            {/if}
          </div>
        {/if}
        {#if open === r.id}
          <div class="border-t border-subtle px-4 py-3">
            {#if searching}
              <p class="text-sm text-ink-2">Searching indexers…</p>
            {:else if releases}
              <ReleaseList {releases} {grabbing} failed={grabFailed} onGrab={(v, o) => grab(r, v, o.unblock)} />
            {/if}
          </div>
        {/if}
      </article>
    {/each}
  </div>
{/if}
