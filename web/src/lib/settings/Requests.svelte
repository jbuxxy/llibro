<!-- Settings → Requests: approval and request limits. -->
<script lang="ts">
  import { rise } from '../motion'
  import { untrack } from 'svelte'
  import { api, type GeneralSettings, type Limits } from '../api'
  import PrefsForm from './PrefsForm.svelte'

  let { cur }: { cur: GeneralSettings } = $props()
  let requireApproval = $state(untrack(() => !cur.approveAll))

  let limits = $state<Limits | null>(null)
  let busy = $state(false)
  let message = $state('')
  let error = $state('')
  $effect(() => {
    api.limits().then((l) => (limits = l)).catch((e) => (error = e.message))
  })

  async function saveLimits(e: SubmitEvent) {
    e.preventDefault()
    if (!limits) return
    busy = true
    message = error = ''
    try {
      limits = await api.saveLimits({ count: Number(limits.count), days: Number(limits.days) })
      message = 'Saved.'
      setTimeout(() => (message = ''), 2500)
    } catch (err) {
      error = (err as Error).message
    } finally {
      busy = false
    }
  }
</script>

<PrefsForm title="Approval" changes={() => ({ approveAll: !requireApproval })}>
  <label class="switch-row">
    <span class="text-sm font-medium">Require Approval</span>
    <input type="checkbox" class="switch" bind:checked={requireApproval} />
    <span class="switch-note">Requests wait for an admin before Llibro searches. Admins and people with Auto-Approve (under Users) skip the wait. Off: every request starts right away.</span>
  </label>
</PrefsForm>

<section class="mb-10">
  <h2 class="shelf-title mb-1">Request Limits</h2>
  <p class="mb-3 max-w-2xl text-sm text-ink-3">How many books each person can request. Admins are never limited; give someone their own limit under Users.</p>
  {#if limits}
    <form class="card space-y-5 p-5" onsubmit={saveLimits}>
      <div class="flex flex-wrap gap-5">
        <label class="field">
          <span class="label">Requests per Person</span>
          <input bind:value={limits.count} type="number" min="0" class="input num w-28" />
          <span class="hint">0 means no limit.</span>
        </label>
        <label class="field">
          <span class="label">Period</span>
          <span class="flex items-center gap-2">
            <input bind:value={limits.days} type="number" min="1" max="365" class="input num w-28" />
            <span class="text-sm text-ink-2">days</span>
          </span>
        </label>
      </div>
      <div class="flex flex-wrap items-center gap-3 border-t border-subtle pt-4">
        <button class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Save'}</button>
        {#if message}<span in:rise={{ y: 4, duration: 200 }} class="text-sm text-ok" role="status">{message}</span>{/if}
        {#if error}<span in:rise={{ y: 4, duration: 200 }} class="text-sm text-bad" role="alert">{error}</span>{/if}
      </div>
    </form>
  {:else if error}
    <p class="card p-4 text-sm text-bad" role="alert">{error}</p>
  {/if}
</section>
