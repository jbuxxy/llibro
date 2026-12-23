<!-- The other books in a series, in order, each tagged: In Library, Requested,
     Downloading or Missing. The current book is marked. Tapping one hands it
     to onPick. When books are missing, onActions offers Request All Missing
     so the panel can put that button with its other actions. -->
<script lang="ts">
  import { onDestroy } from 'svelte'
  import { api, ApiError, type SearchResult } from './api'
  import { ask } from './ask.svelte'
  import Cover from './Cover.svelte'
  import { rise } from './motion'

  // The button, drawn by the panel next to its other actions. The result
  // sentence stays after the button goes (nothing left to request).
  export type SeriesAction = {
    count: number
    label: string
    ariaLabel: string
    disabled: boolean
    hint?: string
    run: () => void
  }
  export type SeriesState = {
    action: SeriesAction | null
    message: string
    messageBad: boolean
  }

  let {
    seriesAsin,
    name,
    current,
    currentStatus,
    currentRequestId,
    requestsLeft = null,
    onPick,
    onBusy,
    onRequested,
    onActions,
  }: {
    seriesAsin: string
    name: string
    current?: string
    currentStatus?: SearchResult['status']
    currentRequestId?: number
    requestsLeft?: number | null // 0 disables the button; null means unknown or unlimited
    onPick: (b: SearchResult) => void
    onBusy?: (busy: boolean) => void
    onRequested?: (books: SearchResult[]) => void
    onActions?: (state: SeriesState) => void
  } = $props()

  let books = $state<SearchResult[]>([])
  let busy = $state(false)
  let running = $state(false)
  let message = $state('')
  let messageBad = $state(false)
  // The click allowed to clear the button. A newer one owns it.
  let busyEpoch = 0
  let cancelled = false
  onDestroy(() => {
    cancelled = true
    onActions?.({ action: null, message: '', messageBad: false })
  })

  // Through $derived: `current={book.asin}` is read via the parent's book
  // object, which the Library's polling replaces every few seconds; a
  // derived only changes when the value does, so the row isn't refetched
  // (and blanked) on every poll.
  const asin = $derived(seriesAsin)
  const on = $derived(current)
  $effect(() => {
    books = []
    message = ''
    messageBad = false
    const c = new AbortController()
    api
      .series(asin, c.signal, on, name)
      .then((r) => {
        if (!cancelled) books = r.books
      })
      .catch(() => {})
    return () => c.abort()
  })

  // The open book can be requested or cancelled from the panel. Follow that.
  // A tag this strip just set, while the panel still says Missing, stays.
  let seenFor = ''
  let seenStatus: SearchResult['status'] | '' = ''
  $effect(() => {
    const st = currentStatus
    const id = currentRequestId
    const cur = (on ?? '').toUpperCase()
    if (!cur || !st) return
    if (cur !== seenFor) {
      seenFor = cur
      seenStatus = ''
    }
    const prev = seenStatus
    seenStatus = st
    if (!books.length) return
    let changed = false
    const next = books.map((b) => {
      if (b.asin.toUpperCase() !== cur) return b
      if (st === 'none') {
        if (prev && prev !== 'none' && (b.status === 'requested' || b.status === 'downloading')) {
          changed = true
          return { ...b, status: 'none' as const, requestId: undefined }
        }
        return b
      }
      if (b.status !== 'none') return b
      changed = true
      const status: SearchResult['status'] = st === 'available' || st === 'other-version' || st === 'downloading' || st === 'requested' ? st : 'requested'
      return { ...b, status, requestId: id ?? b.requestId }
    })
    if (changed) books = next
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
  // Not box sets (books you'd get twice) or books that aren't out yet.
  const missing = $derived(books.filter((b) => b.status === 'none' && !b.extra))

  // One request per book, in series order, through the same path as Request:
  // quota, approval and "already in the library" stay the server's decision.
  // Closing the panel doesn't drop the rest; the clicks were already confirmed.
  async function requestMissing() {
    const want = missing
    if (!want.length || busy) return
    const seriesAtStart = seriesAsin
    const op = ++busyEpoch
    const showing = () => !cancelled && seriesAsin === seriesAtStart
    busy = true
    onBusy?.(true)
    message = ''
    messageBad = false
    const changed: SearchResult[] = []
    let fresh = 0
    let already = 0
    let owned = 0
    let pending = false
    let quotaMsg = ''
    const failed: string[] = []
    const paint = (next: SearchResult) => {
      changed.push(next)
      if (!showing()) return
      books = books.map((x) => (x.asin === next.asin ? next : x))
    }
    try {
      let batch = want
      try {
        const q = await api.quota()
        if (!showing()) return
        if (q.limit > 0) {
          const left = Math.max(0, q.limit - q.used)
          if (left === 0) {
            message = `You've used your ${q.limit} requests for the last ${q.days} days.`
            messageBad = true
            return
          }
          if (left < want.length) batch = want.slice(0, left)
        }
      } catch {
        // Quota couldn't be read. Each request is still refused once it's used up.
      }
      if (!showing()) return
      const n = batch.length
      const trimmed = batch.length < want.length
      const question = trimmed
        ? `You have ${n} ${n === 1 ? 'request' : 'requests'} left. Request the first ${n} of ${want.length} missing books in “${name}”, in series order?`
        : `Request the ${n} missing ${n === 1 ? 'book' : 'books'} in “${name}”? Llibro will search for ${n === 1 ? 'it' : 'each one'}.`
      // Confirmed: send every one even if this panel closes while they're going out.
      if (!(await ask(question))) return
      if (!cancelled) running = true
      for (let i = 0; i < batch.length; i++) {
        const b = batch[i]
        if (showing()) message = `Requesting ${i + 1} of ${n}…`
        try {
          const r = await api.createRequest(b.asin, { bookTitle: b.title, authors: b.authors, narrators: b.narrators })
          if (fresh === 0) pending = r.status === 'pending'
          fresh++
          paint({ ...b, status: 'requested', requestId: r.id })
        } catch (e) {
          const err = e instanceof ApiError ? e : new ApiError((e as Error).message || 'Request failed', 0)
          if (err.status === 409 && /have/i.test(err.message)) {
            owned++
            paint({ ...b, status: 'available' })
          } else if (err.status === 409) {
            already++
            paint({ ...b, status: 'requested' })
          } else if (err.status === 429) {
            quotaMsg = err.message
            break
          } else {
            failed.push(`${b.title}: ${err.message}`)
          }
        }
      }
      if (!showing()) return
      const bits: string[] = []
      if (fresh) {
        const word = fresh === 1 ? 'book' : 'books'
        const them = fresh === 1 ? 'it' : 'them'
        bits.push(pending ? `Requested ${fresh} ${word}. An admin will approve ${them}.` : `Requested ${fresh} ${word}. Llibro is searching for ${them} now.`)
      } else if (already) {
        bits.push(already === 1 ? 'That book is already requested.' : 'Those books are already requested.')
      }
      if (owned) bits.push(owned === 1 ? 'One is already in your library.' : `${owned} are already in your library.`)
      if (quotaMsg) bits.push(quotaMsg)
      else if (failed.length === 1) bits.push(failed[0])
      else if (failed.length) bits.push(`${failed.length} couldn't be requested.`)
      message = bits.join(' ')
      messageBad = fresh === 0 && already === 0 && owned === 0 && (!!quotaMsg || failed.length > 0)
    } finally {
      // The panel may be gone. Skip its state, but the requests already sent stand.
      if (!cancelled && changed.length) onRequested?.(changed)
      if (cancelled || op !== busyEpoch) return
      running = false
      busy = false
      onBusy?.(false)
    }
  }

  // The panel owns the button. This only tells it whether the action exists,
  // and what to say under the buttons after a click.
  $effect(() => {
    const count = missing.length
    const usedUp = requestsLeft === 0
    const action: SeriesAction | null =
      books.length > 1 && count > 0
        ? {
            count,
            label: running ? 'Requesting…' : count === 1 ? 'Request Missing' : 'Request All Missing',
            ariaLabel: `Request ${count === 1 ? 'the missing book' : `all ${count} missing books`} in ${name}`,
            disabled: busy || usedUp,
            hint: usedUp ? "You've used your requests" : undefined,
            run: () => {
              void requestMissing()
            },
          }
        : null
    onActions?.({ action, message, messageBad })
  })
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
            disabled={!!me || busy}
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
