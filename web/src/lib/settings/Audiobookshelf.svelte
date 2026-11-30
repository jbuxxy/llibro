<!-- Settings → Audiobookshelf: connection used for library sync, rescans and sign-in. -->
<script lang="ts">
  import { rise } from '../motion'
  import { ask } from '../ask.svelte'
  import { untrack } from 'svelte'
  import { api, type GeneralSettings } from '../api'
  import { savePrefs } from '../prefs.svelte'
  import PrefsForm from './PrefsForm.svelte'

  let { cur }: { cur: GeneralSettings } = $props()
  let absUrl = $state(untrack(() => cur.absUrl))
  let absKey = $state('')
  let testing = $state(false)
  let result = $state<{ ok: boolean; text: string } | null>(null)

  async function test() {
    testing = true
    result = null
    try {
      const r = await api.testABS(absUrl, absKey)
      result = r.ok
        ? { ok: true, text: `Connected. Found ${r.libraries} book librar${r.libraries === 1 ? 'y' : 'ies'}.` }
        : { ok: false, text: r.error ?? 'Test failed.' }
    } catch (e) {
      result = { ok: false, text: (e as Error).message }
    } finally {
      testing = false
    }
  }

  async function disconnect() {
    if (!(await ask('Disconnect Audiobookshelf? Library sync and Audiobookshelf sign-in stop.'))) return
    try {
      await savePrefs({ absUrl: '', clearAbsKey: true })
      absUrl = absKey = ''
      result = null
    } catch (e) {
      result = { ok: false, text: (e as Error).message }
    }
  }
</script>

<PrefsForm
  title="Audiobookshelf"
  note="Optional. Llibro reads your Audiobookshelf library to spot books you already have, asks it to rescan after each import, and can let people sign in with their Audiobookshelf accounts."
  changes={() => ({ absUrl, absApiKey: absKey })}
>
  <div class="grid gap-5 sm:grid-cols-2">
    <label class="field">
      <span class="label">URL</span>
      <input bind:value={absUrl} placeholder="http://audiobookshelf:13378" class="input" />
    </label>
    <label class="field">
      <span class="label">API Key {#if cur.hasAbsKey}<span class="pill ml-1 bg-ok/15 text-ok">Saved</span>{/if}</span>
      <input bind:value={absKey} type="password" autocomplete="off" placeholder={cur.hasAbsKey ? 'Leave empty to keep the saved key' : ''} class="input" />
      <span class="hint">In Audiobookshelf: Settings → API Keys. An admin key, so Llibro can start scans.</span>
    </label>
  </div>
  {#if result}<p in:rise={{ y: 4, duration: 200 }} class="text-sm" class:text-ok={result.ok} class:text-bad={!result.ok} role="status">{result.text}</p>{/if}
  {#snippet actions()}
    <button type="button" class="btn-secondary" disabled={testing || !absUrl} onclick={test}>{testing ? 'Testing…' : 'Test'}</button>
    {#if cur.hasAbsKey || cur.absUrl}<button type="button" class="btn-secondary danger" onclick={disconnect}>Disconnect</button>{/if}
  {/snippet}
</PrefsForm>
