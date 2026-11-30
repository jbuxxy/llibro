<!-- The home page: every book in the library or requested, like Radarr's
     movie list. Three views: Books, Authors (with photos) and Series; an
     author or series opens to its books in reading order. -->
<script lang="ts">
  import { untrack } from 'svelte'
  import { api, type LibraryBook } from '../lib/api'
  import { badge, isActive, progress } from '../lib/status'
  import Cover from '../lib/Cover.svelte'
  import LibraryPanel from '../lib/LibraryPanel.svelte'
  import Sheet from '../lib/Sheet.svelte'
  import { collapse, countTo, launch, rise, thumb } from '../lib/motion'

  let { admin }: { admin: boolean } = $props()

  let books = $state<LibraryBook[] | null>(null)
  let photos = $state<Record<string, string>>({})
  let broken = $state<Record<string, boolean>>({}) // author photos that didn't load: initials instead
  let error = $state('')
  let open = $state<number | null>(null)
  let sheet = $state(false)

  // View and selection live in the address (#/library?view=authors&a=…), so
  // Back returns from an author or series.
  type View = 'books' | 'authors' | 'series'
  const params = () => new URLSearchParams(location.hash.split('?')[1] ?? '')
  const viewFromHash = (): View => {
    const v = params().get('view')
    return v === 'authors' || v === 'series' ? v : 'books'
  }
  let view = $state<View>(viewFromHash())
  let author = $state(params().get('a') ?? '')
  let series = $state(params().get('s') ?? '')
  function go(v: View, a = '', s = '') {
    const q = new URLSearchParams()
    if (v !== 'books') q.set('view', v)
    if (a) q.set('a', a)
    if (s) q.set('s', s)
    location.hash = '#/library' + (q.size ? '?' + q : '')
  }
  $effect(() => {
    const on = () => {
      view = viewFromHash()
      author = params().get('a') ?? ''
      series = params().get('s') ?? ''
      query = ''
    }
    addEventListener('hashchange', on)
    return () => removeEventListener('hashchange', on)
  })

  type Filter = 'all' | 'library' | 'wanted' | 'failed' | 'decide'
  type Sort = 'title' | 'author' | 'added'
  const saved = (k: string, d: string) => {
    try {
      return localStorage.getItem(k) ?? d
    } catch {
      return d
    }
  }
  let filter = $state<Filter>(saved('llibro.library.filter', 'all') as Filter)
  let sort = $state<Sort>(saved('llibro.library.sort', 'title') as Sort)
  let query = $state('')
  $effect(() => {
    try {
      localStorage.setItem('llibro.library.filter', filter)
      localStorage.setItem('llibro.library.sort', sort)
    } catch {}
  })

  // Books that came into the library while the page was open: a brief green ring.
  let arrived = $state<Record<number, boolean>>({})
  async function load() {
    try {
      // Untracked: load() runs inside the page's effect, and reading books
      // there made every reload start the next one.
      const was = new Map(untrack(() => books ?? []).map((b) => [b.id, b.inLibrary]))
      books = (await api.libraryBooks()).books
      for (const b of books) {
        if (was.get(b.id) === false && b.inLibrary) {
          arrived[b.id] = true
          setTimeout(() => delete arrived[b.id], 1400)
        }
      }
      error = ''
    } catch (e) {
      // Llibro briefly unreachable (restarting after an update, a network
      // blip): try again shortly. With books already on screen, say nothing;
      // the error only shows when there's nothing to show yet.
      if (!books) error = (e as Error).message
      clearTimeout(retry)
      retry = setTimeout(load, 5000)
    }
  }
  let retry: ReturnType<typeof setTimeout> | undefined

  $effect(() => {
    load()
    api.authorImages().then((r) => (photos = r.images)).catch(() => {})
    // Keep download progress moving while anything is in flight.
    const t = setInterval(() => {
      if (books?.some((b) => b.requests.some((q) => isActive(q) && q.status !== 'pending' && q.status !== 'waiting'))) load()
    }, 5000)
    return () => {
      clearInterval(t)
      clearTimeout(retry)
    }
  })

  const key = (s: string) => s.trim().toLowerCase().split(/\s+/).join(' ')
  const lastName = (s: string) => s.trim().split(/\s+/).at(-1) ?? s
  const noArticle = (s: string) => s.replace(/^(the|a|an) /i, '')
  const seq = (b: LibraryBook) => parseFloat(b.seriesSeq ?? '') || 9999
  const matches = (b: LibraryBook, q: string) => !q || `${b.title} ${b.author} ${b.series ?? ''}`.toLowerCase().includes(q)
  const q = $derived(query.trim().toLowerCase())

  // Books view
  const wanted = (b: LibraryBook) => !b.inLibrary && (isActive(b.request) || !b.request)
  const failed = (b: LibraryBook) => !b.inLibrary && b.request?.status === 'failed'
  const counts = $derived({
    all: books?.length ?? 0,
    library: books?.filter((b) => b.inLibrary).length ?? 0,
    wanted: books?.filter(wanted).length ?? 0,
    failed: books?.filter(failed).length ?? 0,
    decide: books?.filter((b) => b.decisions.length).length ?? 0,
  })
  const filters: { id: Filter; label: string }[] = [
    { id: 'all', label: 'All' },
    { id: 'library', label: 'In Library' },
    { id: 'wanted', label: 'Wanted' },
    { id: 'failed', label: 'Failed' },
    { id: 'decide', label: 'Needs Decision' },
  ]
  const sorts: { id: Sort; label: string }[] = [
    { id: 'title', label: 'Title' },
    { id: 'author', label: 'Author' },
    { id: 'added', label: 'Recently Added' },
  ]
  // How many settings differ from the default, for the Filter button's badge.
  const active = $derived(view === 'books' ? Number(filter !== 'all') + Number(sort !== 'title') : 0)
  const shownBooks = $derived.by(() => {
    if (!books) return []
    const list = books.filter((b) => {
      if (filter === 'library' && !b.inLibrary) return false
      if (filter === 'wanted' && !wanted(b)) return false
      if (filter === 'failed' && !failed(b)) return false
      if (filter === 'decide' && !b.decisions.length) return false
      return matches(b, q)
    })
    if (sort === 'added') {
      const t = (b: LibraryBook) => (b.request?.createdAt ? b.request.createdAt * 1000 : Date.parse(b.addedAt))
      return firstDeciding(list.sort((a, b) => t(b) - t(a)))
    }
    const k = (b: LibraryBook) => (sort === 'author' ? `${lastName(b.author)} ${b.author}\u0000${b.series ?? noArticle(b.title)}\u0000${String(seq(b)).padStart(5, '0')}` : noArticle(b.title))
    return firstDeciding(list.sort((a, b) => k(a).localeCompare(k(b), undefined, { numeric: true, sensitivity: 'base' })))
  })
  // Books waiting on a keep-or-delete answer come first in any order, and
  // get a bar above everything that opens each one.
  const deciding = $derived((books ?? []).filter((b) => b.decisions.length))
  const firstDeciding = (list: LibraryBook[]) => list.sort((a, b) => Number(!!b.decisions.length) - Number(!!a.decisions.length))

  // Authors view
  const authors = $derived.by(() => {
    const m = new Map<string, { name: string; books: LibraryBook[] }>()
    for (const b of books ?? []) {
      if (!b.author) continue
      const k = key(b.author)
      if (!m.has(k)) m.set(k, { name: b.author, books: [] })
      m.get(k)!.books.push(b)
    }
    return [...m.entries()]
      .map(([k, v]) => ({ key: k, ...v, photo: photos[k], have: v.books.filter((b) => b.inLibrary).length }))
      .filter((a) => !q || a.name.toLowerCase().includes(q))
      .sort((a, b) => lastName(a.name).localeCompare(lastName(b.name)) || a.name.localeCompare(b.name))
  })

  // Series view
  const seriesList = $derived.by(() => {
    const m = new Map<string, { name: string; author: string; books: LibraryBook[] }>()
    for (const b of books ?? []) {
      if (!b.series) continue
      const k = key(b.series)
      if (!m.has(k)) m.set(k, { name: b.series, author: b.author, books: [] })
      m.get(k)!.books.push(b)
    }
    return [...m.entries()]
      .map(([k, v]) => ({ key: k, ...v, books: v.books.sort((a, b) => seq(a) - seq(b)), have: v.books.filter((b) => b.inLibrary).length }))
      .filter((s) => !q || `${s.name} ${s.author}`.toLowerCase().includes(q))
      .sort((a, b) => noArticle(a.name).localeCompare(noArticle(b.name)))
  })

  // An author or series, opened
  const authorBooks = $derived(
    (books ?? [])
      .filter((b) => key(b.author) === author && matches(b, q))
      .sort((a, b) => `${a.series ?? '~'}\u0000${String(seq(a)).padStart(5, '0')}\u0000${noArticle(a.title)}`.localeCompare(`${b.series ?? '~'}\u0000${String(seq(b)).padStart(5, '0')}\u0000${noArticle(b.title)}`, undefined, { numeric: true })),
  )
  const seriesBooks = $derived((books ?? []).filter((b) => b.series && key(b.series) === series && matches(b, q)).sort((a, b) => seq(a) - seq(b)))
  const openAuthor = $derived(authors.find((a) => a.key === author) ?? (author ? { key: author, name: authorBooks[0]?.author ?? author, photo: photos[author], books: authorBooks, have: authorBooks.filter((b) => b.inLibrary).length } : null))
  const openSeries = $derived(seriesList.find((s) => s.key === series) ?? null)

  const current = $derived(books?.find((b) => b.id === open) ?? null)
  const initials = (n: string) => n.split(/\s+/).filter(Boolean).slice(0, 2).map((w) => w[0]).join('').toUpperCase()
  const placeholder = $derived(view === 'authors' && !author ? 'Find an Author' : view === 'series' && !series ? 'Find a Series' : 'Filter Books')
