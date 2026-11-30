<!-- The other books in a series, in order, each tagged: In Library, Requested,
     Downloading or Missing. The current book is marked. Tapping one hands it
     to onPick. -->
<script lang="ts">
  import { api, type SearchResult } from './api'
  import Cover from './Cover.svelte'
  import { rise } from './motion'

  let { seriesAsin, name, current, onPick }: { seriesAsin: string; name: string; current?: string; onPick: (b: SearchResult) => void } = $props()

  let books = $state<SearchResult[]>([])
  // Through $derived: `current={book.asin}` is read via the parent's book
  // object, which the Library's polling replaces every few seconds; a
  // derived only changes when the value does, so the row isn't refetched
  // (and blanked) on every poll.
  const asin = $derived(seriesAsin)
  const on = $derived(current)
  $effect(() => {
    books = []
    const c = new AbortController()
    api
      .series(asin, c.signal, on)
      .then((r) => (books = r.books))
      .catch(() => {})
    return () => c.abort()
  })

  const seq = (b: SearchResult) => b.series?.find((s) => s.asin === seriesAsin)?.sequence ?? ''
  const tag: Record<SearchResult['status'], { text: string; cls: string }> = {
    available: { text: 'In Library', cls: 'bg-ok/15 text-ok' },
    'other-version': { text: 'In Library', cls: 'bg-ok/15 text-ok' },
    downloading: { text: 'Downloading', cls: 'bg-amber-soft text-amber-brand' },
    requested: { text: 'Requested', cls: 'bg-amber-soft text-amber-brand' },
    none: { text: 'Missing', cls: 'bg-elevated text-ink-3' },
  }
  const have = $derived(books.filter((b) => b.status === 'available' || b.status === 'other-version').length)
</script>

{#if books.length > 1}
  <section in:rise={{ y: 4, duration: 200 }} class="border-t border-subtle py-4">
    <h3 class="mb-2 px-5 text-sm font-semibold">
      {name}
      <span class="font-normal text-ink-3">· {have} of {books.length} in your library</span>
    </h3>
    <!-- pt-1: a scrolling row clips what sticks out, like the current book's ring. -->
    <ul class="flex gap-3 overflow-x-auto px-5 pt-1 pb-1">
      {#each books as b (b.asin)}
        {@const me = current && b.asin.toUpperCase() === current.toUpperCase()}
        <li class="w-24 shrink-0">
          <button
            class="group block w-full text-left"
            disabled={!!me}
            aria-current={me ? 'true' : undefined}
            aria-label="{b.title}{seq(b) ? `, Book ${seq(b)}` : ''}: {tag[b.status].text}"
            onclick={() => onPick(b)}
          >
            <Cover url={b.coverUrl} class="w-24 rounded-md transition-opacity {me ? 'ring-2 ring-amber-brand' : 'group-hover:opacity-80'} {b.status === 'none' ? 'opacity-60' : ''}" />
            <p class="mt-1.5 text-xs text-ink-3">{seq(b) ? `Book ${seq(b)}` : ' '}</p>
            <p class="line-clamp-2 text-xs font-medium text-ink">{b.title}</p>
            <span class="pill mt-1 text-[10px] {tag[b.status].cls}">{me ? 'This Book' : tag[b.status].text}</span>
          </button>
        </li>
      {/each}
    </ul>
  </section>
{/if}
