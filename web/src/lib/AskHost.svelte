<!-- The confirmation dialog (see ask.svelte.ts). Mounted once in App. -->
<script lang="ts">
  import { answer, dialog } from './ask.svelte'
  import Sheet from './Sheet.svelte'

  let yesButton: HTMLButtonElement | undefined = $state()
  $effect(() => {
    if (dialog.current) yesButton?.focus()
  })
</script>

{#if dialog.current}
  <Sheet onClose={() => answer(false)} alert z="z-50" labelledby="ask-message" class="max-w-md p-5 pb-[calc(1.25rem+env(safe-area-inset-bottom))] sm:pb-5">
      <p id="ask-message" class="text-[0.9375rem] leading-relaxed text-ink">{dialog.current.message}</p>
      <div class="mt-5 flex gap-3 sm:justify-end">
        <button class="btn-secondary flex-1 sm:flex-none" onclick={() => answer(false)}>No</button>
        <button
          bind:this={yesButton}
          class="flex-1 sm:flex-none {dialog.current.danger ? 'btn-primary !bg-bad hover:!bg-bad/85 !text-ink' : 'btn-primary'}"
          onclick={() => answer(true)}>Yes</button
        >
      </div>
  </Sheet>
{/if}
