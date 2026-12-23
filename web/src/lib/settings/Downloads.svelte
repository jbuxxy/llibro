<!-- Settings → Downloads: clients, plus how Llibro handles stalls, retries and seeding. -->
<script lang="ts">
  import { untrack } from 'svelte'
  import type { GeneralSettings } from '../api'
  import Clients from '../Clients.svelte'
  import PrefsForm from './PrefsForm.svelte'

  let { cur }: { cur: GeneralSettings } = $props()
  let stallMinutes = $state(untrack(() => cur.stallMinutes))
  let retryHours = $state(untrack(() => cur.retryHours))
  let maxAttempts = $state(untrack(() => cur.maxAttempts))
  let keepSeeding = $state(untrack(() => cur.keepSeeding))
  let seedMinutes = $state(untrack(() => Math.max(0, cur.seedMinutes)))
</script>

<Clients />

<PrefsForm
  title="Download Handling"
  changes={() => ({ stallMinutes: Number(stallMinutes), retryHours: Number(retryHours), maxAttempts: Number(maxAttempts), keepSeeding, seedMinutes: Number(seedMinutes) > 0 ? Number(seedMinutes) : -1 })}
>
  <div class="grid gap-5 sm:grid-cols-3">
    <label class="field">
      <span class="label">Stalled After</span>
      <span class="flex items-center gap-2">
        <input bind:value={stallMinutes} type="number" min="5" max="1440" class="input num w-24" />
        <span class="text-sm text-ink-2">minutes</span>
      </span>
      <span class="hint">With no progress for this long, the release is blocklisted and the next one tried.</span>
    </label>
    <label class="field">
      <span class="label">Search Again After</span>
      <span class="flex items-center gap-2">
        <input bind:value={retryHours} type="number" min="1" max="168" class="input num w-24" />
        <span class="text-sm text-ink-2">hours</span>
      </span>
      <span class="hint">When nothing usable was found yet.</span>
    </label>
    <label class="field">
      <span class="label">Give Up After</span>
      <span class="flex items-center gap-2">
        <input bind:value={maxAttempts} type="number" min="1" max="10" class="input num w-24" />
        <span class="text-sm text-ink-2">failed releases</span>
      </span>
      <span class="hint">Then the request is marked failed, and you're notified.</span>
    </label>
  </div>
  <label class="field">
    <span class="label">Seed Time</span>
    <span class="flex items-center gap-2">
      <input bind:value={seedMinutes} type="number" min="0" max="10080" class="input num w-24" disabled={keepSeeding} />
      <span class="text-sm text-ink-2">minutes after import</span>
    </span>
    <span class="hint">Then Llibro removes the torrent and its files from qBittorrent. 0 removes it as soon as the book is in your library. Usenet downloads are always deleted right after a successful import.</span>
  </label>
  <label class="switch-row">
    <span class="text-sm font-medium">Keep Seeding Torrents</span>
    <input type="checkbox" class="switch" bind:checked={keepSeeding} />
    <span class="switch-note">Never remove finished torrents; qBittorrent's own share limits decide when they go. Overrides Seed Time. MyAnonamouse torrents ignore those limits. With this off they still seed at least 14 days, and so does a finished one Llibro throws away.</span>
  </label>
</PrefsForm>
