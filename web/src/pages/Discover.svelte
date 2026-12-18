<script lang="ts">
  import { api, type SearchResult } from '../lib/api'
  import BookCard from '../lib/BookCard.svelte'
  import BookPanel from '../lib/BookPanel.svelte'
  import Shelf from '../lib/Shelf.svelte'
  import { launch } from '../lib/motion'
  import type { DiscoverShelf } from '../lib/api'

  let { admin = false }: { admin?: boolean } = $props()
  let open = $state<SearchResult | null>(null)

  const params = new URLSearchParams(location.hash.split('?')[1] ?? '')
  const initial = params.get('q') ?? ''

  // Recommendation rows, shown while nothing is being searched.
  let shelves = $state<DiscoverShelf[] | null>(null)
  let shelfError = $state('')
  $effect(() => {
    api
      .discover()
      .then((r) => (shelves = r.shelves))
      .catch((e) => {
        shelves = []
        shelfError = (e as Error).message
      })
  })

  // A book someone asked for leaves the shelves (animated, in Shelf): the one
  // you requested when you close its panel, others as they happen.
  const asked = (b: SearchResult) => b.status !== 'none'
  function prune() {
    if (!shelves) return
    shelves = shelves
      .map((sh) => ({ ...sh, items: sh.items.filter((b) => !asked(b) || b.asin === open?.asin) }))
      .filter((sh) => sh.items.length > 0)
  }
  // While the page is open, check every 30 s for books requested or added
  // elsewhere. New suggestions wait for the next visit, so rows don't jump.
  $effect(() => {
    const t = setInterval(async () => {
      if (!shelves || document.hidden || query.trim()) return
      try {
        const fresh = new Map((await api.discover()).shelves.map((sh) => [sh.id, new Set(sh.items.map((b) => b.asin))]))
        shelves = shelves.map((sh) => ({
          ...sh,
          items: sh.items.filter((b) => b.asin === open?.asin || fresh.get(sh.id)?.has(b.asin)),
        }))
        prune()
      } catch {}
    }, 30000)
    return () => clearInterval(t)
  })

  // Books just requested (one, or every missing book in a series) leave the
  // shelves when the panel closes, and show Requested if they're still on screen.
  function markRequested(updated: SearchResult[]) {
    if (!updated.length) return
    const by = new Map(updated.map((b) => [b.asin.toUpperCase(), b]))
    const apply = (b: SearchResult): SearchResult => {
      const u = by.get(b.asin.toUpperCase())
      return u ? { ...b, status: u.status, requestId: u.requestId ?? b.requestId } : b
    }
    results = results.map(apply)
    if (shelves) shelves = shelves.map((sh) => ({ ...sh, items: sh.items.map(apply) }))
    if (open) open = apply(open)
  }

  // #/discover?asin=… (a link from another app) opens that book.
  const linked = params.get('asin')
  if (linked) {
    api
      .search(linked)
      .then((r) => (open = r.results.find((b) => b.asin.toUpperCase() === linked.toUpperCase()) ?? r.results[0] ?? null))
      .catch(() => {})
  }
  let query = $state(initial)
  let results = $state<SearchResult[]>([])
  let loading = $state(false)
  let error = $state('')
  let searched = $state('')

  let controller: AbortController | undefined
  let timer: ReturnType<typeof setTimeout> | undefined

  async function run(q: string) {
    q = q.trim()
    controller?.abort()
    if (!q) {
      results = []
      searched = ''
      error = ''
      return
    }
    controller = new AbortController()
    loading = true
    error = ''
    try {
      const r = await api.search(q, controller.signal)
      results = r.results
      searched = q
      history.replaceState(null, '', `#/discover?q=${encodeURIComponent(q)}`)
    } catch (e) {
      if ((e as Error).name === 'AbortError') return
      error = (e as Error).message
    } finally {
      loading = false
    }
  }

  // Search as you type, after a short pause.
  $effect(() => {
    const q = query
    clearTimeout(timer)
    timer = setTimeout(() => run(q), 350)
    return () => clearTimeout(timer)
  })
