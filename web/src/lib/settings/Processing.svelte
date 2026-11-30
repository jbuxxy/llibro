<!-- Settings → Processing: building the .m4b. -->
<script lang="ts">
  import { untrack } from 'svelte'
  import type { GeneralSettings } from '../api'
  import PrefsForm from './PrefsForm.svelte'

  let { cur }: { cur: GeneralSettings } = $props()
  let workDir = $state(untrack(() => cur.workDir))
  let maxKbps = $state(untrack(() => cur.maxKbps))
  let compressKbps = $state(untrack(() => cur.compressKbps ?? 0))
  const compressRates = [0, 48, 64, 80, 96]
  let audnexus = $state(untrack(() => !cur.skipAudnexus))
  const rates = [64, 96, 128, 160, 192, 256]
</script>

<PrefsForm
  title="Processing"
  note="Every download becomes one chaptered, tagged .m4b. AAC audio is copied as it is; MP3, FLAC and other formats are converted."
  changes={() => ({ workDir, maxKbps: Number(maxKbps), compressKbps: Number(compressKbps), skipAudnexus: !audnexus })}
>
  <div class="grid gap-5 sm:grid-cols-2">
    <label class="field">
      <span class="label">Work Folder</span>
      <input bind:value={workDir} required class="input num" />
      <span class="hint">Scratch space while building. Fastest on the same disk as your downloads.</span>
    </label>
    <label class="field">
      <span class="label">Maximum Bitrate</span>
      <select bind:value={maxKbps} class="input">
        {#each rates.includes(cur.maxKbps) ? rates : [...rates, cur.maxKbps].sort((a, b) => a - b) as r}
          <option value={r}>{r} kbps{r === 128 ? ' (default)' : ''}</option>
        {/each}
      </select>
      <span class="hint">The cap for converted books that aren't compressed: full-cast, dramatized and surround editions, or every book when compression is off. Lower sources keep their own bitrate.</span>
    </label>
    <label class="field">
      <span class="label">Compress Narration To</span>
      <select bind:value={compressKbps} class="input">
        {#each compressRates as r}
          <option value={r}>{r ? `${r} kbps${r === 64 ? ' (recommended)' : ''}` : 'Off'}</option>
        {/each}
      </select>
      <span class="hint">New books well above this are re-encoded down, and Cleanup offers the same for books you have. Speech sounds the same at 64 kbps. Full-cast and dramatized editions and surround audio are left alone.</span>
    </label>
  </div>
  <label class="switch-row">
    <span class="text-sm font-medium">Chapter Names from Audnexus</span>
    <input type="checkbox" class="switch" bind:checked={audnexus} />
    <span class="switch-note">Uses Audible's chapter titles and timings when the recording matches. Off: chapters come from the files themselves.</span>
  </label>
</PrefsForm>
