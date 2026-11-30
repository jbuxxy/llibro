<!-- Fix Match: pick the Audible edition a library copy really is. Results
     whose length fits the copy's audio are marked, so the right recording is
     easy to spot. -->
<script lang="ts">
  import { ask } from './ask.svelte'
  import { untrack } from 'svelte'
  import { api, runtime, type SearchResult, type Version } from './api'
  import Cover from './Cover.svelte'

  let { version, start, onDone, onCancel }: { version: Version; start: string; onDone: (msg: string) => void; onCancel: () => void } = $props()

  let query = $state(untrack(() => start))
  let results = $state<SearchResult[] | null>(null)
  let searching = $state(false)
  let saving = $state('')
  let error = $state('')

  // Same tolerance as the automatic match: 3% or 10 minutes.
  const fits = (r: SearchResult) => {
    if (!version.seconds || !r.runtimeMin) return false
    const want = r.runtimeMin * 60
    return Math.abs(want - version.seconds) <= Math.max(want * 0.03, 600)
  }
  const sorted = $derived(results ? [...results].sort((a, b) => Number(fits(b)) - Number(fits(a))) : [])

  async function search(e?: SubmitEvent) {
    e?.preventDefault()
    if (!query.trim()) return
    searching = true
    error = ''
    try {
      results = (await api.search(query.trim())).results
    } catch (err) {
      error = (err as Error).message
    } finally {
      searching = false
    }
  }

  async function choose(r: SearchResult) {
    if (!(await ask(`Make this copy “${r.title}”${r.narrators.length ? `, read by ${r.narrators.join(', ')}` : ''} (${r.asin})?`))) return
    saving = r.asin
    error = ''
    try {
      await api.fixMatch(version.folder!, r.asin)
      onDone(`Matched to ${r.title}${r.narrators[0] ? `, read by ${r.narrators[0]}` : ''}. The library updates in a moment.`)
    } catch (err) {
      error = (err as Error).message
    } finally {
      saving = ''
    }
  }

  $effect(() => {
    untrack(() => search())
  })
</script>

<div class="mt-2 rounded-lg border border-subtle bg-canvas p-3">
  <form class="flex gap-2" onsubmit={search}>
    <input bind:value={query} class="input input-sm" placeholder="Title and author, or an Audible ID" aria-label="Search Audible" />
    <button class="btn-secondary btn-sm shrink-0" disabled={searching}>{searching ? 'Searching…' : 'Search'}</button>
    <button type="button" class="btn-secondary btn-sm shrink-0" onclick={onCancel}>Cancel</button>
  </form>
  {#if version.seconds}
    <p class="mt-2 text-xs text-ink-3">This copy is <span class="num">{runtime(Math.round(version.seconds / 60))}</span> long. Editions that fit are marked and listed first.</p>
  {/if}
  {#if error}<p class="mt-2 text-sm text-bad" role="alert">{error}</p>{/if}
  {#if results && !results.length}<p class="mt-2 text-sm text-ink-2">Nothing found. Try fewer words or the Audible ID.</p>{/if}
  {#if sorted.length}
    <ul class="mt-2 max-h-80 divide-y divide-subtle overflow-y-auto">
      {#each sorted as r (r.asin)}
        <li class="flex items-center gap-3 py-2">
          <Cover url={r.coverUrl} size={252} class="size-12 shrink-0 rounded border border-subtle" />
          <div class="min-w-0 flex-1 text-sm">
            <div class="truncate font-medium">{r.title}</div>
            <div class="truncate text-xs text-ink-2">{r.authors.join(', ')}{r.narrators.length ? ` · read by ${r.narrators.join(', ')}` : ''}</div>
            <div class="text-xs text-ink-3">
              <span class="num">{runtime(r.runtimeMin)} · {r.asin}</span>
              {#if fits(r)}<span class="pill ml-1 bg-ok/15 text-ok">Fits</span>{/if}
            </div>
          </div>
          <button class="btn-secondary btn-sm shrink-0" disabled={!!saving} onclick={() => choose(r)}>{saving === r.asin ? 'Saving…' : 'Use This'}</button>
        </li>
      {/each}
    </ul>
  {/if}
</div>
