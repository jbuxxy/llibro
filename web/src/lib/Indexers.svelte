<!-- Settings → Indexers: Prowlarr (covers all its indexers), Jackett/Torznab, Newznab. -->
<script lang="ts">
  import { ask } from './ask.svelte'
  import { api, type Indexer, type IndexerKind } from './api'
  import { thumb } from './motion'

  let list = $state<Indexer[]>([])
  let error = $state('')
  let editing = $state<Partial<Indexer> | null>(null)
  let testResult = $state('')
  let busy = $state(false)

  const kinds: { id: IndexerKind; label: string; hint: string }[] = [
    { id: 'prowlarr', label: 'Prowlarr', hint: 'Searches every indexer Prowlarr has. URL like http://prowlarr:9696; API key from Prowlarr → Settings → General.' },
    { id: 'torznab', label: 'Torznab / Jackett', hint: 'Paste a Torznab feed URL (in Jackett: Copy Torznab Feed) and its API key.' },
    { id: 'newznab', label: 'Newznab (Usenet)', hint: "The indexer's API URL, like https://api.nzbgeek.info, and your API key." },
  ]

  async function load() {
    try {
      list = (await api.indexers()).indexers
    } catch (e) {
      error = (e as Error).message
    }
  }
  $effect(() => {
    load()
  })

  function add() {
    editing = { kind: 'prowlarr', name: '', url: '', apiKey: '', categories: '3030', priority: 25, enabled: true }
    testResult = ''
  }

  async function test() {
    if (!editing) return
    busy = true
    testResult = ''
    try {
      const r = await api.testIndexer(editing)
      testResult = r.ok ? `Works: ${r.results} results for a sample search.` : `Failed: ${r.error}`
    } catch (e) {
      testResult = `Failed: ${(e as Error).message}`
    } finally {
      busy = false
    }
  }

  async function save(e: SubmitEvent) {
    e.preventDefault()
    if (!editing) return
    error = ''
    try {
      await api.saveIndexer(editing)
      editing = null
      await load()
    } catch (e) {
      error = (e as Error).message
    }
  }

  async function toggle(i: Indexer) {
    await api.saveIndexer({ ...i, enabled: !i.enabled, apiKey: '' }).catch((e) => (error = e.message))
    load()
  }

  async function remove(i: Indexer) {
    if (!(await ask(`Remove ${i.name}?`))) return
    await api.deleteIndexer(i.id).catch((e) => (error = e.message))
    load()
  }
</script>

<section class="mb-10">
  <div class="mb-3 flex items-center gap-3">
    <h2 class="shelf-title">Indexers</h2>
    {#if !editing}<button class="btn-secondary btn-sm ml-auto" onclick={add}>Add Indexer</button>{/if}
  </div>
  {#if error}<p class="mb-3 text-sm text-bad" role="alert">{error}</p>{/if}

  {#if list.length}
    <ul class="card mb-4 divide-y divide-subtle">
      {#each list as i (i.id)}
        <li class="flex flex-wrap items-center gap-x-4 gap-y-2 p-4">
          <div class="min-w-0 flex-1 basis-48">
            <div class="font-medium" class:text-ink-3={!i.enabled}>{i.name}</div>
            <div class="path text-xs text-ink-3">{kinds.find((k) => k.id === i.kind)?.label} · {i.url} · Priority {i.priority}</div>
          </div>
          <button class="btn-secondary btn-sm" onclick={() => ((editing = { ...i, apiKey: '' }), (testResult = ''))}>Edit</button>
          <button class="btn-secondary btn-sm danger" onclick={() => remove(i)}>Remove</button>
          <input type="checkbox" class="switch" checked={i.enabled} onchange={() => toggle(i)} aria-label="{i.name} enabled" title={i.enabled ? 'Enabled' : 'Disabled'} />
        </li>
      {/each}
    </ul>
  {:else if !editing}
    <p class="card mb-4 p-6 text-center text-sm text-ink-2">No indexers yet. Add Prowlarr to search all of its indexers at once.</p>
  {/if}

  {#if editing}
    <form class="card space-y-5 p-5" onsubmit={save}>
      <div class="field">
        <span class="label">Type</span>
        <div class="segmented self-start" use:thumb>
          {#each kinds as k}
            <button type="button" aria-pressed={editing.kind === k.id} onclick={() => editing && (editing.kind = k.id)}>{k.label}</button>
          {/each}
        </div>
        <span class="hint">{kinds.find((k) => k.id === editing?.kind)?.hint}</span>
      </div>
      <div class="grid gap-5 sm:grid-cols-2">
        <label class="field">
          <span class="label">Name</span>
          <input bind:value={editing.name} placeholder="Optional" class="input" />
        </label>
        <label class="field">
          <span class="label">URL</span>
          <input bind:value={editing.url} required class="input" />
        </label>
        <label class="field">
          <span class="label">API Key {#if editing.hasKey}<span class="pill ml-1 bg-ok/15 text-ok">Saved</span>{/if}</span>
          <input bind:value={editing.apiKey} type="password" autocomplete="off" placeholder={editing.hasKey ? 'Leave empty to keep the saved key' : ''} class="input" />
        </label>
        <div class="flex gap-4">
          <label class="field flex-1">
            <span class="label">Categories</span>
            <input bind:value={editing.categories} class="input num" />
          </label>
          <label class="field w-24">
            <span class="label">Priority</span>
            <input bind:value={editing.priority} type="number" min="1" max="50" class="input num" />
          </label>
        </div>
      </div>
      <div class="flex flex-wrap items-center gap-3 border-t border-subtle pt-4">
        <button class="btn-primary">Save</button>
        <button type="button" class="btn-secondary" onclick={test} disabled={busy}>{busy ? 'Testing…' : 'Test'}</button>
        <button type="button" class="btn-secondary" onclick={() => (editing = null)}>Cancel</button>
        {#if testResult}<span class="text-sm" role="status" class:text-ok={testResult.startsWith('Works')} class:text-bad={!testResult.startsWith('Works')}>{testResult}</span>{/if}
      </div>
    </form>
  {/if}
</section>
