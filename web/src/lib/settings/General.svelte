<!-- Settings → General: app address, logging, and what's fixed in the container. -->
<script lang="ts">
  import { untrack } from 'svelte'
  import type { GeneralSettings } from '../api'
  import PrefsForm from './PrefsForm.svelte'
  import ApiKey from './ApiKey.svelte'

  let { cur }: { cur: GeneralSettings } = $props()
  let publicUrl = $state(untrack(() => cur.publicUrl))
  let logLevel = $state(untrack(() => cur.logLevel))
  const levelNames: Record<string, string> = { debug: 'Debug', info: 'Info', warn: 'Warning', error: 'Error' }
</script>

<PrefsForm title="Application" changes={() => ({ publicUrl, logLevel })}>
  <div class="grid gap-5 sm:grid-cols-2">
    <label class="field">
      <span class="label">App URL</span>
      <input bind:value={publicUrl} placeholder="https://llibro.example.com" class="input" />
      <span class="hint">The address people use to reach Llibro. Used for Plex sign-in, secure cookies and links in notifications. Leave empty to use whatever address the browser is on.</span>
    </label>
    <label class="field">
      <span class="label">Log Level</span>
      <select bind:value={logLevel} class="input">
        {#each cur.logLevels as l}<option value={l}>{levelNames[l] ?? l}</option>{/each}
      </select>
      <span class="hint">Debug shows every step; Info logs one line per change.</span>
    </label>
  </div>
</PrefsForm>

<section class="mb-10">
  <h2 class="shelf-title mb-1">Set in the Container</h2>
  <p class="mb-3 max-w-2xl text-sm text-ink-3">Llibro needs these before it starts, so they live in your compose file. Change them there and restart the container.</p>
  <dl class="card divide-y divide-subtle text-sm">
    {#each [
      ['Database', cur.env.database],
      ['Config Folder', cur.env.configDir],
      ['Port', String(cur.env.port)],
      ['Runs As', cur.env.puid ? `User ${cur.env.puid}, group ${cur.env.pgid}` : 'The container user'],
      ['Plex Server Lock', cur.env.plexServerId ? `Only server ${cur.env.plexServerId}` : 'Not locked (set PLEX_SERVER_ID)'],
      ['Encryption Key', cur.env.secretKeyEnv ? 'From LLIBRO_SECRET_KEY' : 'Generated and kept in the database'],
    ] as [k, v]}
      <div class="flex flex-wrap gap-x-6 gap-y-0.5 px-5 py-3">
        <dt class="w-40 shrink-0 text-ink-3">{k}</dt>
        <dd class="path min-w-0 flex-1">{v}</dd>
      </div>
    {/each}
  </dl>
</section>

<ApiKey />