</script>

{#snippet grid(list: LibraryBook[], showSeq = false)}
  <div class="stagger grid grid-cols-2 gap-4 sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-6">
    {#each list as b, i (b.id)}
      {@const pill = badge(b)}
      {@const pct = progress(b.requests.find((x) => x.status === 'downloading') ?? b.request)}
      <button
        class="lift group flex rounded-lg text-left"
        style:--i={i}
        onclick={(e) => {
          launch(e)
          open = b.id
        }}
        aria-label="Open {b.title}"
      >
        <article class="card flex h-full w-full flex-col overflow-hidden transition-colors group-hover:border-amber-brand group-focus-visible:border-amber-brand" class:arrived={arrived[b.id]}>
          <Cover url={b.coverUrl} class="w-full rounded-t-lg {b.inLibrary || isActive(b.request) ? '' : 'opacity-60'}">
            <!-- Every book here is in the library: only other states get a pill. -->
            {#if pill.text !== 'In Library'}
              <!-- Pops when the state changes (not when a percentage ticks). -->
              {#key pill.text.replace(/\s*\d+%$/, '')}
                <span class="pill pop-in absolute top-2 right-2 bg-canvas/85 {pill.tone.split(' ')[0]}">{pill.text}</span>
              {/key}
            {/if}
            {#if b.versions.length > 1}
              <span class="pill absolute bottom-2 left-2 bg-canvas/85 text-ink" title="{b.versions.length} versions in your library">{b.versions.length} Versions</span>
            {:else if showSeq && b.seriesSeq}
              <span class="pill absolute bottom-2 left-2 bg-canvas/85 text-ink">Book {b.seriesSeq}</span>
            {/if}
            {#if pct !== null}
              <div class="absolute inset-x-0 bottom-0 h-[3px] bg-canvas/70"><div class="bar-live h-full bg-amber-brand" style:width="{pct}%"></div></div>
            {/if}
          </Cover>
          <div class="flex flex-1 flex-col gap-1 p-3">
            <h3 class="title text-[0.9375rem] leading-snug font-semibold" title={b.title}>{b.title}</h3>
            <p class="truncate text-[0.8125rem] text-ink-2">{b.author}</p>
            {#if b.series && !showSeq}
              <p class="mt-auto truncate pt-1 text-xs text-ink-3" title="{b.series}{b.seriesSeq ? `, Book ${b.seriesSeq}` : ''}">
                {b.series}{b.seriesSeq ? ` · ${b.seriesSeq}` : ''}
              </p>
            {/if}
          </div>
        </article>
      </button>
    {/each}
  </div>
{/snippet}

{#snippet back(label: string, to: View)}
  <button class="btn-text mb-4 inline-flex items-center gap-1" onclick={() => go(to)}>
    <svg viewBox="0 0 24 24" class="size-4 fill-current" aria-hidden="true"><path d="m15 6-6 6 6 6 1.4-1.4-4.6-4.6 4.6-4.6z" /></svg>
    {label}
  </button>
{/snippet}

{#if error}<p class="card mb-4 border-bad/40 p-3 text-sm text-bad" role="alert">{error}</p>{/if}

{#snippet viewPicker()}
  <div class="segmented" role="group" aria-label="View" use:thumb>
    <button aria-pressed={view === 'books'} onclick={() => go('books')}>Books</button>
    <button aria-pressed={view === 'authors'} onclick={() => go('authors')}>Authors</button>
    <button aria-pressed={view === 'series'} onclick={() => go('series')}>Series</button>
  </div>
{/snippet}
{#snippet showPicker()}
  <div class="segmented" role="group" aria-label="Show" use:thumb>
    {#each filters as f}
      {#if (f.id !== 'failed' && f.id !== 'decide') || counts[f.id]}
        <button aria-pressed={filter === f.id} onclick={() => (filter = f.id)}>{f.label} <span class="num opacity-70" use:countTo={counts[f.id]}></span></button>
      {/if}
    {/each}
  </div>
{/snippet}

{#if deciding.length}
  <section in:rise={{ y: 6, duration: 240 }} class="card mb-5 border-amber-brand/50 p-3" aria-label="Books needing a decision">
    <p class="mb-2.5 px-1 text-sm font-medium text-amber-brand">
      {deciding.length === 1 ? 'A Book Needs a Decision' : `${deciding.length} Books Need a Decision`}
      <span class="font-normal text-ink-3">· Keep or delete a copy</span>
    </p>
    <div class="flex gap-2 overflow-x-auto pb-0.5">
      {#each deciding as b (b.id)}
        <button
          out:collapse={{ axis: 'x' }}
          class="flex shrink-0 items-center gap-2.5 rounded-lg border border-subtle bg-elevated py-1.5 pr-3.5 pl-1.5 text-left text-sm transition-colors hover:border-amber-brand"
          onclick={(e) => {
            launch(e)
            open = b.id
          }}
        >
          <Cover url={b.coverUrl} class="size-10 shrink-0 rounded" />
          <span class="max-w-44 truncate font-medium">{b.title}</span>
        </button>
      {/each}
    </div>
  </section>
{/if}

<!-- Phones and tablets: search plus a Filter button that opens a sheet.
     Wide screens: everything on one row. -->
<div class="mb-5 flex items-center gap-3">
  <div class="hidden lg:block">{@render viewPicker()}</div>
  <label class="min-w-0 flex-1 lg:max-w-xs">
    <span class="sr-only">{placeholder}</span>
    <input bind:value={query} type="search" {placeholder} class="input" />
  </label>
  {#if view === 'books'}
    <div class="hidden min-w-0 lg:block">{@render showPicker()}</div>
    <label class="ml-auto hidden items-center gap-2 text-sm text-ink-2 lg:flex">
      Sort
      <select bind:value={sort} class="input w-auto min-w-36" aria-label="Sort">
        {#each sorts as o}<option value={o.id}>{o.label}</option>{/each}
      </select>
    </label>
  {/if}
  <button class="btn-secondary relative shrink-0 gap-2 lg:hidden" onclick={() => (sheet = true)} aria-label="Filter and Sort">
    <svg viewBox="0 0 24 24" class="size-5 fill-current" aria-hidden="true"><path d="M3 5h18v2H3zm3 6h12v2H6zm4 6h4v2h-4z" /></svg>
    <span class="hidden sm:inline">Filter</span>
    {#if active}<span class="num absolute -top-1.5 -right-1.5 flex size-5 items-center justify-center rounded-full bg-amber-brand text-[0.6875rem] font-bold text-canvas">{active}</span>{/if}
  </button>
</div>

{#if sheet}
  <Sheet onClose={() => (sheet = false)} label="Filter and Sort" z="z-30" class="max-w-md p-5 pt-6 pb-[calc(1.25rem+env(safe-area-inset-bottom))]">
      <h2 class="mb-4 text-lg font-semibold">Filter and Sort</h2>
      <div class="space-y-4">
        <div>
          <h3 class="mb-2 text-xs font-semibold tracking-wide text-ink-3 uppercase">View</h3>
          {@render viewPicker()}
        </div>
        {#if view === 'books'}
          <div>
            <h3 class="mb-2 text-xs font-semibold tracking-wide text-ink-3 uppercase">Show</h3>
            <div class="flex flex-wrap gap-2">
              {#each filters as f}
                {#if (f.id !== 'failed' && f.id !== 'decide') || counts[f.id]}
                  <button class="chip transition-colors" aria-pressed={filter === f.id} onclick={() => (filter = f.id)}>{f.label} <span class="num opacity-70" use:countTo={counts[f.id]}></span></button>
                {/if}
              {/each}
            </div>
          </div>
          <div>
            <h3 class="mb-2 text-xs font-semibold tracking-wide text-ink-3 uppercase">Sort</h3>
            <div class="flex flex-wrap gap-2">
              {#each sorts as o}<button class="chip" aria-pressed={sort === o.id} onclick={() => (sort = o.id)}>{o.label}</button>{/each}
            </div>
          </div>
        {/if}
      </div>
      <div class="mt-6 flex gap-3">
        {#if active}<button class="btn-secondary flex-1" onclick={() => ((filter = 'all'), (sort = 'title'))}>Reset</button>{/if}
        <button class="btn-primary flex-1" onclick={() => (sheet = false)}>Show {view === 'books' ? shownBooks.length : ''} {view === 'books' ? (shownBooks.length === 1 ? 'Book' : 'Books') : 'Results'}</button>
      </div>
  </Sheet>
{/if}

{#if !books}
  <div class="grid grid-cols-2 gap-4 sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-6" aria-busy="true">
    {#each Array(12) as _}
      <div class="card overflow-hidden"><div class="aspect-square skeleton"></div><div class="h-16"></div></div>
    {/each}
  </div>
{:else if !books.length}
  <div class="card flex flex-col items-center gap-3 px-6 py-12 text-center">
    <img src="/logo-64.png" alt="" class="size-14 opacity-90" />
    <p class="max-w-sm text-sm text-ink-2">Your library is empty. Find a book on Discover and request it.</p>
    <a class="btn-primary" href="#/discover">Find a Book</a>
  </div>
{:else if view === 'books'}
  <!-- A new filter or sort deals the grid in again (one cheap cascade, not a
       hundred cards each animating); typing in the filter stays instant. -->
  {#if shownBooks.length}{#key `${filter}:${sort}`}{@render grid(shownBooks)}{/key}{:else}<p class="card p-6 text-center text-sm text-ink-2">No books match.</p>{/if}
{:else if view === 'authors' && openAuthor}
  {@render back('Authors', 'authors')}
  <header class="mb-6 flex items-center gap-4">
    {#if openAuthor.photo && !broken[openAuthor.key]}
      <img src={openAuthor.photo} alt="" onerror={() => (broken[openAuthor!.key] = true)} class="size-20 shrink-0 rounded-full border border-subtle bg-elevated object-cover" />
    {:else}
      <span class="flex size-20 shrink-0 items-center justify-center rounded-full bg-elevated font-display text-3xl text-ink-2">{initials(openAuthor.name)}</span>
    {/if}
    <div>
      <h2 class="shelf-title">{openAuthor.name}</h2>
      <p class="text-sm text-ink-2">{openAuthor.have} in your library{openAuthor.books.length > openAuthor.have ? ` · ${openAuthor.books.length - openAuthor.have} wanted` : ''}</p>
    </div>
  </header>
  {@render grid(authorBooks)}
{:else if view === 'authors'}
  {#if authors.length}
    <div class="stagger grid grid-cols-3 gap-x-4 gap-y-6 sm:grid-cols-4 lg:grid-cols-6 xl:grid-cols-8">
      {#each authors as a, i (a.key)}
        <button class="lift group flex flex-col items-center gap-2 text-center" style:--i={i} onclick={() => go('authors', a.key)}>
          {#if a.photo && !broken[a.key]}
            <img src={a.photo} alt="" loading="lazy" onerror={() => (broken[a.key] = true)} class="zoom aspect-square w-full rounded-full border border-subtle bg-elevated object-cover transition-colors group-hover:border-amber-brand" />
          {:else}
            <span class="flex aspect-square w-full items-center justify-center rounded-full border border-subtle bg-elevated font-display text-3xl text-ink-3 transition-colors group-hover:border-amber-brand">{initials(a.name)}</span>
          {/if}
          <span class="w-full">
            <span class="title block text-sm leading-snug font-medium">{a.name}</span>
            <span class="block text-xs text-ink-3">{a.books.length} book{a.books.length === 1 ? '' : 's'}</span>
          </span>
        </button>
      {/each}
    </div>
  {:else}
    <p class="card p-6 text-center text-sm text-ink-2">No authors match.</p>
  {/if}
{:else if view === 'series' && openSeries}
  {@render back('Series', 'series')}
  <header class="mb-6">
    <h2 class="shelf-title">{openSeries.name}</h2>
    <p class="text-sm text-ink-2">{openSeries.author} · {openSeries.have} of {openSeries.books.length} in your library</p>
  </header>
  {@render grid(seriesBooks, true)}
{:else if view === 'series'}
  {#if seriesList.length}
    <div class="stagger grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
      {#each seriesList as s, i (s.key)}
        <button class="lift group text-left" style:--i={i} onclick={() => go('series', '', s.key)}>
          <article class="card flex h-full items-center gap-4 p-3 transition-colors group-hover:border-amber-brand">
            <!-- The first books' covers, fanned out. -->
            <div class="relative h-20 w-28 shrink-0" aria-hidden="true">
              {#each s.books.slice(0, 3).reverse() as b, i (b.id)}
                <div class="absolute top-0 size-20 overflow-hidden rounded-md border-2 border-surface" style:left="{(Math.min(s.books.length, 3) - 1 - i) * 16}px">
                  <Cover url={b.coverUrl} size={252} class="size-full" />
                </div>
              {/each}
            </div>
            <div class="min-w-0 flex-1">
              <h3 class="title text-[0.9375rem] leading-snug font-semibold">{s.name}</h3>
              <p class="truncate text-[0.8125rem] text-ink-2">{s.author}</p>
              <p class="mt-1 text-xs text-ink-3">{s.have} of {s.books.length} in your library</p>
            </div>
          </article>
        </button>
      {/each}
    </div>
  {:else}
    <p class="card p-6 text-center text-sm text-ink-2">No series match.</p>
  {/if}
{/if}

{#if current}
  <LibraryPanel book={current} {admin} onClose={() => (open = null)} onChanged={load} onOpenBook={(id) => (open = id)} />
{/if}

<style>
  .title {
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }
</style>
