<script lang="ts">
  import { ApiError, api, type Me, type PlexServer, type User } from '../lib/api'
  import Wordmark from '../Wordmark.svelte'

  let { me, onSignedIn }: { me: Me; onSignedIn: (u: User) => void } = $props()

  let busy = $state(false)
  let error = $state('')
  let servers = $state<PlexServer[] | null>(null)
  let mode = $state<'plex' | 'local' | 'abs' | 'setup-local'>('plex')
  let username = $state('')
  let password = $state('')

  // The sign-in on offer: one Plex code behind both the button and the QR code,
  // and a short one to type at plex.tv/link.
  let offer: { authUrl: string; at: number } | null = null
  let qr = $state('')
  let linkCode = $state('')
  let turn = 0 // a newer code, or leaving the page, ends the older poll
  $effect(() => () => void turn++)

  async function makeOffer(sameTab = false) {
    const mine = ++turn
    offer = null
    qr = linkCode = ''
    const r = await api.plexStart(sameTab)
    if (mine !== turn) return r.authUrl
    offer = { authUrl: r.authUrl, at: Date.now() }
    linkCode = r.linkCode
    poll()
    import('qrcode')
      .then((m) => m.default.toString(r.qrUrl, { type: 'svg', margin: 2 }))
      .then((svg) => mine === turn && (qr = `data:image/svg+xml,${encodeURIComponent(svg)}`))
      .catch(() => {}) // the button still works
    return r.authUrl
  }

  async function newCode() {
    error = ''
    try {
      await makeOffer()
    } catch (e) {
      error = (e as Error).message
    }
  }

  async function poll() {
    const mine = turn
    const until = Date.now() + 9 * 60_000 // just inside the code's 10 minutes
    const failures: string[] = []
    try {
      while (Date.now() < until) {
        let r
        try {
          r = await api.plexPoll()
          failures.length = 0
        } catch (e) {
          // The page polls for as long as it's open, so ride out a short
          // outage (a laptop waking up, Llibro restarting).
          failures.push((e as Error).message)
          const passing = !(e instanceof ApiError) || e.status === 0 || e.status === 429 || e.status >= 500
          if (!passing || failures.length > 4) throw new Error(failures[0])
          r = { status: 'pending' as const }
        }
        if (mine !== turn) return
        if (r.status === 'ok') return onSignedIn(r.user)
        if (r.status === 'select-server') {
          servers = r.servers
          busy = false
          return
        }
        await new Promise((res) => setTimeout(res, 2000))
        if (mine !== turn) return
      }
      while (document.hidden) {
        await new Promise((res) => setTimeout(res, 2000))
        if (mine !== turn) return
      }
      busy = false
      makeOffer().catch(() => {}) // a fresh code in its place
    } catch (e) {
      if (mine !== turn) return
      turn++
      offer = null
      qr = linkCode = ''
      busy = false
      error = (e as Error).message
    }
  }

  async function plex() {
    error = ''
    // Open the window during the click, or popup blockers stop it.
    const win = window.open('', 'plex-auth', 'width=600,height=720')
    try {
      if (!win) {
        // No popups (car browsers, some in-app views): use this tab.
        location.href = await makeOffer(true)
        return
      }
      // An older code may run out during the sign-in
      const fresh = offer && Date.now() - offer.at < 4 * 60_000
      win.location.href = fresh ? offer!.authUrl : await makeOffer()
      busy = true
    } catch (e) {
      win?.close()
      error = (e as Error).message
    }
  }

  async function choose(s: PlexServer) {
    busy = true
    error = ''
    try {
      const r = await api.plexChooseServer(s.machineId)
      onSignedIn(r.user)
    } catch (e) {
      error = (e as Error).message
      servers = null
    } finally {
      busy = false
    }
  }

  async function passwordSubmit(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    error = ''
    try {
      const r =
        mode === 'setup-local'
          ? await api.setupLocal(username, password)
          : await api.passwordLogin(mode === 'abs' ? 'abs' : 'local', username, password)
      onSignedIn(r.user)
    } catch (e) {
      error = (e as Error).message
    } finally {
      busy = false
    }
  }

  // Back from Plex in the same tab: carry on where we left off.
  $effect(() => {
    const q = new URLSearchParams(location.search)
    if (q.has('plexAuthReturn')) {
      history.replaceState(null, '', location.pathname + location.hash)
      busy = true
      poll()
    } else if (!q.has('plexAuthWindow')) {
      makeOffer().catch(() => {}) // Plex can't be reached: the button says so
    }
  })
</script>