</script>

<form
  class="mb-6"
  role="search"
  onsubmit={(e) => {
    e.preventDefault()
    clearTimeout(timer)
    run(query)
  }}
>
  <label class="relative block">
    <span class="sr-only">Search audiobooks</span>
    <svg viewBox="0 0 24 24" class="pointer-events-none absolute top-1/2 left-3.5 size-5 -translate-y-1/2 fill-ink-3" aria-hidden="true">
      <path d="M11 4a7 7 0 1 0 4.2 12.6l4.1 4.1 1.4-1.4-4.1-4.1A7 7 0 0 0 11 4Zm0 2a5 5 0 1 1 0 10 5 5 0 0 1 0-10Z" />
    </svg>
    <input
      bind:value={query}
      type="search"
      placeholder="Search titles, authors, narrators…"
      title="Title, author, narrator, series or Audible ID"
      autocomplete="off"
      class="input input-lg pl-11"
    />
  </label>
</form>

{#if error}
  <p class="card border-bad/40 p-4 text-sm text-bad">{error}</p>
{:else if loading && !results.length}
  <div class="grid grid-cols-2 gap-4 sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-6" aria-busy="true">
    {#each Array(12) as _}
      <div class="card overflow-hidden">
        <div class="aspect-square skeleton"></div>
        <div class="space-y-2 p-3">
          <div class="h-3.5 w-4/5 skeleton rounded"></div>
          <div class="h-3 w-1/2 skeleton rounded"></div>
        </div>
      </div>
    {/each}
  </div>
{:else if results.length}
  <div class="stagger grid grid-cols-2 gap-4 transition-opacity sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-6" class:opacity-60={loading}>
    {#each results as book, i (book.asin)}
      <button
        class="lift flex rounded-lg text-left"
        style:--i={i}
        onclick={(e) => {
          launch(e)
          open = book
        }}
        aria-label="Open {book.title}"
      >
        <BookCard {book} />
      </button>
    {/each}
  </div>
{:else if searched}
  <div class="card px-6 py-12 text-center text-sm text-ink-2">No audiobooks found for “{searched}”. Try the author's name or fewer words.</div>
{:else if shelves === null}
  <div class="space-y-8" aria-busy="true" aria-label="Loading recommendations">
    {#each Array(3) as _}
      <div>
        <div class="mb-3 h-5 w-56 skeleton rounded"></div>
        <div class="flex gap-3 overflow-hidden">
          {#each Array(8) as _}
            <div class="card w-36 shrink-0 overflow-hidden sm:w-40 lg:w-44"><div class="aspect-square skeleton"></div><div class="h-20"></div></div>
          {/each}
        </div>
      </div>
    {/each}
  </div>
{:else if shelves.length}
  <div class="space-y-8">
    {#each shelves as shelf (shelf.id)}
      <Shelf {shelf} onOpen={(b) => (open = b)} />
    {/each}
  </div>
{:else}
  <div class="card flex flex-col items-center gap-3 px-6 py-12 text-center">
    <img src="/logo-64.png" alt="" class="size-14 opacity-90" />
    <p class="max-w-sm text-sm text-ink-2">Search Audible's catalog. Books you already own are marked <span class="font-semibold text-ok">In Library</span>, whichever edition you have.</p>
    {#if shelfError}<p class="text-xs text-ink-3">Recommendations aren't available right now: {shelfError}</p>{/if}
  </div>
{/if}

{#if open}
  <BookPanel
    book={open}
    {admin}
    onOpen={(b) => (open = b)}
    onRequested={markRequested}
    onClose={() => {
      open = null
      prune()
    }}
    onChanged={(st) => {
      const asin = open?.asin
      results = results.map((b) => (b.asin === asin ? { ...b, status: st } : b))
      if (shelves) shelves = shelves.map((sh) => ({ ...sh, items: sh.items.map((b) => (b.asin === asin ? { ...b, status: st } : b)) }))
    }}
  />
{/if}
