<!-- Settings, one section at a time: #/settings/<section>. -->
<script lang="ts">
  import { thumb } from '../lib/motion'
  import type { User } from '../lib/api'
  import { loadPrefs, prefs } from '../lib/prefs.svelte'
  import Indexers from '../lib/Indexers.svelte'
  import Notifications from '../lib/Notifications.svelte'
  import General from '../lib/settings/General.svelte'
  import Library from '../lib/settings/Library.svelte'
  import Audiobookshelf from '../lib/settings/Audiobookshelf.svelte'
  import Downloads from '../lib/settings/Downloads.svelte'
  import Processing from '../lib/settings/Processing.svelte'
  import Requests from '../lib/settings/Requests.svelte'
  import Users from '../lib/settings/Users.svelte'

  let { me }: { me: User } = $props()

  const sections = [
    { id: 'general', label: 'General' },
    { id: 'library', label: 'Library' },
    { id: 'audiobookshelf', label: 'Audiobookshelf' },
    { id: 'indexers', label: 'Indexers' },
    { id: 'downloads', label: 'Downloads' },
    { id: 'processing', label: 'Processing' },
    { id: 'requests', label: 'Requests' },
    { id: 'notifications', label: 'Notifications' },
    { id: 'users', label: 'Users & Sign-In' },
  ] as const
  type Section = (typeof sections)[number]['id']

  const fromHash = (): Section => {
    const id = location.hash.slice(2).split('?')[0].split('/')[1] as Section
    return sections.some((s) => s.id === id) ? id : 'general'
  }
  let section = $state<Section>(fromHash())

  // On phones the sections are a scrolling row: keep the current one in view.
  let nav: HTMLElement | undefined = $state()
  $effect(() => {
    section
    nav?.querySelector('[aria-current="page"]')?.scrollIntoView({ block: 'nearest', inline: 'center' })
  })

  $effect(() => {
    loadPrefs()
    const onHash = () => (section = fromHash())
    addEventListener('hashchange', onHash)
    return () => removeEventListener('hashchange', onHash)
  })
</script>

<!-- Section tabs scroll across the top until there's room for a side list
     (tablets have the app's sidebar too). -->
<div class="flex flex-col gap-6 lg:flex-row lg:items-start lg:gap-10">
  <nav bind:this={nav} aria-label="Settings sections" class="-mx-4 shrink-0 overflow-x-auto px-4 md:-mx-8 md:px-8 lg:sticky lg:top-6 lg:mx-0 lg:w-48 lg:overflow-visible lg:px-0">
    <ul class="flex gap-2 lg:flex-col lg:gap-1" use:thumb={{ selector: '[aria-current="page"]', cls: 'settings-thumb' }}>
      {#each sections as s}
        <li class="relative z-[1] shrink-0">
          <a
            href="#/settings/{s.id}"
            class="settings-link block rounded-lg px-3 py-1.5 text-sm font-medium whitespace-nowrap text-ink-2 hover:text-ink lg:py-2"
            class:active={section === s.id}
            aria-current={section === s.id ? 'page' : undefined}>{s.label}</a
          >
        </li>
      {/each}
    </ul>
  </nav>

  <div class="max-w-4xl min-w-0 flex-1" style="animation: rise 320ms var(--ease-out) backwards">
    {#if section === 'indexers'}
      <Indexers />
    {:else if section === 'notifications'}
      <Notifications />
    {:else if section === 'users'}
      <Users {me} />
    {:else if prefs.error}
      <p class="card p-4 text-sm text-bad" role="alert">{prefs.error}</p>
    {:else if !prefs.cur}
      <p class="text-sm text-ink-3">Loading…</p>
    {:else}
      {#key section}
        {#if section === 'general'}
          <General cur={prefs.cur} />
        {:else if section === 'library'}
          <Library cur={prefs.cur} />
        {:else if section === 'audiobookshelf'}
          <Audiobookshelf cur={prefs.cur} />
        {:else if section === 'downloads'}
          <Downloads cur={prefs.cur} />
        {:else if section === 'processing'}
          <Processing cur={prefs.cur} />
        {:else if section === 'requests'}
          <Requests cur={prefs.cur} />
        {/if}
      {/key}
    {/if}
  </div>
</div>

<style>
  /* Same active treatment as the main navigation. */
  .settings-link {
    border: 1px solid var(--border-subtle);
  }
  .settings-link {
    transition:
      color 160ms,
      border-color 160ms;
  }
  .settings-link.active {
    color: var(--text-primary);
    border-color: transparent;
  }
  /* The sliding highlight (lib/motion.ts thumb). */
  :global(.settings-thumb) {
    border-radius: 0.5rem;
    background: var(--accent-soft);
  }
  @media (min-width: 64rem) {
    .settings-link {
      border-color: transparent;
    }
    :global(.settings-thumb) {
      box-shadow: inset 3px 0 0 var(--accent-primary);
    }
  }
</style>
