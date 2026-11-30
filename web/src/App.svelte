<script lang="ts">
  import { api, whenSignedOut, type Me, type User } from './lib/api'
  import Wordmark from './Wordmark.svelte'
  import Discover from './pages/Discover.svelte'
  import Library from './pages/Library.svelte'
  import Requests from './pages/Requests.svelte'
  import Cleanup from './pages/Cleanup.svelte'
  import Settings from './pages/Settings.svelte'
  import SignIn from './pages/SignIn.svelte'
  import AskHost from './lib/AskHost.svelte'
  import { rise, thumb } from './lib/motion'

  type Version = { version: string; database: string; uptime: number }

  const pages = [
    { id: 'library', label: 'Library', admin: false, icon: 'M5 4h3v16H5zm5 0h3v16h-3zm5.2.6 2.9-.8 4.1 15.4-2.9.8z' },
    { id: 'discover', label: 'Discover', admin: false, icon: 'M11 4a7 7 0 1 0 4.2 12.6l4.1 4.1 1.4-1.4-4.1-4.1A7 7 0 0 0 11 4Zm0 2a5 5 0 1 1 0 10 5 5 0 0 1 0-10Z' },
    { id: 'requests', label: 'Requests', admin: false, icon: 'M4 5h16v2H4zm0 6h16v2H4zm0 6h10v2H4z' },
    { id: 'cleanup', label: 'Cleanup', admin: true, icon: 'M9 3h6l1 2h4v2H4V5h4zm-3 6h12l-1 12H7z' },
    { id: 'settings', label: 'Settings', admin: true, icon: 'M9.93 4.27 10.52 1.50 13.48 1.50 14.07 4.27 16.00 5.07 18.38 3.53 20.47 5.62 18.93 8.00 19.73 9.93 22.50 10.52 22.50 13.48 19.73 14.07 18.93 16.00 20.47 18.38 18.38 20.47 16.00 18.93 14.07 19.73 13.48 22.50 10.52 22.50 9.93 19.73 8.00 18.93 5.62 20.47 3.53 18.38 5.07 16.00 4.27 14.07 1.50 13.48 1.50 10.52 4.27 9.93 5.07 8.00 3.53 5.62 5.62 3.53 8.00 5.07ZM12 8.6a3.4 3.4 0 1 0 0 6.8a3.4 3.4 0 1 0 0-6.8Z' },
  ] as const
  type Page = (typeof pages)[number]['id']

  // The Plex sign-in window lands back here: it only needs to close.
  const isPlexWindow = new URLSearchParams(location.search).has('plexAuthWindow')
  if (isPlexWindow) window.close()

  let me = $state<Me | null>(null)
  let loadError = $state('')
  const user = $derived(me?.user ?? null)
  const visible = $derived(pages.filter((p) => !p.admin || user?.role === 'admin'))

  const fromHash = (): Page => {
    const h = location.hash.slice(2).split(/[?/]/)[0] as Page
    return pages.some((p) => p.id === h) ? h : 'library'
  }
  let page = $state<Page>(fromHash())
  let info = $state<Version | null>(null)

  const loadInfo = () =>
    api
      .version()
      .then((v) => (info = v))
      .catch(() => {})

  async function loadMe() {
    try {
      me = await api.me()
      loadError = ''
    } catch (e) {
      loadError = (e as Error).message
    }
  }

  function signedIn(u: User) {
    if (me) me = { ...me, user: u, setup: false }
    loadInfo()
  }

  async function signOut() {
    await api.logout().catch(() => {})
    await loadMe()
  }

  // While Llibro can't be reached, retry on its own until it answers.
  $effect(() => {
    if (!loadError) return
    const t = setInterval(loadMe, 5000)
    return () => clearInterval(t)
  })

  $effect(() => {
    if (isPlexWindow) return
    whenSignedOut(loadMe)
    loadMe()
    loadInfo()
    const onHash = () => (page = fromHash())
    addEventListener('hashchange', onHash)
    return () => removeEventListener('hashchange', onHash)
  })

  // Regular users never land on admin pages.
  const current = $derived(visible.some((p) => p.id === page) ? page : 'library')
  const title = $derived(pages.find((p) => p.id === current)!.label)
</script>

