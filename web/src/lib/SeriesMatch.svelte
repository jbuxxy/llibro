<!-- Match Missing Series: Audiobookshelf books with no series, each with a
     checkbox, quick-matched against Audible one at a time with live results. -->
<script lang="ts">
  import { rise } from './motion'
  import { api, type SeriesGap } from './api'
  import Sheet from './Sheet.svelte'

  let { onClose }: { onClose: () => void } = $props()

  let books = $state<SeriesGap[] | null>(null)
  let picked = $state<Record<string, boolean>>({})
  let error = $state('')
  let message = $state('')
  let busy = $state(false)
  // Each book's outcome once the match has reached it: shown in place, live.
  let result = $state<Record<string, { ok: boolean; series?: string; error?: string }>>({})
  let total = $state(0)

  async function load() {
    error = message = ''
    result = {}
    books = null
    try {
      books = (await api.seriesMissing()).books
      picked = Object.fromEntries(books.map((b) => [b.id, true]))
    } catch (e) {
      error = (e as Error).message
    }
  }
  load()

  const usable = $derived((books ?? []).filter((b) => !result[b.id]?.series))
  const count = $derived(usable.filter((b) => picked[b.id]).length)
  const all = $derived(usable.length > 0 && count === usable.length)
  const doneCount = $derived(Object.keys(result).length)

  function toggleAll() {
    const on = !all
    picked = Object.fromEntries(usable.map((b) => [b.id, on]))
  }

  async function apply() {
    const ids = usable.filter((b) => picked[b.id]).map((b) => b.id)
    busy = true
    error = message = ''
    total = ids.length
    result = {}
    try {
      const end = await api.seriesMatch(ids, (ev) => {
        if (ev.id) result[ev.id] = { ok: !!ev.ok, series: ev.series, error: ev.error }
      })
      const n = end.matched ?? 0
      const failed = Object.values(result).filter((r) => !r.ok).length
      const none = Object.values(result).filter((r) => r.ok && !r.series).length
      message = `Found a series for ${n} ${n === 1 ? 'book' : 'books'}${none ? `; Audible lists none for ${none}` : ''}${failed ? `; ${failed} failed` : ''}.`
    } catch (e) {
      error = (e as Error).message
    } finally {
      busy = false
    }
  }
</script>

<Sheet {onClose} labelledby="series-title" class="flex max-h-[92dvh] max-w-3xl flex-col pb-[env(safe-area-inset-bottom)] sm:pb-0">
  <header class="flex items-start gap-3 border-b border-subtle p-5">
    <div class="min-w-0 flex-1">
      <h2 id="series-title" class="text-lg font-semibold">Match Missing Series</h2>
      <p class="mt-1 text-sm text-ink-2">
        Books in Audiobookshelf with no series. Standalone books are here too; Audible lists no series for them, so they stay as they are.
      </p>
    </div>
    <button class="-mt-1 -mr-2 flex size-9 shrink-0 items-center justify-center rounded-lg text-2xl leading-none text-ink-3 hover:bg-elevated hover:text-ink" onclick={onClose} aria-label="Close">×</button>
  </header>

  <div class="min-h-0 flex-1 overflow-y-auto p-5">
    {#if error}<p in:rise={{ y: 4, duration: 200 }} class="mb-4 rounded-lg bg-bad/10 px-3 py-2 text-sm text-bad" role="alert">{error}</p>{/if}
    {#if message}<p in:rise={{ y: 4, duration: 200 }} class="mb-4 rounded-lg bg-elevated px-3 py-2 text-sm text-ink-2" role="status">{message}</p>{/if}

    {#if !books && !error}
      <div class="flex items-center gap-3 py-6 text-sm text-ink-2" aria-busy="true">
        <span class="size-4 animate-spin rounded-full border-2 border-subtle border-t-amber-brand"></span>
        Reading Audiobookshelf…
      </div>
    {:else if books && !books.length}
      <p class="py-6 text-center text-sm text-ink-2">Every book has a series.</p>
    {:else if books}
      <label class="mb-3 flex items-center gap-3 text-sm text-ink-2">
        <input type="checkbox" class="size-4 accent-amber-brand" checked={all} disabled={busy} onchange={toggleAll} />
        Select All <span class="num text-ink-3">{count} of {usable.length}</span>
      </label>
      <ul class="space-y-2">
        {#each books as b (b.id)}
          {@const res = result[b.id]}
          <li>
            <label
              class="flex gap-3 rounded-lg border p-3 transition-colors {res?.series ? 'border-ok/40 bg-ok/5' : res && !res.ok ? 'border-bad/40 bg-bad/5' : 'border-subtle bg-elevated/40'} {res?.series ? '' : 'cursor-pointer'}"
            >
              {#if res?.series}
                <svg viewBox="0 0 24 24" class="check-draw mt-0.5 size-4 shrink-0 text-ok" aria-label="Matched"><path d="M5 12.5l4.5 4.5L19 7.5" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round" /></svg>
              {:else if busy && picked[b.id] && !res}
                <span class="mt-0.5 size-4 shrink-0 animate-spin rounded-full border-2 border-subtle border-t-amber-brand" aria-label="Waiting"></span>
              {:else}
                <input type="checkbox" class="mt-0.5 size-4 shrink-0 accent-amber-brand" disabled={busy} bind:checked={picked[b.id]} />
              {/if}
              <span class="min-w-0 flex-1 text-sm">
                <span class="flex items-baseline gap-2">
                  <span class="min-w-0 flex-1 font-medium">{b.title}</span>
                  {#if res?.series}<span class="pill shrink-0 text-ok">Matched</span>{:else if res?.ok}<span class="pill shrink-0 text-ink-3">No Series</span>{:else if res}<span class="pill shrink-0 text-bad">Failed</span>{/if}
                </span>
                <span class="mt-0.5 block text-xs text-ink-3">{b.author}</span>
                {#if res?.series}<span class="mt-1 block text-xs text-ok">{res.series}</span>{/if}
                {#if res?.error}<span class="mt-1 block text-xs text-bad">{res.error}</span>{/if}
              </span>
            </label>
          </li>
        {/each}
      </ul>
    {/if}
  </div>

  {#if books?.length}
    <footer class="flex flex-wrap items-center gap-3 border-t border-subtle p-4">
      <p class="min-w-0 flex-1 text-xs text-ink-3" aria-live="polite">
        {busy ? `Matched ${doneCount} of ${total}…` : doneCount ? '' : 'About a second a book. Only empty fields change.'}
      </p>
      {#if doneCount && !busy}<button class="btn-secondary" onclick={load}>Check Again</button>{/if}
      <button class="btn-secondary" onclick={onClose}>Close</button>
      {#if count > 0 || busy}
        <button class="btn-primary" disabled={busy || count === 0} onclick={apply}>{busy ? 'Matching…' : `Quick Match ${count}`}</button>
      {/if}
    </footer>
  {/if}
</Sheet>