<div class="flex min-h-dvh items-center justify-center px-4 py-10">
  <!-- Logo, name and the sign-in card rise in one after another. -->
  <div class="stagger w-full {mode === 'plex' && !servers ? 'max-w-sm md:max-w-3xl' : 'max-w-sm'}">
    <div class="mb-8 flex flex-col items-center gap-3" style:--i={0}>
      <img src="/icon-192.png" alt="" width="96" height="96" class="size-24" />
      <Wordmark size={40} />
    </div>

    <div class="card p-6" style:--i={3}>
      {#if servers}
        <h1 class="mb-1 text-center text-lg font-semibold">Which Server Is Llibro For?</h1>
        <p class="mb-5 text-center text-sm text-ink-2">You own more than one Plex server. Anyone who can use the one you pick can sign in.</p>
        <div class="space-y-2">
          {#each servers as s}
            <button
              class="btn-secondary btn-lg w-full justify-start"
              disabled={busy}
              onclick={() => choose(s)}
            >
              {s.name}
            </button>
          {/each}
        </div>
      {:else if mode === 'plex'}
        <div class="grid gap-6 md:grid-cols-[1fr_auto_1fr] md:items-center">
          <div>
            {#if me.setup}
              <h1 class="mb-1 text-center text-lg font-semibold">Set Up Llibro</h1>
              <p class="mb-5 text-center text-sm text-ink-2">Sign in with the Plex account that owns your server. You'll be the admin.</p>
            {:else}
              <h1 class="mb-1 text-center text-lg font-semibold">Welcome Back</h1>
              <p class="mb-5 text-center text-sm text-ink-2">Sign in{me.plexServer ? ` with your ${me.plexServer} Plex account` : ''} to request audiobooks.</p>
            {/if}
            <button class="btn-primary btn-lg w-full" onclick={plex} disabled={busy}>
              {busy ? 'Waiting for Plex…' : 'Sign In with Plex'}
            </button>
            {#if busy}
              <p class="mt-3 text-center text-xs text-ink-3">Finish signing in in the Plex window.</p>
            {/if}

            {#if me.methods.abs || me.methods.local || me.setup}
              <div class="mt-5 flex flex-col items-center gap-2 border-t border-subtle pt-4 text-sm">
                {#if me.methods.abs}
                  <button class="text-ink-2 hover:text-ink" onclick={() => (mode = 'abs')}>Sign In with Audiobookshelf</button>
                {/if}
                {#if me.methods.local}
                  <button class="text-ink-2 hover:text-ink" onclick={() => (mode = 'local')}>Sign In with a Password</button>
                {/if}
                {#if me.setup}
                  <button class="text-ink-3 hover:text-ink-2" onclick={() => (mode = 'setup-local')}>No Plex? Use a Username and Password</button>
                {/if}
              </div>
            {/if}
          </div>
          <div class="flex items-center gap-3 text-sm text-ink-3 before:flex-1 before:border-t before:border-subtle after:flex-1 after:border-t after:border-subtle md:h-full md:flex-col md:before:border-t-0 md:before:border-l md:after:border-t-0 md:after:border-l">
            Or
          </div>
          <div class="flex flex-col items-center gap-3 text-center">
            <h2 class="text-lg font-semibold">Scan with Your Phone</h2>
            <div class="grid size-56 place-items-center overflow-hidden rounded-lg border border-subtle">
              {#if qr}
                <img src={qr} alt="QR code that opens Plex sign-in on your phone" class="size-full" />
              {:else if error}
                <button class="btn-secondary" onclick={newCode}>Get a New Code</button>
              {/if}
            </div>
            {#if linkCode}
              <p class="text-sm text-ink-2">Or go to <a class="text-amber-brand hover:underline" href="https://plex.tv/link" target="_blank" rel="noopener">plex.tv/link</a> and enter</p>
              <p class="flex gap-2">
                {#each linkCode as ch}<span class="num grid h-12 w-10 place-items-center rounded-lg border border-subtle bg-elevated text-2xl font-bold">{ch}</span>{/each}
              </p>
            {/if}
          </div>
        </div>
      {:else}
        <h1 class="mb-5 text-center text-lg font-semibold">
          {mode === 'abs' ? 'Sign In with Audiobookshelf' : mode === 'setup-local' ? 'Create the Admin Account' : 'Sign In'}
        </h1>
        <form class="space-y-4" onsubmit={passwordSubmit}>
          <label class="field">
            <span class="label">Username</span>
            <input bind:value={username} autocomplete="username" required class="input input-lg" />
          </label>
          <label class="field">
            <span class="label">Password</span>
            <input
              bind:value={password}
              type="password"
              autocomplete={mode === 'setup-local' ? 'new-password' : 'current-password'}
              minlength={mode === 'setup-local' ? 8 : undefined}
              required
              class="input input-lg"
            />
            {#if mode === 'setup-local'}<span class="hint">At least 8 characters.</span>{/if}
          </label>
          <button class="btn-primary btn-lg w-full" disabled={busy}>
            {mode === 'setup-local' ? 'Create Account' : 'Sign In'}
          </button>
        </form>
        <button class="btn-text mt-4 w-full text-center" onclick={() => ((mode = 'plex'), (error = ''))}>Back</button>
      {/if}

      {#if error}<p class="mt-4 text-center text-sm text-bad" role="alert">{error}</p>{/if}
    </div>
  </div>
</div>
