<!-- Preview Rename, as in Radarr/Sonarr: library folders and files that
     don't follow Llibro's layout, what they'd become, and a checkbox each. -->
<script lang="ts">
  import { rise } from './motion'
  import { api, type RenameItem } from './api'
  import Sheet from './Sheet.svelte'

  let { onClose, onDone }: { onClose: () => void; onDone: () => void } = $props()

  let items = $state<RenameItem[] | null>(null)
  let picked = $state<Record<string, boolean>>({})
  let error = $state('')
  let message = $state('')
  let busy = $state(false)
  // Each book's outcome once Apply has reached it: shown in place, live.
  let result = $state<Record<string, { ok: boolean; error?: string }>>({})
  let total = $state(0)

  async function load() {
    error = message = ''
    result = {}
    items = null
    try {
      items = (await api.renamePreview()).renames
      picked = Object.fromEntries(items.filter((r) => !r.blocked).map((r) => [r.folder, true]))
    } catch (e) {
      error = (e as Error).message
    }
  }
  load()

  const usable = $derived((items ?? []).filter((r) => !r.blocked && !result[r.folder]?.ok))
  const count = $derived(usable.filter((r) => picked[r.folder]).length)
  const all = $derived(usable.length > 0 && count === usable.length)

  function toggleAll() {
    const on = !all
    picked = Object.fromEntries(usable.map((r) => [r.folder, on]))
  }

  const doneCount = $derived(Object.keys(result).length)

  async function apply() {
    const folders = usable.filter((r) => picked[r.folder]).map((r) => r.folder)
    busy = true
    error = message = ''
    total = folders.length
    result = {}
    try {
      const end = await api.renameApply(folders, (ev) => {
        if (ev.folder) result[ev.folder] = { ok: !!ev.ok, error: ev.error }
      })
      const n = end.renamed ?? 0
      const failed = Object.values(result).filter((r) => !r.ok).length
      message = `Renamed ${n} ${n === 1 ? 'book' : 'books'}${failed ? `; ${failed} failed` : ''}.${n ? ' Audiobookshelf and Plex are rescanning.' : ''}`
      onDone()
    } catch (e) {
      error = (e as Error).message
    } finally {
      busy = false
    }
  }

  // Show only the part of a path that changes, so long paths stay readable.
  function split(from: string, to: string) {
    const a = from.split('/')
    const b = to.split('/')
    let i = 0
    while (i < a.length - 1 && i < b.length - 1 && a[i] === b[i]) i++
    const same = a.slice(0, i).join('/')
    return { same: same ? same + '/' : '', from: a.slice(i).join('/'), to: b.slice(i).join('/') }
  }

</script>

