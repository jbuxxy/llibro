<!-- A book's details; admins can search indexers and see every release's score
     or the reason it was rejected. -->
<script lang="ts">
  import SeriesStrip, { type SeriesState } from './SeriesStrip.svelte'
  import { ask } from './ask.svelte'
  import { untrack } from 'svelte'
  import { api, runtime, type BookRequest, type Quota, type Releases, type SearchResult } from './api'
  import { downloadStatus, isActive, progress, requestTone } from './status'
  import Cover from './Cover.svelte'
  import Sheet from './Sheet.svelte'
  import { landing, pop, reduced, rise } from './motion'
  import ReleaseList from './ReleaseList.svelte'

  let {
    book,
    admin,
    onClose,
    onChanged,
    onOpen,
    onRequested,
  }: {
    book: SearchResult
    admin: boolean
    onClose: () => void
    onChanged?: (status: SearchResult['status']) => void
    onOpen?: (b: SearchResult) => void
    onRequested?: (books: SearchResult[]) => void
  } = $props()

  let status = $state(untrack(() => book.status)) // then tracked locally after a request
  let requestId = $state(untrack(() => book.requestId))

  // The request, kept current while the panel is open: Searching becomes
  // Downloading 42%, then Adding to Library, then In Library.
  let req = $state<BookRequest | null>(null)
  const pct = $derived(progress(req ?? undefined))
  $effect(() => {
    const id = requestId
    req = null
    if (!id) return
    let stop = false
    const poll = async () => {
      try {
        const r = (await api.requests(admin ? 'all' : 'mine')).requests.find((q) => q.id === id)
        if (stop || !r) return
        req = r
        const next: SearchResult['status'] = r.status === 'available' ? 'available' : ['downloading', 'downloaded', 'processing'].includes(r.status) ? 'downloading' : isActive(r) ? 'requested' : status
        if (next !== status) {
          status = next
          if (next === 'available') requestMsg = ''
          onChanged?.(status)
        }
      } catch {}
    }
    poll()
    const t = setInterval(() => req && !isActive(req) ? clearInterval(t) : poll(), 4000)
    return () => {
      stop = true
      clearInterval(t)
    }
  })

  async function cancel() {
    if (!requestId || !(await ask(`Cancel the request for “${book.title}”${book.narrators[0] ? ` read by ${book.narrators[0]}` : ''}? Anything already downloading for it is removed; your library isn't touched.`))) return
    requesting = true
    requestMsg = error = ''
    try {
      await api.requestAction(requestId, 'cancel')
      requestId = undefined
      releases = null
      // Back to what it was before the request.
      const fresh = (await api.search(book.asin)).results.find((x) => x.asin === book.asin)
      status = fresh?.status ?? 'none'
      requestMsg = 'Request cancelled.'
      onChanged?.(status)
    } catch (e) {
      error = (e as Error).message
    } finally {
      requesting = false
    }
  }
  let quota = $state<Quota | null>(null)
  $effect(() => {
    if (!admin) api.quota().then((q) => (quota = q)).catch(() => {})
  })
  const left = $derived(quota && quota.limit > 0 ? Math.max(0, quota.limit - quota.used) : null)
  let requesting = $state(false)
  // Request All Missing lives with the other actions. While it runs, don't also request this book.
  let seriesBusy = $state(false)
  let seriesState = $state<SeriesState>({ action: null, message: '', messageBad: false })
  function setSeriesState(state: SeriesState) {
    seriesState = state
  }
  // Request already covers the only missing book. A second button would do the same thing.
  const seriesButton = $derived(seriesState.action && !(status === 'none' && seriesState.action.count === 1) ? seriesState.action : null)
  // Amber when it's the action left to take. Outlined when Request is already the primary.
  const seriesPrimary = $derived(status !== 'none' && status !== 'other-version')
  function requestedSeries(done: SearchResult[]) {
    const mine = done.find((b) => b.asin.toUpperCase() === book.asin.toUpperCase())
    if (mine && status === 'none') {
      requestId = mine.requestId
      status = mine.status === 'available' || mine.status === 'other-version' || mine.status === 'downloading' ? mine.status : 'requested'
      if (status === 'requested') celebrate('Requested')
      onChanged?.(status)
    }
    onRequested?.(done)
    if (!admin) api.quota().then((q) => (quota = q)).catch(() => {})
  }
  // "Requested" / "Downloading" with a drawn check, for a moment after it worked.
  let done = $state('')
  let doneTimer: ReturnType<typeof setTimeout> | undefined
  function celebrate(text: string) {
    done = text
    clearTimeout(doneTimer)
    doneTimer = setTimeout(() => (done = ''), 2200)
  }
  let requestMsg = $state('')
  // An optional note for the admin: why this book, or why this narrator.
  let noting = $state(false)
  let note = $state('')

  async function request(asVersion = false) {
    requesting = true
    requestMsg = ''
    try {
      const r = await api.createRequest(book.asin, { version: asVersion, note: note.trim() || undefined, bookTitle: book.title, authors: book.authors, narrators: book.narrators })
      requestId = r.id
      status = 'requested'
      celebrate('Requested')
      noting = false
      requestMsg = asVersion
        ? "Requested. An admin will decide whether to add it beside the copy you have or replace that copy."
        : r.status === 'pending'
          ? 'Requested. An admin will approve it.'
          : 'Requested. Llibro is searching for it now.'
      onChanged?.(status)
    } catch (e) {
      requestMsg = (e as Error).message
      if (/already/i.test(requestMsg)) {
        status = requestMsg.includes('have') ? 'available' : 'requested'
        onChanged?.(status)
      }
    } finally {
      requesting = false
    }
  }

  let grabbing = $state('')
  let grabFailed = $state<{ guid: string; error: string } | null>(null)

  // Interactive search: grab the release you picked (replacing the copy you
  // have, if the book is already in the library).
  // What a release can be used for: a book you have in another narration
  // takes Add or Replace; the same edition only Replace; otherwise Grab
  // (which also fills a request that's already running).
  const uses = $derived<('version' | 'replace')[]>(status === 'other-version' ? ['version', 'replace'] : status === 'available' ? ['replace'] : [])

  async function grab(guid: string, unblock = false, title = '', as?: 'version' | 'replace') {
    if (as === 'replace' && !(await ask(`Download this release to replace “${book.title}”? The copy you have moves to Cleanup's trash once the new one is in.`))) return
    grabbing = guid
    error = ''
    grabFailed = null
    try {
      requestId = (await api.createRequest(book.asin, { guid, unblock, title, replace: as === 'replace', version: as === 'version', bookTitle: book.title, authors: book.authors, narrators: book.narrators })).id
      status = 'downloading'
      celebrate('Downloading')
      releases = null
      requestMsg = 'Downloading the release you picked.'
      onChanged?.(status)
    } catch (e) {
      grabFailed = { guid, error: (e as Error).message }
    } finally {
      grabbing = ''
    }
  }

  async function replaceCopy(asVersion: boolean) {
    const narr = book.narrators[0] ? ` read by ${book.narrators[0]}` : ''
    if (!asVersion && !(await ask(`Search for a new copy of “${book.title}”${narr}? When it's in, the copy you have moves to Cleanup's trash.`))) return
    requesting = true
    requestMsg = ''
    try {
      requestId = (await api.createRequest(book.asin, { ...(asVersion ? { version: true } : { replace: true }), bookTitle: book.title, authors: book.authors, narrators: book.narrators })).id
      status = 'requested'
      celebrate('Requested')
      requestMsg = asVersion ? `Searching for this version${narr}. It'll sit beside the one you have.` : 'Searching for a replacement.'
      onChanged?.(status)
    } catch (e) {
      requestMsg = (e as Error).message
    } finally {
      requesting = false
    }
  }

  let releases = $state<Releases | null>(null)
  let more = $state(false)
  let searching = $state(false)
  let error = $state('')

  // Another book shown in this panel (from the series strip): its own
  // status, request and messages, nothing carried over from the last one.
  let shownAsin = untrack(() => book.asin)
  $effect(() => {
    const asin = book.asin
    if (asin === shownAsin) return
    shownAsin = asin
    untrack(() => {
      controller?.abort()
      status = book.status
      requestId = book.requestId
      done = requestMsg = note = error = grabbing = ''
      releases = null
      more = noting = searching = requesting = false
      document.querySelector('[role=dialog]')?.scrollTo({ top: 0, behavior: reduced() ? 'auto' : 'smooth' })
    })
  })
  let controller: AbortController | undefined

  async function search() {
    controller?.abort()
    controller = new AbortController()
    searching = true
    error = ''
    releases = null
    try {
      // A running request: search as it does (its narrator rule included).
      // A book you have: only this edition's narrator is worth adding.
      releases = requestId
        ? await api.requestReleases(requestId, controller.signal)
        : await api.releases(book.asin, controller.signal, status === 'available' || status === 'other-version', { title: book.title, authors: book.authors, narrators: book.narrators })
    } catch (e) {
      if ((e as Error).name !== 'AbortError') error = (e as Error).message
    } finally {
      searching = false
    }
  }

  const series = $derived(book.series?.[0])
  // Audible descriptions often open with "Narrated by …", already shown above.
  const summary = $derived((book.summary ?? '').replace(/^\s*(narrated|read) by [^\n]*\n+/i, '').trim())
  const facts = $derived(
    [
      runtime(book.runtimeMin),
      series ? `${series.name}${series.sequence ? `, Book ${series.sequence}` : ''}` : '',
      book.releaseDate?.slice(0, 4) ?? '',
    ].filter(Boolean),
  )

  $effect(() => () => controller?.abort())

  // Closing flies the cover back to its card (when it came from one).
  let back = () => {}
  const close = () => {
    back()
    onClose()
  }
