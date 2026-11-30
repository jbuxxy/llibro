<script lang="ts">
  import { collapse, rise } from '../lib/motion'
  import { ask } from '../lib/ask.svelte'
  import { ago, api, bytes, runtime, type CleanupAction, type CleanupKind, type CleanupStatus, type TrashBatch } from '../lib/api'
  import BookRow from '../lib/BookRow.svelte'
  import { requestLabel } from '../lib/status'
  import LibraryStatus from '../lib/LibraryStatus.svelte'

  let actions = $state<CleanupAction[] | null>(null)
  let status = $state<CleanupStatus>({ busy: false, running: [], queued: [] })
  let trash = $state<TrashBatch[]>([])
  let selected = $state<Record<string, boolean>>({})
  let error = $state('')

  // Safe, mechanical fixes start ticked; anything needing judgement doesn't.
  const preselect: CleanupKind[] = ['trash-empty', 'trash-duplicate', 'trash-stray', 'merge', 'fix-label', 'add-chapters']
  const sections: { kinds: CleanupKind[]; title: string; note: string; does: string }[] = [
    { kinds: ['damaged'], does: '', title: 'Damaged Audio', note: "These play for a while and then stop: the audio after that point can't be decoded, so the file itself is broken (often a release that was never fully decrypted). Get a Fresh Copy downloads the same edition again; the damaged copy goes to the trash once the new one is in. Found by the audio check in Settings → Library." },
    { kinds: ['review'], does: "Apply Selected moves the folders ticked Move to Trash to the trash.", title: 'Same Audio Under Different Books', note: 'At least one folder in each group holds the wrong book. Check in Audiobookshelf, then move the wrong one to the trash.' },
    { kinds: ['review-length'], does: "Apply Selected moves copies ticked Move to Trash to the trash. The buttons on each act at once.", title: "Length Doesn't Match Audible", note: "No edition of the book in any English Audible store is this long. Each copy says what looks wrong, and the likely choice is highlighted. Get the Version I Wanted downloads the right edition and then asks whether to keep this copy too. Keep As Is when this copy is right (for example it has bonus material); it isn't flagged again unless the audio changes." },
    { kinds: ['fix-label'], does: "Apply Selected rewrites the narrator and edition in metadata.json and Audiobookshelf.", title: 'Labelled With the Wrong Narrator', note: "The audio's length fits one Audible edition only, and it's not the one on the label (for example tagged Andy Serkis, but exactly as long as Rob Inglis's reading). Fixes the narrator and edition in metadata.json and Audiobookshelf." },
    { kinds: ['add-chapters'], does: "Apply Selected adds Audible's chapters to each ticked book.", title: 'Missing Chapters', note: "No chapters, or placeholders like “Disc 01” or “Part 03”. Audible's chapter list for the same recording fits the audio, so it's added: names and timings, without re-encoding." },
    { kinds: ['compress'], does: "Apply Selected re-encodes each ticked book; the originals go to the trash.", title: 'Larger Than Needed', note: 'Narration at a far higher bitrate than speech needs. Re-encoded at the bitrate set in Settings → Processing, checked, then swapped in place: chapters, cover and your listening progress stay. Full-cast and dramatized editions and surround audio are left alone. Takes a few minutes per book; the originals go to the trash.' },
    { kinds: ['trash-duplicate'], does: "Apply Selected keeps the marked copy and moves the others to the trash.", title: 'Stored More Than Once', note: 'Keeps the best copy (one file, m4b, larger) and moves the rest to the trash.' },
    { kinds: ['merge'], does: "Apply Selected merges each ticked book into one .m4b; the parts go to the trash.", title: 'Split Into Parts', note: 'Merged into one chaptered .m4b in the same folder, so Audiobookshelf keeps the book and your progress.' },
    { kinds: ['trash-empty'], does: "Apply Selected moves the ticked folders to the trash.", title: 'Empty Folders', note: 'No audio. Left behind by earlier imports.' },
    { kinds: ['trash-stray'], does: "Apply Selected moves the ticked ebook files to the trash; the audio stays.", title: 'Ebooks in Book Folders', note: 'Llibro is audiobook-only. Only the ebook files are moved; the audio stays.' },
  ]

  // What's likely wrong with a copy of the wrong length, and the choice that
  // fits: only an unexplained difference (probably an older recording) is
  // worth keeping.
  const causes: Record<string, string> = {
    language: 'Different Language',
    chapters: 'Broken Partway',
    speed: 'Wrong Speed',
    short: 'Too Short',
    long: 'Too Long',
    other: 'Likely an Older Recording',
  }

  // Actions in the current run (from this page or the command line) can't
  // be picked again until it's done.
  const locked = (id: string) => status.running.includes(id) || !!status.queued?.includes(id)
  // The last run's failures, shown on their own rows (not in a banner).
  const failed = $derived(Object.fromEntries((status.last ?? []).filter((x) => !x.ok).map((x) => [x.id, x.error ?? 'failed'])) as Record<string, string>)
  // Done this run: gone from the lists at once (the library rescan that
  // drops them for good follows the run).
  const done = $derived(new Set((status.last ?? []).filter((x) => x.ok && x.id).map((x) => x.id)))
  const pct = (id: string) => (status.progress?.[id] !== undefined ? Math.round((status.progress[id] ?? 0) * 100) : null)
  const working = (id: string) => (status.running.includes(id) ? (pct(id) !== null ? `Working ${pct(id)}%` : 'Working…') : status.queued?.includes(id) ? 'Queued' : '')

  // Feedback stays on the copy it's about: a failure shows in its row, and
  // a row being fetched shows its request's live status until it's done.
  let rowError = $state<Record<string, string>>({})
  let starting = $state<Record<string, boolean>>({})

  // Kept: the row goes (it isn't flagged again unless the audio changes).
  async function keep(ref: string) {
    rowError[ref] = ''
    try {
      await api.acceptLength(ref)
      await load(true)
    } catch (e) {
      rowError[ref] = (e as Error).message
    }
  }

  // Fetch the edition this copy should be. The row follows the request
  // (Searching, Downloading 40%…) and leaves once it's in the library, where
  // the book asks whether to keep this copy too.
  async function rightVersion(ref: string) {
    rowError[ref] = ''
    starting[ref] = true
    try {
      await api.rightVersion(ref)
      await load(true)
    } catch (e) {
      rowError[ref] = (e as Error).message
    } finally {
      starting[ref] = false
    }
  }

  // A damaged copy: fetch the same edition again (replacing it, or beside
  // other versions with a question after). The row follows the request.
  async function freshCopy(ref: string) {
    rowError[ref] = ''
    starting[ref] = true
    try {
      await api.freshCopy(ref)
      await load(true)
    } catch (e) {
      rowError[ref] = (e as Error).message
    } finally {
      starting[ref] = false
    }
  }
  const clock = (sec: number) => `${Math.floor(sec / 3600)}:${String(Math.floor(sec / 60) % 60).padStart(2, '0')}:${String(sec % 60).padStart(2, '0')}`

  const fetching = (a: CleanupAction) =>
    a.replacing === 'downloading' && a.progress ? `Downloading ${Math.round(a.progress * 100)}%` : a.replacing ? requestLabel[a.replacing] : 'Starting'

  async function emptyTrash() {
    const n = trash.reduce((k, b) => k + b.paths.length, 0)
    if (!(await ask(`Permanently delete everything in the trash (${n} item${n === 1 ? '' : 's'})? This can't be undone.`))) return
    try {
      await api.emptyTrash()
      trashNote = { text: 'Trash emptied.', bad: false }
      load(true)
    } catch (e) {
      trashNote = { text: (e as Error).message, bad: true }
    }
  }

  // Ignore: the row leaves the list (and its tick goes); Show Ignored lists
  // them again, each with Bring Back.
  let showIgnored = $state<Record<string, boolean>>({})
  async function ignore(a: CleanupAction, on: boolean) {
    rowError[a.id] = ''
    try {
      await api.ignoreCleanup([a.id], on)
      selected[a.id] = false
      a.ignored = on
      actions = actions ? [...actions] : actions
    } catch (e) {
      rowError[a.id] = (e as Error).message
    }
  }

  const trashFor = (ref: string) => actions?.find((x) => x.kind === 'trash-copy' && x.items[0]?.ref === ref)
  const hours = (sec?: number) => runtime(Math.round((sec ?? 0) / 60))

  // Long lists (ebooks) start collapsed.
  const SHORT = 6
  let expanded = $state<Record<string, boolean>>({})
  function setAll(list: CleanupAction[], on: boolean) {
    for (const a of list) selected[a.id] = on
  }

  async function load(keepSelection = false) {
    try {
      const r = await api.cleanup()
      const fresh = !actions
      actions = r.actions
      status = r.status
      if (fresh || !keepSelection) {
        selected = Object.fromEntries(r.actions.map((a) => [a.id, !a.ignored && preselect.includes(a.kind)]))
      }
      trash = (await api.trash()).trash
      error = ''
    } catch (e) {
      error = (e as Error).message
    }
  }

  $effect(() => {
    load()
    let tick = 0
    const t = setInterval(async () => {
      tick++
      // Rows waiting on a new copy follow it live.
      if (actions?.some((a) => a.replacing) && tick % 2 === 0) load(true)
      if (!status.busy && tick % 5) return // idle: look every 10 s
      if (!status.busy) load(true) // and keep the lists current
      const wasBusy = status.busy
      const st = await api.cleanupStatus().catch(() => null)
      if (st) {
        status = st
        if (wasBusy && !st.busy) {
          load(true) // done rows leave; failed ones stay and say why; your ticks stay
        }
      }
    }, 2000)
    return () => clearInterval(t)
  })

  const chosen = $derived(actions?.filter((a) => selected[a.id] && !a.ignored && !a.kind.startsWith('review') && a.kind !== 'damaged' && !locked(a.id)) ?? [])

  // Shown in the sticky Apply bar, where the eye is: a refused Apply, or a
  // run that failed as a whole (no action to pin it on).
  let applyError = $state('')
  // Emptying or restoring the trash reports in the Trash section.
  let trashNote = $state<{ text: string; bad: boolean } | null>(null)
  const runFailed = $derived((status.last ?? []).find((x) => !x.ok && !x.id)?.error ?? '')

  async function apply() {
    const merges = chosen.filter((a) => a.kind === 'merge').length
    const what = `${chosen.length} change${chosen.length === 1 ? '' : 's'}`
    if (!(await ask(`${status.busy ? `Add ${what} to the running clean-up` : `Apply ${what}`}? Removed files go to the trash for 14 days.${merges ? ' Merging takes a few minutes per book.' : ''}`))) return
    applyError = ''
    try {
      status = await api.applyCleanup(chosen.map((a) => a.id))
    } catch (e) {
      applyError = (e as Error).message
    }
  }

  async function restore(b: TrashBatch) {
    if (!(await ask(`Put back the ${b.paths.length} item(s) moved on ${new Date(b.at).toLocaleString()}?`))) return
    try {
      const r = await api.restoreTrash(b.batch)
      trashNote = { text: `Restored ${r.restored.length}.${r.skipped.length ? ` ${r.skipped.length} left in the trash because something is in their place now.` : ''}`, bad: !!r.skipped.length }
      load()
    } catch (e) {
      trashNote = { text: (e as Error).message, bad: true }
    }
  }
