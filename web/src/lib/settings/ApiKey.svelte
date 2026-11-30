<!-- Settings → General → API Key: what other apps (a dashboard's
     "recommended" row) use to read Llibro's recommendations. -->
<script lang="ts">
  import { rise } from '../motion'
  import { ask } from '../ask.svelte'
  import { api } from '../api'

  let key = $state('')
  let feed = $state('')
  let shown = $state(false)
  let copied = $state('')
  let error = $state('')

  $effect(() => {
    api
      .apiKey()
      .then((r) => ((key = r.key), (feed = r.feed)))
      .catch((e) => (error = (e as Error).message))
  })

  async function copy(text: string, what: string) {
    try {
      await navigator.clipboard.writeText(text)
      copied = what
      setTimeout(() => (copied = ''), 1500)
    } catch {
      shown = true
    }
  }

  async function regenerate() {
    if (!(await ask('Make a new API key? Apps using the current one stop working until you give them the new one.'))) return
    try {
      const r = await api.regenerateApiKey()
      key = r.key
      shown = true
    } catch (e) {
      error = (e as Error).message
    }
  }
</script>

<section class="card mt-6 p-5">
  <h2 class="font-semibold">API Key</h2>
  <p class="mt-1 text-sm text-ink-2">
    For other apps, like a dashboard's recommended row. They read Discover's recommendations from the feed below, sending the key as an
    <span class="path text-ink">X-Api-Key</span> header. Add <span class="path text-ink">?plexId=</span> with someone's Plex account ID for their own picks.
  </p>
  {#if error}<p in:rise={{ y: 4, duration: 200 }} class="mt-3 text-sm text-bad" role="alert">{error}</p>{/if}
  <div class="mt-4 grid gap-4">
    <div class="field">
      <span class="label">Key</span>
      <div class="flex gap-2">
        <input class="input num min-w-0 flex-1" readonly value={shown ? key : key ? '•'.repeat(24) : ''} aria-label="API key" />
        <button class="btn-secondary shrink-0" onclick={() => (shown = !shown)}>{shown ? 'Hide' : 'Show'}</button>
        <button class="btn-secondary shrink-0" disabled={!key} onclick={() => copy(key, 'key')}>{#key copied === 'key'}<span class:pop-in={copied === 'key'}>{copied === 'key' ? 'Copied' : 'Copy'}</span>{/key}</button>
      </div>
    </div>
    <div class="field">
      <span class="label">Recommendations Feed</span>
      <div class="flex gap-2">
        <input class="input path min-w-0 flex-1" readonly value={feed} aria-label="Recommendations feed URL" />
        <button class="btn-secondary shrink-0" disabled={!feed} onclick={() => copy(feed, 'feed')}>{#key copied === 'feed'}<span class:pop-in={copied === 'feed'}>{copied === 'feed' ? 'Copied' : 'Copy'}</span>{/key}</button>
      </div>
    </div>
  </div>
  <button class="btn-secondary btn-sm mt-4" onclick={regenerate}>Make a New Key</button>
</section>
