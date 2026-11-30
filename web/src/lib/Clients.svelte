<!-- Settings → Download clients: qBittorrent and SABnzbd. -->
<script lang="ts">
  import { ask } from './ask.svelte'
  import { api, type ClientKind, type DownloadClient } from './api'
  import { thumb } from './motion'

  let list = $state<DownloadClient[]>([])
  let error = $state('')
  let editing = $state<Partial<DownloadClient> | null>(null)
  let testResult = $state('')
  let busy = $state(false)

  const kinds: { id: ClientKind; label: string; hint: string }[] = [
    { id: 'qbittorrent', label: 'qBittorrent', hint: 'The Web UI address, like http://qbittorrent:8080. Username and password only if qBittorrent asks for them.' },
    { id: 'sabnzbd', label: 'SABnzbd', hint: 'The address, like http://sabnzbd:8080, and the API key from Config → General.' },
  ]

  async function load() {
    try {
      list = (await api.clients()).clients
    } catch (e) {
      error = (e as Error).message
    }
  }
  $effect(() => {
    load()
  })

  async function test() {
    if (!editing) return
    busy = true
    testResult = ''
    try {
      const r = await api.testClient(editing)
      testResult = r.ok ? 'Connected.' : `Failed: ${r.error}`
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
      await api.saveClient(editing)
      editing = null
      await load()
    } catch (e) {
      error = (e as Error).message
    }
  }

  async function toggle(c: DownloadClient) {
    await api.saveClient({ ...c, enabled: !c.enabled, password: '', apiKey: '' }).catch((e) => (error = e.message))
    load()
  }

  async function remove(c: DownloadClient) {
    if (!(await ask(`Remove ${c.name}?`))) return
    await api.deleteClient(c.id).catch((e) => (error = e.message))
    load()
  }
</script>

<section class="mb-10">
  <div class="mb-3 flex items-center gap-3">
    <h2 class="shelf-title">Download Clients</h2>
    {#if !editing}<button class="btn-secondary btn-sm ml-auto" onclick={() => ((editing = { kind: 'qbittorrent', name: '', url: '', category: 'llibro', enabled: true }), (testResult = ''))}>Add Client</button>{/if}
  </div>
  {#if error}<p class="mb-3 text-sm text-bad" role="alert">{error}</p>{/if}

  {#if list.length}
    <ul class="card mb-4 divide-y divide-subtle">
      {#each list as c (c.id)}
        <li class="flex flex-wrap items-center gap-x-4 gap-y-2 p-4">
          <div class="min-w-0 flex-1 basis-48">
            <div class="font-medium" class:text-ink-3={!c.enabled}>{c.name}</div>
            <div class="path text-xs text-ink-3">{c.url} · Category {c.category}</div>
          </div>
          <button class="btn-secondary btn-sm" onclick={() => ((editing = { ...c, password: '', apiKey: '' }), (testResult = ''))}>Edit</button>
          <button class="btn-secondary btn-sm danger" onclick={() => remove(c)}>Remove</button>
          <input type="checkbox" class="switch" checked={c.enabled} onchange={() => toggle(c)} aria-label="{c.name} enabled" title={c.enabled ? 'Enabled' : 'Disabled'} />
        </li>
      {/each}
    </ul>
  {:else if !editing}
    <p class="card mb-4 p-6 text-center text-sm text-ink-2">No download clients yet. Add qBittorrent for torrents and SABnzbd for Usenet.</p>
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
        {#if editing.kind === 'qbittorrent'}
          <label class="field">
            <span class="label">Username</span>
            <input bind:value={editing.username} placeholder="Optional" autocomplete="off" class="input" />
          </label>
          <label class="field">
            <span class="label">Password {#if editing.hasPassword}<span class="pill ml-1 bg-ok/15 text-ok">Saved</span>{/if}</span>
            <input bind:value={editing.password} type="password" placeholder={editing.hasPassword ? 'Leave empty to keep the saved password' : 'Optional'} autocomplete="off" class="input" />
          </label>
        {:else}
          <label class="field">
            <span class="label">API Key {#if editing.hasKey}<span class="pill ml-1 bg-ok/15 text-ok">Saved</span>{/if}</span>
            <input bind:value={editing.apiKey} type="password" placeholder={editing.hasKey ? 'Leave empty to keep the saved key' : ''} autocomplete="off" class="input" />
          </label>
        {/if}
        <label class="field">
          <span class="label">Category</span>
          <input bind:value={editing.category} class="input" />
          <span class="hint">Llibro only touches downloads in this category.</span>
        </label>
      </div>
      <div class="flex flex-wrap items-center gap-3 border-t border-subtle pt-4">
        <button class="btn-primary">Save</button>
        <button type="button" class="btn-secondary" onclick={test} disabled={busy}>{busy ? 'Testing…' : 'Test'}</button>
        <button type="button" class="btn-secondary" onclick={() => (editing = null)}>Cancel</button>
        {#if testResult}<span class="text-sm" role="status" class:text-ok={testResult === 'Connected.'} class:text-bad={testResult !== 'Connected.'}>{testResult}</span>{/if}
      </div>
    </form>
  {/if}
</section>