</script>

<Sheet onClose={close} label={book.title} class="max-h-[92dvh] max-w-3xl overflow-y-auto pb-[env(safe-area-inset-bottom)] sm:pb-0">
    <!-- Book -->
    <header class="flex gap-4 p-5">
      <div class="shrink-0 self-start" use:landing={(b) => (back = b)}>
        <Cover url={book.coverUrl} class="size-24 rounded-lg border border-subtle sm:size-32" />
      </div>
      <div class="min-w-0 flex-1">
        <div class="flex items-start gap-2">
          <h2 class="flex-1 text-lg leading-snug font-semibold">{book.title}</h2>
          <button class="-mt-1 -mr-2 flex size-9 shrink-0 items-center justify-center rounded-lg text-2xl leading-none text-ink-3 hover:bg-elevated hover:text-ink" onclick={close} aria-label="Close">×</button>
        </div>
        <p class="text-sm text-ink-2">{book.authors.join(', ')}</p>
        {#if book.narrators.length}<p class="text-sm text-ink-3">Read by {book.narrators.join(', ')}</p>{/if}
        <p class="mt-1 text-xs text-ink-3">{facts.join(' · ')}</p>
        <!-- The badge pops each time the state moves on (not as a percentage ticks). -->
        {#key `${status}:${req?.status ?? ''}`}
        <div class="pop-in mt-3 flex flex-wrap items-center gap-2">
          {#if status === 'available'}
            <span class="pill bg-ok/15 text-ok">In Library</span>
          {:else if status === 'other-version'}
            <span class="pill bg-elevated text-ink-2">Other Version in Library</span>
          {:else if req && !['available', 'cancelled', 'denied'].includes(req.status)}
            {@const st = downloadStatus(req.status, req.detail ?? '', pct)}
            <span class="pill {req.status === 'pending' ? requestTone.pending : st.tone}">{req.status === 'pending' ? 'Requested' : st.text}</span>
          {:else if status === 'downloading'}
            <span class="pill bg-amber-soft text-amber-brand">Downloading</span>
          {:else if status === 'requested'}
            <span class="pill bg-warn/15 text-warn">Requested</span>
          {/if}
        </div>
        {/key}
      </div>
    </header>

    <!-- About the book -->
    {#if summary}
      <section class="border-t border-subtle px-5 py-4">
        <p class="text-sm leading-relaxed whitespace-pre-line text-ink-2" class:line-clamp-4={!more}>{summary}</p>
        {#if summary.length > 280}
          <button class="btn-text mt-1" onclick={() => (more = !more)}>{more ? 'Less' : 'More'}</button>
        {/if}
      </section>
    {/if}

    <!-- The rest of the series -->
    {#if onOpen && book.series?.find((x) => x.asin)}
      {@const sr = book.series.find((x) => x.asin)!}
      <SeriesStrip
        seriesAsin={sr.asin!}
        name={sr.name}
        current={book.asin}
        currentStatus={status}
        currentRequestId={requestId}
        requestsLeft={left}
        onPick={onOpen}
        onBusy={(v) => (seriesBusy = v)}
        onRequested={requestedSeries}
        onActions={setSeriesState}
      />
    {/if}

    <!-- What you can do -->
    <section class="border-t border-subtle px-5 py-4">
      {#if status === 'other-version' && !admin}
        <p class="mb-3 text-sm text-ink-2">The library has this book read by someone else. Request this narration and an admin will add it or swap it in.</p>
      {:else if status === 'other-version'}
        <p class="mb-3 text-sm text-ink-2">You have this book read by someone else. Add this narration beside it, or swap yours for it.</p>
      {:else if status === 'available'}
        <p class="mb-3 text-sm text-ink-2">This edition is in your library.</p>
      {:else if status === 'requested'}
        <p class="mb-3 text-sm text-ink-2">This version is requested and Llibro is looking for it. Pick a release yourself with Interactive Search, or follow it on the Library page.</p>
      {:else if status === 'downloading'}
        <p class="mb-3 text-sm text-ink-2">
          {req?.status === 'processing' || req?.status === 'downloaded' ? 'Downloaded. Adding it to your library now.' : "Downloading now. It appears in your library when it's done."}
        </p>
        {#if pct !== null}
          <div class="mb-3 h-1.5 overflow-hidden rounded-full bg-elevated" role="progressbar" aria-valuenow={pct} aria-valuemin="0" aria-valuemax="100" aria-label="Download progress">
            <div class="bar-live h-full bg-amber-brand" style:width="{pct}%"></div>
          </div>
        {/if}
      {/if}
      <div class="flex flex-wrap items-center gap-2">
        <!-- Just requested: a check draws itself where the button was. -->
        {#if done}
          <span class="btn-primary pointer-events-none flex-1 gap-2 sm:flex-none" in:pop>
            <svg viewBox="0 0 24 24" class="check-draw size-4" aria-hidden="true"><path d="M5 12.5l4.5 4.5L19 7.5" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round" /></svg>
            {done}
          </span>
        {/if}
        {#if status === 'none'}
          <button class="btn-primary flex-1 sm:flex-none" onclick={() => request()} disabled={requesting || seriesBusy || left === 0}>{requesting || seriesBusy ? 'Requesting…' : 'Request'}</button>
        {:else if status === 'other-version' && !admin}
          <button class="btn-primary flex-1 sm:flex-none" onclick={() => request(true)} disabled={requesting || seriesBusy || left === 0}>{requesting ? 'Requesting…' : 'Request This Version'}</button>
        {:else if status === 'other-version' && admin}
          <button class="btn-primary flex-1 sm:flex-none" onclick={() => replaceCopy(true)} disabled={requesting}>Add as New Version</button>
          <button class="btn-secondary flex-1 sm:flex-none" onclick={() => replaceCopy(false)} disabled={requesting}>Replace My Copy</button>
        {:else if status === 'available' && admin}
          <button class="btn-secondary flex-1 sm:flex-none" onclick={() => replaceCopy(false)} disabled={requesting}>Replace My Copy</button>
        {/if}
        {#if seriesButton}
          <button
            class="{seriesPrimary ? 'btn-primary' : 'btn-secondary'} flex-1 sm:flex-none"
            disabled={seriesButton.disabled || requesting}
            title={seriesButton.hint}
            aria-label={seriesButton.ariaLabel}
            onclick={() => seriesButton?.run()}
          >
            {seriesButton.label}
          </button>
        {/if}
        {#if admin && status !== 'downloading'}
          <button class="btn-secondary flex-1 sm:flex-none" onclick={search} disabled={searching}>{releases ? 'Search Again' : 'Interactive Search'}</button>
        {/if}
        {#if requestId && (status === 'requested' || status === 'downloading')}
          <button class="btn-secondary danger flex-1 sm:ml-auto sm:flex-none" disabled={requesting} onclick={cancel}>Cancel</button>
        {/if}
      </div>
      {#if seriesState.message}<p in:rise={{ y: 4, duration: 200 }} class="mt-3 rounded-lg px-3 py-2 text-sm {seriesState.messageBad ? 'bg-bad/10 text-bad' : 'bg-elevated text-ink-2'}" role={seriesState.messageBad ? 'alert' : 'status'}>{seriesState.message}</p>{/if}
      {#if !admin && (status === 'none' || status === 'other-version')}
        {#if noting}
          <label class="field mt-3">
            <span class="label">Note for the Admin</span>
            <!-- svelte-ignore a11y_autofocus -->
            <textarea class="input" rows="2" maxlength="500" autofocus bind:value={note} placeholder="Optional: why this book, or why this narrator"></textarea>
          </label>
        {:else}
          <button class="btn-secondary btn-sm mt-2" onclick={() => (noting = true)}>Add a Note</button>
        {/if}
      {/if}
      {#if left !== null && quota && (status === 'none' || status === 'other-version')}
        <p class="mt-2 text-xs text-ink-3">{left} of {quota.limit} requests left this {quota.days === 7 ? 'week' : `${quota.days} days`}</p>
      {/if}
      {#if requestMsg}<p in:rise={{ y: 4, duration: 200 }} class="mt-3 rounded-lg bg-elevated px-3 py-2 text-sm text-ink-2" role="status">{requestMsg}</p>{/if}
      {#if error}<p in:rise={{ y: 4, duration: 200 }} class="mt-3 rounded-lg bg-bad/10 px-3 py-2 text-sm text-bad" role="alert">{error}</p>{/if}

      {#if searching}
        <div class="mt-4 flex items-center gap-3 rounded-lg border border-subtle px-4 py-5 text-sm text-ink-2" aria-busy="true">
          <span class="size-4 animate-spin rounded-full border-2 border-subtle border-t-amber-brand"></span>
          Searching your indexers. This can take up to half a minute.
        </div>
      {:else if releases}
        <div class="mt-4">
          {#if status === 'other-version'}
            <p class="mb-3 text-xs text-ink-3">Add puts a release beside the version you have; Replace swaps yours for it.</p>
          {:else if status === 'requested'}
            <p class="mb-3 text-xs text-ink-3">Grab uses that release for the request that's already running.</p>
          {/if}
          <ReleaseList {releases} {grabbing} {uses} failed={grabFailed} onGrab={status === 'downloading' ? undefined : (v, o) => grab(v.guid, o.unblock, v.title, o.as)} />
        </div>
      {/if}
    </section>

    <p class="num border-t border-subtle px-5 py-3 text-xs text-ink-3">{book.asin}</p>
</Sheet>
