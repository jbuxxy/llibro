<!-- A library book's details and, for admins, its searches: Search (Llibro
     picks the best release) and Interactive Search (you pick). -->
<script lang="ts">
  import { ask } from './ask.svelte'
  import { ago, api, runtime, type BookRequest, type Decision, type LibraryBook, type Releases, type Verdict } from './api'
  import { badge, downloadStatus, isActive, progress } from './status'
  import Cover from './Cover.svelte'
  import Sheet from './Sheet.svelte'
  import { collapse, landing, reduced, rise } from './motion'
  import ReleaseList from './ReleaseList.svelte'
  import FixMatch from './FixMatch.svelte'
  import SeriesStrip, { type SeriesState } from './SeriesStrip.svelte'

  let { book, admin, onClose, onChanged, onOpenBook }: { book: LibraryBook; admin: boolean; onClose: () => void; onChanged: () => void; onOpenBook?: (id: number) => void } = $props()

  // Requests cancelled here disappear at once; the server catches up behind.
  let gone = $state<number[]>([])
  const live = $derived(book.requests.filter((q) => !gone.includes(q.id)))
  // The book's own request (not one adding another version).
  const r = $derived(live.find((q) => !q.addVersion) ?? (book.request && !book.request.addVersion && !gone.includes(book.request.id) && isActive(book.request) ? book.request : undefined))
  const versionRequests = $derived(live.filter((q) => q.addVersion))

  async function cancelRequest(id: number, what: string, key: string) {
    if (!(await ask(`Cancel ${what}? Anything already downloading for it is removed; your library isn't touched.`))) return
    gone = [...gone, id]
    notes[key] = { text: 'Cancelled.', bad: false }
    try {
      await api.requestAction(id, 'cancel')
      onChanged()
    } catch (e) {
      gone = gone.filter((x) => x !== id) // put it back: the server didn't take it
      notes[key] = { text: (e as Error).message, bad: true }
    }
  }
  const narrators = (q: { narrators?: string[] }) => (q.narrators?.length ? q.narrators.join(', ') : 'Narrator Unknown')

  let matching = $state<string | null>(null) // folder being re-matched

  // A keep-or-delete question belongs on the copy it's about: shown on that
  // version's card (listed first). Only a question whose copy isn't listed
  // gets a section of its own.
  const decisionFor = (folder?: string) => (folder ? book.decisions.find((d) => d.folder === folder) : undefined)
  const versions = $derived([...book.versions].sort((a, b) => Number(!!decisionFor(b.folder)) - Number(!!decisionFor(a.folder))))
  const looseDecisions = $derived(book.decisions.filter((d) => !book.versions.some((v) => v.folder === d.folder)))
  const keepCopy = (d: Decision) => run(() => api.decide(d.id, true), d.kind === 'extra' ? 'Kept in your library.' : 'Kept as another version.', d.folder)

  // What the book is about, from Audible (Library books don't carry it).
  // Keyed on the ASIN alone: the Library's polling hands over a new book
  // object every few seconds, and refetching then made the panel flicker.
  let summary = $state('')
  let more = $state(false)
  let series = $state<{ asin: string; name: string } | null>(null)
  let seriesState = $state<SeriesState>({ action: null, message: '', messageBad: false })
  function setSeriesState(state: SeriesState) {
    seriesState = state
  }
  const seriesButton = $derived(seriesState.action)
  // Another book opened from the series strip: start at its top.
  let shownBook = 0
  $effect(() => {
    const id = book.id
    if (shownBook && id !== shownBook) document.querySelector('[role=dialog]')?.scrollTo({ top: 0, behavior: reduced() ? 'auto' : 'smooth' })
    shownBook = id
  })
  const summaryAsin = $derived(book.asin ?? '')
  $effect(() => {
    const asin = summaryAsin
    summary = ''
    series = null
    if (!asin) return
    const c = new AbortController()
    api
      .summary(asin, c.signal)
      .then((r) => {
        summary = (r.summary ?? '').replace(/^\s*(narrated|read) by [^\n]*\n+/i, '').trim()
        // The book's own series first: Audible lists a book's series in no
        // fixed order (Harry Potter or the Wizarding World Collection).
        const s = r.series?.find((x) => x.asin && x.name === book.series) ?? r.series?.find((x) => x.asin)
        series = s?.asin ? { asin: s.asin, name: s.name } : null
      })
      .catch(() => {})
    return () => c.abort()
  })
  const deleteCopy = async (d: Decision) => (await ask("Delete this copy? It moves to Cleanup's trash for 14 days.")) && run(() => api.decide(d.id, false), 'Moved to the trash.', d.folder)

  async function remove(folder: string, label: string) {
    const last = book.versions.length === 1
    if (!(await ask(`Delete ${label}?${last ? ` It's your only copy of “${book.title}”.` : ''} It moves to Cleanup's trash, where you can restore it for 14 days.`))) return
    await run(() => api.deleteFolder(folder), 'Moved to the trash.', folder)
  }
  const active = $derived(isActive(r))
  const b = $derived(badge(book))
  const p = $derived(progress(r))

  let busy = $state(false)
  let message = $state('')
  let error = $state('')
  let releases = $state<Releases | null>(null)
  let searching = $state(false)
  let grabbing = $state('')
  let controller: AbortController | undefined

  // What an action did shows on the card it was done from (key: "request",
  // a version's folder, or "req-<id>"); without a key, under the searches.
  let notes = $state<Record<string, { text: string; bad: boolean }>>({})
  async function run(fn: () => Promise<unknown>, done: string, key = '') {
    busy = true
    error = message = ''
    if (key) delete notes[key]
    try {
      await fn()
      if (key) notes[key] = { text: done, bad: false }
      else message = done
      onChanged()
    } catch (e) {
      if (key) notes[key] = { text: (e as Error).message, bad: true }
      else error = (e as Error).message
    } finally {
      busy = false
    }
  }

  // Automatic search: Llibro searches every indexer and grabs the best match.
  async function search() {
    if (active && r) {
      if (r.status === 'waiting' || r.status === 'failed') return run(() => api.requestAction(r.id, 'retry'), 'Searching now.')
      return
    }
    if (!book.asin) return
    if (book.inLibrary && !(await ask(`Search for a new copy of “${book.title}”? When it's in, the current copy moves to Cleanup's trash.`))) return
    return run(() => api.createRequest(book.asin!, { replace: book.inLibrary, bookTitle: book.title, authors: book.author ? [book.author] : undefined }), book.inLibrary ? 'Searching for a replacement.' : 'Searching now.')
  }

  // Interactive search: list every release with its score or rejection reason.
  async function interactive() {
    controller?.abort()
    controller = new AbortController()
    searching = true
    error = message = ''
    releases = null
    try {
      releases = active && r ? await api.requestReleases(r.id, controller.signal) : await api.releases(book.asin!, controller.signal, false, { title: book.title, authors: book.author ? [book.author] : undefined })
    } catch (e) {
      if ((e as Error).name !== 'AbortError') error = (e as Error).message
    } finally {
      searching = false
    }
  }

  let grabFailed = $state<{ guid: string; error: string } | null>(null)
  async function grab(v: Verdict, unblock: boolean) {
    if (book.inLibrary && !active && !(await ask(`Download this release to replace “${book.title}”? The current copy moves to Cleanup's trash once the new one is in.`))) return
    grabbing = v.guid
    error = message = ''
    grabFailed = null
    try {
      if (active && r) await api.grab(r.id, v.guid, { unblock, title: v.title })
      else await api.createRequest(book.asin!, { guid: v.guid, unblock, title: v.title, replace: book.inLibrary, bookTitle: book.title, authors: book.author ? [book.author] : undefined })
      releases = null
      message = 'Downloading the release you picked.'
      onChanged()
    } catch (e) {
      grabFailed = { guid: v.guid, error: (e as Error).message }
    } finally {
      grabbing = ''
    }
  }

  // One plain sentence for where a request stands.
  function when(unix?: number): string {
    if (!unix) return 'soon'
    const d = new Date(unix * 1000)
    const mins = Math.round((d.getTime() - Date.now()) / 60000)
    if (mins <= 1) return 'any minute now'
    if (mins < 60) return `in ${mins} minutes`
    const sameDay = d.toDateString() === new Date().toDateString()
    return `${sameDay ? 'at' : d.toLocaleDateString(undefined, { weekday: 'long' }) + ' at'} ${d.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })}`
  }
  function story(q: BookRequest): string {
    switch (q.status) {
      case 'pending':
        return 'Waiting for your approval.'
      case 'searching':
        return 'Searching your indexers now.'
      case 'waiting':
        // The stored sentence is the download status: the client refused it,
        // the grab failed, or no release matched, plus when it tries again.
        return q.detail || `No usable release yet. Llibro searches again ${when(q.nextSearchAt)}.`
      case 'downloading':
        return `Downloading${q.download?.indexer ? ` from ${q.download.indexer.replace(/\s*-\s*jackett$/i, '')}` : ''}.`
      case 'downloaded':
      case 'processing':
        return 'Downloaded. Adding it to your library.'
      case 'failed':
        return q.detail || 'It failed.'
      default:
        return q.detail || ''
    }
  }
  const indexerCount = 'your indexers'

  const canSearch = $derived(admin && !!book.asin && !(active && r && ['downloading', 'downloaded', 'processing'].includes(r.status)))

  $effect(() => () => controller?.abort())

  // Closing flies the cover back to its card (when it came from one).
  let back = () => {}
  const close = () => {
    back()
    onClose()
  }
</script>

{#snippet note(key: string)}
  {#if notes[key]}
    <p in:rise={{ y: 4, duration: 200 }} class="mt-2.5 text-sm {notes[key].bad ? 'text-bad' : 'text-ok'}" role={notes[key].bad ? 'alert' : 'status'}>{notes[key].text}</p>
  {/if}
{/snippet}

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
        <p class="text-sm text-ink-2">{book.author}</p>
        <p class="mt-1 text-xs text-ink-3">
          {[book.series ? `${book.series}${book.seriesSeq ? `, Book ${book.seriesSeq}` : ''}` : '', book.durationSec ? runtime(Math.round(book.durationSec / 60)) : ''].filter(Boolean).join(' · ')}
        </p>
        <div class="mt-3 flex flex-wrap items-center gap-2">
          <span class="pill {b.tone}">{b.text}</span>
          {#if book.versions.length > 1}<span class="pill bg-elevated text-ink-2">{book.versions.length} Versions</span>{/if}
        </div>
      </div>
    </header>

    <!-- About the book -->
    {#if summary}
      <section in:rise={{ y: 4, duration: 200 }} class="border-t border-subtle px-5 py-4">
        <p class="text-sm leading-relaxed whitespace-pre-line text-ink-2" class:line-clamp-4={!more}>{summary}</p>
        {#if summary.length > 280}
          <button class="btn-text mt-1" onclick={() => (more = !more)}>{more ? 'Less' : 'More'}</button>
        {/if}
      </section>
    {/if}

    <!-- The rest of the series. Missing ones are requested from the action row below. -->
    {#if series}
      <SeriesStrip
        seriesAsin={series.asin}
        name={series.name}
        current={book.asin}
        onPick={(b) => {
          if ((b.status === 'available' || b.status === 'other-version') && b.bookId && onOpenBook) onOpenBook(b.bookId)
          else location.hash = `#/discover?asin=${encodeURIComponent(b.asin)}`
        }}
        onRequested={() => onChanged()}
        onActions={setSeriesState}
      />
    {/if}

    <!-- Where the request stands -->
    {#if r && (active || r.status === 'failed')}
      <section class="mx-5 mb-4 rounded-lg border p-4 {r.status === 'failed' ? 'border-bad/40 bg-bad/5' : 'border-subtle bg-elevated/40'}">
        <div class="flex items-start gap-3">
          <div class="min-w-0 flex-1">
            <p class="text-xs font-semibold tracking-wide text-ink-3 uppercase">{r.replace ? 'Replacement' : r.addVersion ? 'Another Version' : 'Request'}</p>
            <p class="mt-1 text-sm {r.status === 'failed' ? 'text-bad' : 'text-ink'}">{story(r)}</p>
            {#if r.status === 'downloading' && p !== null}
              <div class="mt-2 h-1.5 overflow-hidden rounded-full bg-canvas"><div class="bar-live h-full rounded-full bg-amber-brand" style:width="{p}%"></div></div>
              <p class="num mt-1 text-xs text-ink-3">{p}%</p>
            {/if}
            {#if admin && r.download && r.status !== 'waiting'}
              <p class="path mt-2 text-xs text-ink-3">{r.download.title}</p>
            {/if}
            <p class="mt-2 text-xs text-ink-3">
              {#if r.narrators?.length}{r.narrators.join(', ')} · {/if}{r.username ? `Requested by ${r.username} ` : 'Requested '}{ago(new Date(r.createdAt * 1000).toISOString())}
            </p>
            {#if r.note}
              <p class="mt-2 rounded-lg border-l-2 border-amber-brand/60 bg-elevated px-3 py-1.5 text-sm text-ink-2"><span class="sr-only">Note: </span>“{r.note}”</p>
            {/if}
          </div>
        </div>
        {#if admin && r.status === 'pending' && (r.addVersion || r.replace)}
          <div class="mt-3 flex flex-wrap gap-2">
            <button class="btn-primary btn-sm" disabled={busy} onclick={() => run(() => api.requestAction(r.id, 'approve', 'version'), 'Approved. Searching for it to add beside your copy.', 'request')}>Add as Version</button>
            <button class="btn-secondary btn-sm" disabled={busy} onclick={async () => (await ask(`Replace your copy of “${book.title}” with this version? The old copy moves to Cleanup's trash once the new one is in.`)) && run(() => api.requestAction(r.id, 'approve', 'replace'), 'Approved. Searching for a replacement.', 'request')}>Replace</button>
            <button class="btn-secondary btn-sm" disabled={busy} onclick={() => run(() => api.requestAction(r.id, 'deny'), 'Denied.', 'request')}>Deny</button>
          </div>
        {:else if admin && r.status === 'pending'}
          <div class="mt-3 flex gap-2">
            <button class="btn-primary btn-sm" disabled={busy} onclick={() => run(() => api.requestAction(r.id, 'approve'), 'Approved. Searching now.', 'request')}>Approve</button>
            <button class="btn-secondary btn-sm" disabled={busy} onclick={() => run(() => api.requestAction(r.id, 'deny'), 'Denied.', 'request')}>Deny</button>
          </div>
        {/if}
        {@render note('request')}
      </section>
    {/if}

    <!-- Searches -->
    {#if admin}
      <section class="border-t border-subtle px-5 py-4">
        {#if !book.asin}
          <p class="text-sm text-ink-2">
            Llibro hasn't matched this book to an Audible edition yet, so it can't search for it.
            <a class="text-amber-brand hover:underline" href="#/discover?q={encodeURIComponent(`${book.title} ${book.author}`)}" onclick={close}>Find It on Discover</a>
          </p>
        {:else}
          <div class="flex flex-wrap items-center gap-2">
            {#if canSearch && r?.status !== 'pending' && !(active && r?.status === 'searching')}
              <button class="btn-primary flex-1 sm:flex-none" disabled={busy} onclick={search}>{book.inLibrary && !active ? 'Search for Replacement' : 'Search Now'}</button>
            {/if}
            {#if seriesButton}
              <button
                class="{canSearch && r?.status !== 'pending' && !(active && r?.status === 'searching') ? 'btn-secondary' : 'btn-primary'} flex-1 sm:flex-none"
                disabled={seriesButton.disabled || busy}
                title={seriesButton.hint}
                aria-label={seriesButton.ariaLabel}
                onclick={() => seriesButton?.run()}
              >
                {seriesButton.label}
              </button>
            {/if}
            {#if canSearch}
              <button class="btn-secondary flex-1 sm:flex-none" disabled={searching} onclick={interactive}>Interactive Search</button>
            {/if}
            {#if active && r}
              <button
                class="btn-secondary danger flex-1 sm:ml-auto sm:flex-none"
                disabled={busy}
                onclick={() => cancelRequest(r.id, `the ${r.replace ? 'replacement' : 'request'} for “${book.title}”`, 'search')}
              >
                Cancel
              </button>
            {/if}
          </div>
          {#if book.inLibrary && !active}
            <p class="mt-3 text-xs text-ink-3">
              Searching gets a new copy of this edition and moves the current one to Cleanup's trash once it's in. Want another narration as well?
              <a class="text-amber-brand hover:underline" href="#/discover?q={encodeURIComponent(`${book.title} ${book.author}`)}" onclick={close}>Add a Version</a>
            </p>
          {/if}
        {/if}
        {#if seriesState.message}<p in:rise={{ y: 4, duration: 200 }} class="mt-3 rounded-lg px-3 py-2 text-sm {seriesState.messageBad ? 'bg-bad/10 text-bad' : 'bg-elevated text-ink-2'}" role={seriesState.messageBad ? 'alert' : 'status'}>{seriesState.message}</p>{/if}
        {#if message}<p in:rise={{ y: 4, duration: 200 }} class="mt-3 rounded-lg bg-ok/10 px-3 py-2 text-sm text-ok" role="status">{message}</p>{/if}
        {@render note('search')}
        {#if error}<p in:rise={{ y: 4, duration: 200 }} class="mt-3 rounded-lg bg-bad/10 px-3 py-2 text-sm text-bad" role="alert">{error}</p>{/if}
        {#if searching}
          <div class="mt-4 flex items-center gap-3 rounded-lg border border-subtle px-4 py-5 text-sm text-ink-2" aria-busy="true">
            <span class="size-4 animate-spin rounded-full border-2 border-subtle border-t-amber-brand"></span>
            Searching {indexerCount}. This can take up to half a minute.
          </div>
        {:else if releases}
          <div class="mt-4"><ReleaseList {releases} {grabbing} failed={grabFailed} onGrab={(v, o) => grab(v, o.unblock)} /></div>
        {/if}
      </section>
    {/if}
    {#if !admin && (book.inLibrary || seriesButton || seriesState.message)}
      <section class="border-t border-subtle px-5 py-4">
        {#if seriesButton}
          <div class="flex flex-wrap items-center gap-2">
            <button class="btn-primary flex-1 sm:flex-none" disabled={seriesButton.disabled} title={seriesButton.hint} aria-label={seriesButton.ariaLabel} onclick={() => seriesButton?.run()}>
              {seriesButton.label}
            </button>
          </div>
        {/if}
        {#if seriesState.message}<p in:rise={{ y: 4, duration: 200 }} class="{seriesButton ? 'mt-3' : ''} rounded-lg px-3 py-2 text-sm {seriesState.messageBad ? 'bg-bad/10 text-bad' : 'bg-elevated text-ink-2'}" role={seriesState.messageBad ? 'alert' : 'status'}>{seriesState.message}</p>{/if}
        {#if book.inLibrary}
          <p class="text-sm text-ink-2 {seriesButton || seriesState.message ? 'mt-3' : ''}">
            Want it read by someone else?
            <a class="text-amber-brand hover:underline" href="#/discover?q={encodeURIComponent(`${book.title} ${book.author}`)}" onclick={close}>Request Another Version</a>
          </p>
        {/if}
      </section>
    {/if}

    <!-- Decisions -->
    {#if admin && looseDecisions.length}
      <section class="border-t border-subtle px-5 py-4">
        <h3 class="mb-3 text-sm font-semibold text-warn">Needs a Decision</h3>
        <ul class="space-y-3">
          {#each looseDecisions as d (d.id)}
            <li class="rounded-lg border border-warn/30 bg-warn/5 p-3 text-sm">
              <p class="text-ink">{d.reason}</p>
              <p class="path mt-1 text-xs text-ink-3">{d.folder}</p>
              <div class="mt-3 flex gap-2">
                <button class="btn-secondary btn-sm flex-1 sm:flex-none" disabled={busy} onclick={() => keepCopy(d)}>Keep It</button>
                <button class="btn-secondary btn-sm flex-1 sm:flex-none" disabled={busy} onclick={() => deleteCopy(d)}>Delete It</button>
              </div>
              {@render note(d.folder)}
            </li>
          {/each}
        </ul>
      </section>
    {/if}

    <!-- Versions you own -->
    {#if book.versions.length}
      <section class="border-t border-subtle px-5 py-4">
        <h3 class="mb-3 text-sm font-semibold">{book.versions.length === 1 ? 'In Your Library' : `${book.versions.length} Versions in Your Library`}</h3>
        <ul class="space-y-2">
          {#each versions as v, i (v.folder || `#${i}`)}
            {@const d = admin ? decisionFor(v.folder) : undefined}
            <li out:collapse class="rounded-lg border p-3 {d ? 'border-warn/50 bg-warn/5' : 'border-subtle'}">
              <!-- This copy's own cover, top right -->
              <div class="flex items-start gap-3">
              <div class="flex min-w-0 flex-1 flex-wrap items-start gap-x-4 gap-y-2">
                <div class="min-w-0 flex-1 basis-52">
                  <p class="flex items-center gap-1.5 text-sm font-medium">
                    {#if admin && v.folder && book.versions.length > 1}
                      <button
                        class="-my-1 -ml-1.5 flex size-8 shrink-0 items-center justify-center rounded-lg hover:bg-elevated {v.favorite ? 'text-amber-brand' : 'text-ink-3 hover:text-ink'}"
                        disabled={busy}
                        aria-pressed={!!v.favorite}
                        aria-label={v.favorite ? 'Unstar This Version' : 'Star This Version'}
                        title={v.favorite ? 'Your favorite: the book shows its cover' : 'Make this your favorite: the book shows its cover'}
                        onclick={() => run(() => api.setFavorite(v.folder!, !v.favorite), v.favorite ? 'Unstarred.' : 'Starred. The book now shows this version’s cover.', v.folder)}
                      >
                        <svg viewBox="0 0 24 24" class="size-5" aria-hidden="true">
                          <path
                            d="m12 17.3 6.2 3.7-1.6-7 5.4-4.7-7.1-.6L12 2 9.1 8.7 2 9.3l5.4 4.7-1.6 7z"
                            class={v.favorite ? 'fill-current' : 'fill-none stroke-current'}
                            stroke-width="1.6"
                            stroke-linejoin="round"
                          />
                        </svg>
                      </button>
                    {:else if v.favorite}
                      <svg viewBox="0 0 24 24" class="size-4 shrink-0 fill-amber-brand" aria-label="Favorite"><path d="m12 17.3 6.2 3.7-1.6-7 5.4-4.7-7.1-.6L12 2 9.1 8.7 2 9.3l5.4 4.7-1.6 7z" /></svg>
                    {/if}
                    <span class="min-w-0" title={v.edition && v.narrator ? `Read by ${v.narrator}` : undefined}>{v.edition ? `${v.edition} Edition` : v.narrator ? `Read by ${v.narrator}` : 'Narrator Unknown'}</span>
                  </p>
                  <p class="mt-0.5 text-xs text-ink-3">
                    {#if v.seconds}<span class="num">{runtime(Math.round(v.seconds / 60))}</span>{/if}
                    {#if v.match === 'verified'}<span class="text-ok"> · Matches Audible{v.asin ? ` (${v.asin})` : ''}</span>
                    {:else if v.match === 'mislabelled'}<span class="text-warn"> · Labelled {v.label || 'without a narrator'}; length says otherwise</span>
                    {:else if v.match === 'unmatched'}<span class="text-warn"> · No Audible edition is this long</span>
                    {:else if v.match === 'ambiguous'}<span> · Several editions are this long</span>{/if}
                  </p>
                  {#if admin && v.folder}<p class="path mt-1 text-xs text-ink-3">{v.folder}</p>{/if}
                </div>
                {#if admin && v.folder && !d}
                  <div class="flex shrink-0 gap-2">
                    <button class="btn-secondary btn-sm" disabled={busy} onclick={() => (matching = matching === v.folder ? null : v.folder!)}>Fix Match</button>
                    <button class="btn-secondary danger btn-sm" disabled={busy} onclick={() => remove(v.folder!, v.edition ? `the ${v.edition} version` : v.narrator ? `the ${v.narrator} version` : 'this copy')}>Delete</button>
                  </div>
                {/if}
              </div>
              {#if v.item}<Cover url="/api/books/{book.id}/cover?item={v.item}" class="size-14 shrink-0 rounded-md sm:size-16" />{/if}
              </div>
              {#if d}
                <div class="mt-3 border-t border-warn/30 pt-3">
                  <p class="text-sm"><span class="font-medium text-warn">Needs a Decision.</span> {d.requestId ? 'The version you wanted is in. Keep this copy as well?' : d.reason}</p>
                  <div class="mt-2.5 flex gap-2">
                    <button class="btn-secondary btn-sm flex-1 sm:flex-none" disabled={busy} onclick={() => keepCopy(d)}>Keep It</button>
                    <button class="btn-secondary danger btn-sm flex-1 sm:flex-none" disabled={busy} onclick={() => deleteCopy(d)}>Delete It</button>
                  </div>
                </div>
              {/if}
              {#if matching === v.folder}
                <FixMatch
                  version={v}
                  start="{book.title} {book.author}"
                  onCancel={() => (matching = null)}
                  onDone={(msg) => {
                    matching = null
                    message = msg
                    setTimeout(onChanged, 3000)
                  }}
                />
              {/if}
              {#if v.folder}{@render note(v.folder)}{/if}
            </li>
          {/each}
        </ul>
      </section>
    {/if}

    <!-- More versions on the way -->
    {#if versionRequests.length}
      <section class="border-t border-subtle px-5 py-4">
        <h3 class="mb-3 text-sm font-semibold">Versions on the Way</h3>
        <ul class="space-y-2">
          {#each versionRequests as q (q.id)}
            {@const qp = progress(q)}
            {@const st = downloadStatus(q.status, q.detail ?? '', qp)}
            <li class="rounded-lg border border-subtle p-3">
              <div class="flex items-start gap-3">
                <div class="min-w-0 flex-1">
                  <p class="text-sm font-medium">Read by {narrators(q)} <span class="pill ml-1 {st.tone}">{st.text}</span></p>
                  <p class="mt-1 text-xs text-ink-2">{story(q)}</p>
                </div>
                {#if admin}
                  <button class="btn-secondary danger btn-sm shrink-0" disabled={busy} onclick={() => cancelRequest(q.id, `the ${narrators(q)} version`, `req-${q.id}`)}>Cancel</button>
                {/if}
              </div>
              {#if qp !== null}
                <div class="mt-2 h-1.5 overflow-hidden rounded-full bg-canvas"><div class="h-full rounded-full bg-amber-brand" style:width="{qp}%"></div></div>
              {/if}
              {@render note(`req-${q.id}`)}
            </li>
          {/each}
        </ul>
      </section>
    {/if}
</Sheet>