</script>

<LibraryStatus onScanned={() => load(true)} />

{#if error}<p in:rise={{ y: 4, duration: 200 }} class="card mb-4 border-bad/40 p-3 text-sm text-bad" role="alert">{error}</p>{/if}

{#snippet bar(a: CleanupAction, cls = '')}
  {#if status.running.includes(a.id) && pct(a.id) !== null}
    <div class="h-1 overflow-hidden rounded-full bg-elevated {cls}" role="progressbar" aria-valuenow={pct(a.id)} aria-valuemin={0} aria-valuemax={100}>
      <div class="bar-live h-full rounded-full bg-amber-brand transition-[width] duration-700" style:width="{Math.max(2, pct(a.id) ?? 0)}%"></div>
    </div>
  {/if}
{/snippet}

{#snippet failure(a: CleanupAction, cls = '')}
  {#if failed[a.id] && !locked(a.id)}
    <p in:rise={{ y: 4, duration: 200 }} class="text-sm text-bad {cls}" role="alert">Didn't work: {failed[a.id]}</p>
  {/if}
{/snippet}

{#snippet check(a: CleanupAction, label = 'Select')}
  {#if locked(a.id)}
    <span class="shrink-0 text-xs font-medium text-amber-brand">{working(a.id)}</span>
  {:else}
    <input type="checkbox" class="size-4 shrink-0 accent-amber-500" bind:checked={selected[a.id]} aria-label={label} />
  {/if}
{/snippet}

{#if actions && !actions.some((a) => !a.ignored)}
  <p class="card mb-6 p-6 text-center text-sm text-ok">Nothing to clean up. Your library looks tidy.</p>
{:else if actions}
  <div class="sticky top-0 z-10 -mx-4 mb-6 flex items-center gap-3 border-b border-subtle bg-canvas/95 px-4 py-2.5 backdrop-blur md:-mx-8 md:px-8">
    <span class="min-w-0 flex-1 text-sm text-ink-2" role="status">
      {#if status.busy}
        <span class="text-amber-brand">{Math.max(1, status.running.length)} Working</span>
        {#if status.queued?.length}<span class="text-ink-3"> · {status.queued.length} Queued</span>{/if}
        {#if chosen.length}<span class="text-ink-2"> · <span class="num">{chosen.length}</span> selected</span>{/if}
      {:else if applyError || runFailed}
        <span class="text-bad" role="alert">Didn't run: {applyError || runFailed}</span>
      {:else}<span class="num">{chosen.length}</span> selected{/if}
    </span>
    <button class="btn-primary shrink-0" disabled={!chosen.length} onclick={apply} title={status.busy ? 'Added to the end of the running clean-up' : ''}>{status.busy ? 'Add to Queue' : 'Apply Selected'}</button>
  </div>

  {#each sections as sec, i}
    {@const every = actions.filter((a) => sec.kinds.includes(a.kind) && !done.has(a.id))}
    {@const list = every.filter((a) => !a.ignored)}
    {@const hidden = every.filter((a) => a.ignored)}
    {#if list.length || hidden.length}
      <section class="mb-8" style="animation: rise 380ms var(--ease-out) backwards; animation-delay: {i * 60}ms">
        <!-- The title, count and savings wrap among themselves; Select All
             stays on the heading's line, at the right. -->
        <div class="mb-1 flex items-center gap-3">
          <div class="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-3 gap-y-1">
            <h2 class="shelf-title">{sec.title}</h2>
            <span class="num text-sm text-ink-3">{list.length}</span>
            {#if sec.kinds[0] === 'compress' && list.length}
              <span class="text-sm whitespace-nowrap text-ok">Saves {bytes(list.reduce((n, a) => n + (a.saves ?? 0), 0))}</span>
            {/if}
          </div>
          {#if !sec.kinds[0].startsWith('review') && list.length > 1}
            {@const all = list.every((a) => selected[a.id])}
            <button class="btn-secondary btn-sm shrink-0" onclick={() => setAll(list, !all)}>{all ? 'Select None' : 'Select All'}</button>
          {/if}
        </div>
        <p class="max-w-3xl text-sm text-ink-3">{sec.note}</p>
        {#if sec.does}
          <p class="mb-3 max-w-3xl text-sm text-ink-2"><span class="font-medium text-ink">Apply Selected:</span> {sec.does.replace(/^Apply Selected /, '').replace(/^./, (c) => c.toUpperCase())}</p>
        {:else}<div class="mb-3"></div>{/if}

        {#if sec.kinds[0] === 'damaged'}
          <ul class="card divide-y divide-subtle border-bad/40">
            {#each list as a (a.id)}
              {@const c = a.items[0]}
              <li out:collapse class="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
                <div class="min-w-0 flex-1 basis-64"><BookRow copy={c} /></div>
                <span class="num text-xs whitespace-nowrap text-ink-2">Damaged by <span class="text-bad">{clock(c.audioDamage ?? 0)}</span> of {hours(c.audioSec)}</span>
                <div class="flex w-full flex-wrap items-center gap-2">
                  {#if a.replacing || starting[c.ref]}
                    <div in:rise={{ y: 4, duration: 200 }} class="w-full space-y-2" role="status">
                      <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
                        {#key a.replacing}<span class="pill pop-in bg-amber-soft text-amber-brand">{fetching(a)}</span>{/key}
                        <span class="text-sm text-ink-3">Getting a fresh copy. The damaged one goes to the trash once it's in.</span>
                      </div>
                      {#if a.replacing === 'downloading'}
                        <div class="h-1 overflow-hidden rounded-full bg-elevated">
                          <div class="bar-live h-full rounded-full bg-amber-brand transition-[width] duration-700" style:width="{Math.max(2, Math.round((a.progress ?? 0) * 100))}%"></div>
                        </div>
                      {/if}
                    </div>
                  {:else}
                    <button class="btn-primary btn-sm" onclick={() => freshCopy(c.ref)}>Get a Fresh Copy</button>
                    <button class="btn-secondary btn-sm" onclick={() => ignore(a, true)}>Ignore</button>
                  {/if}
                </div>
                {#if rowError[c.ref] || rowError[a.id]}<p in:rise={{ y: 4, duration: 200 }} class="w-full text-sm text-bad" role="alert">{rowError[c.ref] || rowError[a.id]}</p>{/if}
              </li>
            {/each}
          </ul>
          {#if hidden.length}
            <div class="mt-2 flex flex-wrap gap-2">
              {#each hidden as a (a.id)}
                <button class="btn-secondary btn-sm" onclick={() => ignore(a, false)}>Bring Back {a.items[0]?.title}</button>
              {/each}
            </div>
          {/if}
        {:else if sec.kinds[0] === 'review'}
          <div class="space-y-3">
            {#each list as a (a.id)}
              <ul class="card divide-y divide-subtle border-bad/40">
                {#each a.items as c}
                  {@const t = trashFor(c.ref)}
                  <li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
                    <div class="min-w-0 flex-1 basis-64"><BookRow copy={c} path /></div>
                    <span class="num text-xs text-ink-3">{bytes(c.audioBytes)}</span>
                    {#if t}
                      <label class="flex items-center gap-2 text-sm text-ink-2">{@render check(t, `Move ${c.ref} to the trash`)} Move to Trash</label>
                      {@render failure(t, 'w-full')}
                    {/if}
                  </li>
                {/each}
              </ul>
            {/each}
          </div>
        {:else if sec.kinds[0] === 'review-length'}
          <ul class="card divide-y divide-subtle border-warn/40">
            {#each list as a (a.id)}
              {@const c = a.items[0]}
              {@const t = trashFor(c.ref)}
              {@const keepIt = c.lengthCause === 'other'}
              {@const fetchIt = !!c.lengthCause && !keepIt}
              <li out:collapse class="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
                <div class="min-w-0 flex-1 basis-64"><BookRow copy={c} path /></div>
                <span class="num text-xs whitespace-nowrap text-ink-2">{hours(c.audioSec)} <span class="text-ink-3">vs Audible</span> {hours(c.expectedSec)}</span>
                {#if c.lengthCause}
                  <p class="w-full text-sm text-ink-2">
                    <span class="pill mr-1.5 {c.lengthCause === 'other' ? 'bg-elevated text-ink-2' : 'bg-bad/15 text-bad'}">{causes[c.lengthCause]}</span>
                    {c.lengthNote}
                  </p>
                {/if}
                <div class="flex w-full flex-wrap items-center gap-2">
                  {#if a.replacing || starting[c.ref]}
                    <div in:rise={{ y: 4, duration: 200 }} class="w-full space-y-2" role="status">
                      <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
                        {#key a.replacing}<span class="pill pop-in bg-amber-soft text-amber-brand">{fetching(a)}</span>{/key}
                        <span class="text-sm text-ink-3">Getting the version you wanted. When it's in, the book in the Library asks whether to keep this copy too.</span>
                      </div>
                      {#if a.replacing === 'downloading'}
                        <div class="h-1 overflow-hidden rounded-full bg-elevated">
                          <div class="bar-live h-full rounded-full bg-amber-brand transition-[width] duration-700" style:width="{Math.max(2, Math.round((a.progress ?? 0) * 100))}%"></div>
                        </div>
                      {/if}
                    </div>
                  {:else}
                    <button class="{fetchIt ? 'btn-primary' : 'btn-secondary'} btn-sm" onclick={() => rightVersion(c.ref)}>Get the Version I Wanted</button>
                    <button class="{keepIt ? 'btn-primary' : 'btn-secondary'} btn-sm" onclick={() => keep(c.ref)}>Keep As Is</button>
                    {#if t}
                      <label class="ml-auto flex items-center gap-2 text-sm text-ink-2">{@render check(t, `Move ${c.ref} to the trash`)} Move to Trash</label>
                    {/if}
                  {/if}
                </div>
                {#if rowError[c.ref]}<p in:rise={{ y: 4, duration: 200 }} class="w-full text-sm text-bad" role="alert">{rowError[c.ref]}</p>{/if}
                {#if t}{@render failure(t, 'w-full')}{/if}
              </li>
            {/each}
          </ul>
        {:else if sec.kinds[0] === 'trash-duplicate'}
          <div class="space-y-3">
            {#each list as a (a.id)}
              <label out:collapse class="card block cursor-pointer" class:opacity-60={status.running.includes(a.id)}>
                <div class="flex items-center gap-3 border-b border-subtle px-4 py-3">
                  {@render check(a, a.title)}
                  <span class="min-w-0 flex-1 font-medium">{a.items[0]?.title ?? a.title}</span>
                </div>
                <ul class="divide-y divide-subtle">
                  {#if a.keep}
                    <li class="flex items-center gap-3 px-4 py-2.5">
                      <span class="pill w-16 justify-center bg-ok/15 text-ok">Keep</span>
                      <div class="min-w-0 flex-1"><BookRow copy={a.keep} path /></div>
                      <span class="num text-xs text-ink-3">{bytes(a.keep.audioBytes)}</span>
                    </li>
                  {/if}
                  {#each a.items as c}
                    <li class="flex items-center gap-3 px-4 py-2.5">
                      <span class="pill w-16 justify-center bg-elevated text-ink-3">Trash</span>
                      <div class="min-w-0 flex-1"><BookRow copy={c} path /></div>
                      <span class="num text-xs text-ink-3">{bytes(c.audioBytes)}</span>
                    </li>
                  {/each}
                </ul>
                {@render failure(a, 'border-t border-subtle px-4 py-2.5')}
              </label>
            {/each}
          </div>
        {:else}
          {@const shown = [...(expanded[sec.title] ? list : list.slice(0, SHORT)), ...(showIgnored[sec.title] ? hidden : [])]}
          {#if shown.length}
            <ul class="card divide-y divide-subtle">
              {#each shown as a (a.id)}
                {@const c = a.items[0]}
                <li out:collapse>
                  <div class="flex items-start gap-3 px-4 py-3" class:opacity-60={status.running.includes(a.id) || a.ignored}>
                    <label class="flex min-w-0 flex-1 cursor-pointer items-start gap-3">
                      <span class="pt-0.5">
                        {#if a.ignored}<span class="pill bg-elevated text-[10px] text-ink-3">Ignored</span>
                        {:else if locked(a.id)}<span class="block size-4"></span><!-- its state shows on the right -->
                        {:else}{@render check(a, a.title)}{/if}
                      </span>
                      <div class="min-w-0 flex-1">
                        <BookRow copy={c} path={a.kind === 'trash-empty' || a.kind === 'trash-stray'} />
                        {#if a.kind === 'trash-stray'}
                          <div class="path mt-1 text-xs text-ink-2">{a.files?.join(', ')}</div>
                        {/if}
                        {#if a.kind === 'compress' && a.kbps}
                          <div class="num mt-1 flex flex-wrap gap-x-3 text-xs text-ink-2">
                            <span>{a.kbps} → {a.targetKbps} kbps</span>
                            <span>{bytes(c.audioBytes)} → {bytes(c.audioBytes - (a.saves ?? 0))}</span>
                            <span class="text-ok">Saves {bytes(a.saves ?? 0)}</span>
                          </div>
                        {/if}
                        {#if a.kind === 'fix-label'}
                          <div class="mt-1 text-xs text-ink-2">
                            <span class="text-ink-3 line-through">{c.narrator || 'no narrator'}</span> → {c.editionNarrator}
                            <span class="num text-ink-3"> · {hours(c.audioSec)} · {c.editionAsin}</span>
                          </div>
                        {/if}
                        {#if a.kind === 'add-chapters'}
                          <div class="num mt-1 flex flex-wrap gap-x-3 text-xs text-ink-2">
                            <span>
                              Now: {#if !c.chapterCount}no chapters{:else}{c.chapterCount} chapter{c.chapterCount === 1 ? '' : 's'}{#if c.chaptersSample}
                                  <span class="text-ink-3"> (“{c.chaptersSample}”{c.chapterCount > 1 ? '…' : ''})</span>{/if}{/if}
                            </span>
                            <span class="text-ok">Audible: {c.chaptersExpected ? `${c.chaptersExpected} named chapters` : 'named chapters'}</span>
                            <span class="text-ink-3">{hours(c.audioSec)}</span>
                          </div>
                        {/if}
                        {#if a.kind === 'merge'}
                          <div class="num mt-1 text-xs text-ink-3">{c.audioFiles} files · {bytes(c.audioBytes)}</div>
                        {/if}
                      </div>
                    </label>
                    {#if locked(a.id)}
                      <!-- Working 24% / Queued, where Ignore was. -->
                      <span class="num flex h-8 shrink-0 items-center text-xs font-medium whitespace-nowrap text-amber-brand" role="status">{working(a.id)}</span>
                    {:else}
                      <button class="btn-secondary btn-sm shrink-0" onclick={() => ignore(a, !a.ignored)}>{a.ignored ? 'Bring Back' : 'Ignore'}</button>
                    {/if}
                  </div>
                  {@render bar(a, 'mx-4 mb-3 ml-11')}
                  {@render failure(a, 'px-4 pb-3 pl-11')}
                  {#if rowError[a.id]}<p in:rise={{ y: 4, duration: 200 }} class="px-4 pb-3 pl-11 text-sm text-bad" role="alert">{rowError[a.id]}</p>{/if}
                </li>
              {/each}
            </ul>
          {/if}
          <div class="mt-2 flex flex-wrap gap-2">
            {#if list.length > SHORT}
              <button class="btn-secondary btn-sm" onclick={() => (expanded[sec.title] = !expanded[sec.title])}>
                {expanded[sec.title] ? 'Show Fewer' : `Show All ${list.length}`}
              </button>
            {/if}
            {#if hidden.length}
              <button class="btn-secondary btn-sm" onclick={() => (showIgnored[sec.title] = !showIgnored[sec.title])}>
                {showIgnored[sec.title] ? 'Hide Ignored' : `Show ${hidden.length} Ignored`}
              </button>
            {/if}
          </div>
        {/if}
      </section>
    {/if}
  {/each}
{/if}

<section class="mt-10">
  <div class="mb-1 flex items-baseline gap-3">
    <h2 class="shelf-title">Trash</h2>
    {#if trash.length}
      <button class="btn-secondary btn-sm danger ml-auto self-center" onclick={emptyTrash}>Empty Trash</button>
    {/if}
  </div>
  <p class="mb-3 text-sm text-ink-3">Hidden from Audiobookshelf and Plex. Emptied automatically after 14 days.</p>
  {#if trashNote}<p in:rise={{ y: 4, duration: 200 }} class="mb-3 text-sm {trashNote.bad ? 'text-bad' : 'text-ok'}" role="status">{trashNote.text}</p>{/if}
  {#if !trash.length}
    <p class="card p-6 text-center text-sm text-ink-3">The trash is empty.</p>
  {:else}
    <div class="space-y-3">
      {#each trash as b (b.batch)}
        <div class="card p-4">
          <div class="mb-2 flex items-center gap-3">
            <span class="text-sm font-medium">{b.at ? ago(b.at) : b.batch}</span>
            <span class="text-xs text-ink-3">{b.paths.length} item{b.paths.length === 1 ? '' : 's'}</span>
            <button class="btn-secondary btn-sm ml-auto" onclick={() => restore(b)}>Restore</button>
          </div>
          <ul class="space-y-1">
            {#each b.paths.slice(0, 8) as p}<li class="path text-xs text-ink-3">{p}</li>{/each}
            {#if b.paths.length > 8}<li class="text-xs text-ink-3">…and {b.paths.length - 8} more</li>{/if}
          </ul>
        </div>
      {/each}
    </div>
  {/if}
</section>
