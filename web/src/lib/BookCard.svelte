<!-- One search result: 1:1 cover, status pill, title (2 lines), author, narrator, runtime. -->
<script lang="ts">
  import { runtime, type SearchResult } from './api'
  import Cover from './Cover.svelte'

  let { book }: { book: SearchResult } = $props()

  const series = $derived(book.series?.[0])
  const seriesFull = $derived(series ? `${series.name}${series.sequence ? `, Book ${series.sequence}` : ''}` : '')
  const seriesShort = $derived(series?.sequence ? `Book ${series.sequence}` : (series?.name ?? ''))
  const pill = $derived(
    book.status === 'available'
      ? { text: 'In Library', cls: 'text-ok' }
      : book.status === 'other-version'
        ? { text: 'Other Version', cls: 'text-ink-2' }
        : book.status === 'downloading'
        ? { text: 'Downloading', cls: 'text-amber-brand' }
        : book.status === 'requested'
          ? { text: 'Requested', cls: 'text-warn' }
          : null,
  )
</script>

<article class="book card flex h-full w-full flex-col overflow-hidden">
  <Cover url={book.coverUrl} class="w-full rounded-t-lg">
    {#if pill}{#key pill.text}<span class="pill pop-in absolute top-2 right-2 bg-canvas/85 {pill.cls}">{pill.text}</span>{/key}{/if}
  </Cover>
  <div class="flex flex-1 flex-col gap-1 p-3">
    <h3 class="title text-[0.9375rem] leading-snug font-semibold text-ink" title={book.title}>{book.title}</h3>
    <p class="truncate text-[0.8125rem] text-ink-2">{book.authors.join(', ')}</p>
    {#if book.narrators.length}
      <p class="truncate text-[0.8125rem] text-ink-3">Read by {book.narrators.join(', ')}</p>
    {/if}
    <div class="mt-auto flex items-center gap-1.5 pt-2 text-xs text-ink-3">
      {#if book.runtimeMin}<span class="num shrink-0 whitespace-nowrap">{runtime(book.runtimeMin)}</span>{/if}
      {#if seriesShort}
        {#if book.runtimeMin}<span aria-hidden="true">·</span>{/if}
        <span class="truncate" title={seriesFull}>{seriesShort}</span>
      {/if}
    </div>
  </div>
</article>

<style>
  .book {
    transition: border-color 120ms;
  }
  :global(button:hover) > .book,
  :global(button:focus-visible) > .book {
    border-color: var(--accent-primary);
  }
  .title {
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }
</style>
