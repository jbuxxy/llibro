<!-- Library scan status and the Scan button (top of Cleanup). -->
<script lang="ts">
  import { countTo } from './motion'
  import { ago, api, type LibraryStatus } from './api'

  let { onScanned }: { onScanned?: () => void } = $props()
  let status = $state<LibraryStatus | null>(null)
  let error = $state('')

  async function load() {
    try {
      status = await api.libraryStatus()
      error = ''
    } catch (e) {
      error = (e as Error).message
    }
  }

  async function scan() {
    await api.scanLibrary()
    status = status && { ...status, running: true }
  }

  $effect(() => {
    load()
    const t = setInterval(async () => {
      if (!status?.running) return
      const s = await api.libraryStatus().catch(() => null)
      if (s) {
        status = s
        if (!s.running) onScanned?.()
      }
    }, 2000)
    return () => clearInterval(t)
  })
</script>

{#if error}<p class="card mb-4 p-4 text-sm text-bad" role="alert">{error}</p>{/if}
{#if status}
  <section class="card mb-8 flex flex-wrap items-center gap-x-10 gap-y-4 p-5">
    <dl class="flex flex-wrap gap-x-10 gap-y-4">
      <div>
        <dt class="text-xs text-ink-3">Books</dt>
        <dd class="num text-2xl">{#if status.disk}<span use:countTo={status.disk.books}></span>{:else}—{/if}</dd>
      </div>
      <div>
        <dt class="text-xs text-ink-3">Folders</dt>
        <dd class="num text-2xl">{#if status.disk}<span use:countTo={status.disk.folders}></span>{:else}—{/if}</dd>
      </div>
      <div>
        <dt class="text-xs text-ink-3">Audiobookshelf</dt>
        <dd class="mt-1.5 text-sm">{status.absEnabled ? `${status.abs?.folders ?? 0} items` : 'Not Connected'}</dd>
      </div>
      <div>
        <dt class="text-xs text-ink-3">Last Scan</dt>
        <dd class="mt-1.5 text-sm">{status.running ? 'Scanning…' : ago(status.lastScan)}</dd>
      </div>
    </dl>
    <button class="btn-secondary ml-auto" onclick={scan} disabled={status.running}>
      {status.running ? 'Scanning…' : 'Scan Library'}
    </button>
    {#if status.lastError}<p class="w-full text-sm text-bad" role="alert">{status.lastError}</p>{/if}
  </section>
{/if}