{#if isPlexWindow}
  <p class="p-8 text-center text-sm text-ink-2">Signed in to Plex. You can close this window.</p>
{:else if loadError}
  <!-- Not reachable (restarting, or the network dropped): keep trying. -->
  <div class="flex min-h-dvh flex-col items-center justify-center gap-4 px-6 text-center">
    <img src="/icon-192.png" alt="" width="72" height="72" class="size-18 opacity-80" />
    <h1 class="text-lg font-semibold">Can't Reach Llibro</h1>
    <p class="max-w-xs text-sm text-ink-2">It may be restarting after an update, or your connection dropped. Trying again every few seconds.</p>
    <button class="btn-secondary" onclick={loadMe}>Try Again</button>
  </div>
{:else if !me}
  <!-- loading -->
{:else if !user}
  <SignIn {me} onSignedIn={signedIn} />
{:else}
  <div class="flex min-h-dvh">
    <!-- Sidebar (desktop) -->
    <aside class="hidden w-56 shrink-0 flex-col gap-6 border-r border-subtle bg-surface px-4 py-5 md:flex">
      <a href="#/library" class="flex items-center gap-2.5 px-2">
        <img src="/logo-64.png" alt="" width="32" height="32" class="size-8" />
        <Wordmark />
      </a>
      <nav class="flex flex-col gap-1" use:thumb={{ selector: '[aria-current="page"]', bar: 'left' }}>
        {#each visible as p}
          <a
            href="#/{p.id}"
            class="nav-row flex items-center gap-3 rounded-lg px-3 py-2 text-sm font-medium text-ink-2 hover:bg-elevated hover:text-ink"
            class:active={current === p.id}
            aria-current={current === p.id ? 'page' : undefined}
          >
            <svg viewBox="0 0 24 24" class="size-5 fill-current" aria-hidden="true"><path d={p.icon} /></svg>
            {p.label}
          </a>
        {/each}
      </nav>
      <div class="mt-auto flex flex-col gap-3 px-2">
        <div class="flex items-center gap-2.5">
          {#if user.thumb}
            <img src={user.thumb} alt="" class="size-8 rounded-full" referrerpolicy="no-referrer" />
          {:else}
            <span class="flex size-8 items-center justify-center rounded-full bg-elevated text-sm text-ink-2">{user.username[0]?.toUpperCase()}</span>
          {/if}
          <div class="min-w-0 flex-1">
            <div class="truncate text-sm">{user.username}</div>
            <button class="text-xs text-ink-3 hover:text-ink-2" onclick={signOut}>Sign Out</button>
          </div>
        </div>
        {#if info && user.role === 'admin'}<div class="text-xs text-ink-3"><span class="num">v{info.version}</span> · {info.database}</div>{/if}
      </div>
    </aside>

    <div class="flex min-w-0 flex-1 flex-col">
      <!-- Top bar (mobile) -->
      <header class="flex h-14 items-center gap-2 border-b border-subtle bg-surface px-4 md:hidden">
        <img src="/logo-64.png" alt="" width="28" height="28" class="size-7" />
        <Wordmark size={24} />
        <button class="ml-auto text-xs text-ink-3" onclick={signOut}>Sign Out</button>
      </header>

      <main class="flex-1 px-4 py-6 pb-[calc(6rem+env(safe-area-inset-bottom))] md:px-8 md:pb-8">
        <!-- Arriving on a page: its title rises in and its content cascades in
             (each page's own stagger). Animating the whole page at once would
             make one huge layer of a long page and stall a phone. -->
        {#key current}
        <div>
        <h1 class="page-title mb-6" in:rise={{ duration: 260, y: 10 }}>{title}</h1>
        {#if current === 'discover'}
          <Discover admin={user.role === 'admin'} />
        {:else if current === 'requests'}
          <Requests admin={user.role === 'admin'} />
        {:else if current === 'library'}
          <Library admin={user.role === 'admin'} />
        {:else if current === 'cleanup'}
          <Cleanup />
        {:else if current === 'settings'}
          <Settings me={user} />
        {:else}
          <section class="card p-6 text-sm text-ink-2">Coming soon.</section>
        {/if}
        </div>
        {/key}
      </main>
    </div>

    <!-- Bottom nav (mobile) -->
    <!-- 64px of buttons, plus the phone's home-indicator space below them. -->
    <nav
      class="bottom-nav fixed inset-x-0 bottom-0 z-10 flex border-t border-subtle bg-surface pb-[env(safe-area-inset-bottom)] md:hidden"
      use:thumb={{ selector: '[aria-current="page"]', bar: 'top' }}
    >
      {#each visible as p}
        <a
          href="#/{p.id}"
          class="flex h-16 min-w-0 flex-1 flex-col items-center justify-center gap-1 text-[0.6875rem] font-semibold text-ink-3 transition-colors"
          class:text-amber-brand={current === p.id}
          aria-current={current === p.id ? 'page' : undefined}
        >
          <svg viewBox="0 0 24 24" class="size-6 shrink-0 fill-current" aria-hidden="true"><path d={p.icon} /></svg>
          {p.label}
        </a>
      {/each}
    </nav>
  </div>
{/if}

<style>
  /* Active nav row: accent-soft background + 3px amber left bar (style guide §5). */
  .nav-row {
    position: relative;
    z-index: 1;
    transition: color 160ms;
  }
  .nav-row.active {
    color: var(--text-primary);
  }
  /* Without the sliding highlight (lib/motion.ts thumb), the row carries its own. */
  nav:not(:has(> .thumb)) > .nav-row.active {
    background: var(--accent-soft);
    box-shadow: inset 3px 0 0 var(--accent-primary);
  }
  /* The bottom nav's chosen icon gives a little hop. */
  .bottom-nav a[aria-current='page'] svg {
    animation: pop 320ms var(--ease-spring);
  }
</style>

<AskHost />