<Sheet {onClose} labelledby="rename-title" class="flex max-h-[92dvh] max-w-3xl flex-col pb-[env(safe-area-inset-bottom)] sm:pb-0">
    <header class="flex items-start gap-3 border-b border-subtle p-5">
      <div class="min-w-0 flex-1">
        <h2 id="rename-title" class="text-lg font-semibold">Preview Rename</h2>
        <p class="mt-1 text-sm text-ink-2">
          Folders, files and album tags that don't follow Llibro's layout:
          <span class="path text-ink">Author/Series/Book N - Title/Title.m4b</span>.
        </p>
      </div>
      <button class="-mt-1 -mr-2 flex size-9 shrink-0 items-center justify-center rounded-lg text-2xl leading-none text-ink-3 hover:bg-elevated hover:text-ink" onclick={onClose} aria-label="Close">×</button>
    </header>

    <div class="min-h-0 flex-1 overflow-y-auto p-5">
      {#if error}<p in:rise={{ y: 4, duration: 200 }} class="mb-4 rounded-lg bg-bad/10 px-3 py-2 text-sm text-bad" role="alert">{error}</p>{/if}
      {#if message}<p in:rise={{ y: 4, duration: 200 }} class="mb-4 rounded-lg bg-elevated px-3 py-2 text-sm text-ink-2" role="status">{message}</p>{/if}

      {#if !items && !error}
        <div class="flex items-center gap-3 py-6 text-sm text-ink-2" aria-busy="true">
          <span class="size-4 animate-spin rounded-full border-2 border-subtle border-t-amber-brand"></span>
          Checking every book against Audible…
        </div>
      {:else if items && !items.length}
        <p class="py-6 text-center text-sm text-ink-2">Every book already follows the layout.</p>
      {:else if items}
        <label class="mb-3 flex items-center gap-3 text-sm text-ink-2">
          <input type="checkbox" class="size-4 accent-amber-brand" checked={all} disabled={busy} onchange={toggleAll} />
          Select All <span class="num text-ink-3">{count} of {usable.length}</span>
        </label>
        <ul class="space-y-2">
          {#each items as r (r.folder)}
            {@const p = split(r.folder, r.newFolder)}
            {@const res = result[r.folder]}
            <li>
              <label
                class="flex gap-3 rounded-lg border p-3 transition-colors {res?.ok ? 'border-ok/40 bg-ok/5' : res ? 'border-bad/40 bg-bad/5' : 'border-subtle bg-elevated/40'} {r.blocked || res?.ok ? '' : 'cursor-pointer'} {r.blocked ? 'opacity-60' : ''}"
              >
                {#if res?.ok}
                  <svg viewBox="0 0 24 24" class="check-draw mt-0.5 size-4 shrink-0 text-ok" aria-label="Renamed"><path d="M5 12.5l4.5 4.5L19 7.5" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round" /></svg>
                {:else if busy && picked[r.folder] && !res}
                  <span class="mt-0.5 size-4 shrink-0 animate-spin rounded-full border-2 border-subtle border-t-amber-brand" aria-label="Waiting"></span>
                {:else}
                  <input type="checkbox" class="mt-0.5 size-4 shrink-0 accent-amber-brand" disabled={!!r.blocked || busy} bind:checked={picked[r.folder]} />
                {/if}
                <span class="min-w-0 flex-1 text-sm">
                  <span class="flex items-baseline gap-2">
                    <span class="min-w-0 flex-1 font-medium">{r.title}</span>
                    {#if res?.ok}<span class="pill shrink-0 text-ok">Renamed</span>{:else if res}<span class="pill shrink-0 text-bad">Failed</span>{/if}
                  </span>
                  {#if res?.ok}
                    <span class="path mt-1 block text-xs text-ink-2">{r.newFolder}{r.newFile ? '/' + r.newFile : ''}</span>
                  {:else if r.newFolder !== r.folder}
                    <span class="path mt-1 block text-xs text-ink-3">{p.same}<span class="text-bad/90 line-through decoration-1">{p.from}</span></span>
                    <span class="path block text-xs text-ink-2">{p.same}<span class="text-ok">{p.to}</span></span>
                  {/if}
                  {#if r.newFile && !res?.ok}
                    <span class="path mt-1 block text-xs text-ink-3"><span class="text-bad/90 line-through decoration-1">{r.file}</span></span>
                    <span class="path block text-xs text-ok">{r.newFile}</span>
                  {/if}
                  {#if r.newAlbum && !res?.ok}
                    <span class="mt-1 block text-xs text-ink-3">Album Tag: <span class="text-bad/90 line-through decoration-1">{r.album || "None"}</span></span>
                    <span class="block text-xs text-ok">{r.newAlbum}</span>
                  {/if}
                  {#if r.blocked}<span class="mt-1 block text-xs text-warn">{r.blocked}</span>{/if}
                  {#if res?.error}<span class="mt-1 block text-xs text-bad">{res.error}</span>{/if}
                </span>
              </label>
            </li>
          {/each}
        </ul>
      {/if}
    </div>

    {#if items?.length}
      <footer class="flex flex-wrap items-center gap-3 border-t border-subtle p-4">
        <p class="min-w-0 flex-1 text-xs text-ink-3" aria-live="polite">
          {busy ? `Renamed ${doneCount} of ${total}…` : doneCount ? '' : 'Audiobookshelf and Plex are told to rescan afterwards.'}
        </p>
        {#if doneCount && !busy}<button class="btn-secondary" onclick={load}>Check Again</button>{/if}
        <button class="btn-secondary" onclick={onClose}>Close</button>
        {#if count > 0 || busy}
          <button class="btn-primary" disabled={busy || count === 0} onclick={apply}>{busy ? 'Renaming…' : `Rename ${count}`}</button>
        {/if}
      </footer>
    {/if}
</Sheet>
