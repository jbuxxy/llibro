<!-- One recommendation row on Discover: a title, a line of why, and covers
     that scroll sideways (arrows on wider screens). -->
<script lang="ts">
  import type { DiscoverShelf, SearchResult } from './api'
  import BookCard from './BookCard.svelte'
  import { collapse, launch } from './motion'

  let { shelf, onOpen }: { shelf: DiscoverShelf; onOpen: (b: SearchResult) => void } = $props()

  let row: HTMLElement | undefined = $state()
  let atStart = $state(true)
  let atEnd = $state(false)

  function edges() {
    if (!row) return
    atStart = row.scrollLeft < 8
    atEnd = row.scrollLeft + row.clientWidth > row.scrollWidth - 8
  }
  $effect(() => {
    shelf
    edges()
    const t = setTimeout(edges, 500) // after a book has animated out
    return () => clearTimeout(t)
  })
  function page(dir: number) {
    row?.scrollBy({ left: dir * row.clientWidth * 0.85, behavior: 'smooth' })
  }
</script>

<section class="group/shelf" aria-labelledby="shelf-{shelf.id}">
  <div class="mb-3 flex items-end gap-3">
    <div class="min-w-0 flex-1">
      <h2 id="shelf-{shelf.id}" class="shelf-title truncate">{shelf.title}</h2>
      {#if shelf.subtitle}<p class="mt-0.5 truncate text-xs text-ink-3">{shelf.subtitle}</p>{/if}
    </div>
    <div class="hidden shrink-0 gap-1 sm:flex">
      <button class="arrow" disabled={atStart} onclick={() => page(-1)} aria-label="Scroll {shelf.title} Back">
        <svg viewBox="0 0 24 24" class="size-5 fill-current" aria-hidden="true"><path d="m15 6-6 6 6 6 1.4-1.4-4.6-4.6 4.6-4.6z" /></svg>
      </button>
      <button class="arrow" disabled={atEnd} onclick={() => page(1)} aria-label="Scroll {shelf.title} Forward">
        <svg viewBox="0 0 24 24" class="size-5 fill-current" aria-hidden="true"><path d="m9 6 6 6-6 6-1.4-1.4 4.6-4.6-4.6-4.6z" /></svg>
      </button>
    </div>
  </div>
  <div bind:this={row} onscroll={edges} class="row stagger -mx-4 flex snap-x snap-mandatory gap-3 overflow-x-auto scroll-px-4 px-4 pb-2 md:-mx-8 md:scroll-px-8 md:px-8">
    {#each shelf.items as book, i (book.asin)}
      <button class="lift flex w-36 shrink-0 snap-start rounded-lg text-left sm:w-40 lg:w-44"
        style:--i={i}
        out:collapse={{ axis: 'x' }}
        onclick={(e) => {
          launch(e)
          onOpen(book)
        }} aria-label="Open {book.title}">
        <BookCard {book} />
      </button>
    {/each}
  </div>
</section>

<style>
  .row {
    scrollbar-width: none;
  }
  .row::-webkit-scrollbar {
    display: none;
  }
  .arrow {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 2rem;
    height: 2rem;
    border-radius: 0.5rem;
    border: 1px solid var(--border-subtle);
    color: var(--text-secondary);
  }
  .arrow:hover:not(:disabled) {
    color: var(--text-primary);
    border-color: var(--accent-primary);
  }
  .arrow:disabled {
    opacity: 0.35;
  }
</style>
