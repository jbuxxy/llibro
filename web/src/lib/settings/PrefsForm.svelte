<!-- One Settings card that saves some of the runtime settings. The fields come
     from the children; `changes` returns what to save. -->
<script lang="ts">
  import { rise } from '../motion'
  import type { Snippet } from 'svelte'
  import type { Prefs } from '../api'
  import { savePrefs } from '../prefs.svelte'

  let {
    title,
    note: intro = '',
    changes,
    children,
    actions,
  }: {
    title: string
    note?: string
    changes: () => Partial<Prefs> & { absApiKey?: string; clearAbsKey?: boolean }
    children: Snippet
    actions?: Snippet
  } = $props()

  let busy = $state(false)
  let message = $state('')
  let error = $state('')

  async function submit(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    message = error = ''
    try {
      await savePrefs(changes())
      message = 'Saved.'
      setTimeout(() => (message = ''), 2500)
    } catch (err) {
      error = (err as Error).message
    } finally {
      busy = false
    }
  }
</script>

<section class="mb-10">
  <h2 class="shelf-title mb-1">{title}</h2>
  {#if intro}<p class="mb-3 max-w-2xl text-sm text-ink-3">{intro}</p>{:else}<div class="mb-2"></div>{/if}
  <form class="card space-y-5 p-5" onsubmit={submit}>
    {@render children()}
    <div class="flex flex-wrap items-center gap-3 border-t border-subtle pt-4">
      <button class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Save'}</button>
      {@render actions?.()}
      {#if message}<span in:rise={{ y: 4, duration: 200 }} class="text-sm text-ok" role="status">{message}</span>{/if}
      {#if error}<span in:rise={{ y: 4, duration: 200 }} class="text-sm text-bad" role="alert">{error}</span>{/if}
    </div>
  </form>
</section>
