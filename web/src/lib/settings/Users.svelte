<script lang="ts">
  import { rise } from '../motion'
  import { api, type Methods, type PlexServer, type User } from '../api'

  let { me }: { me: User } = $props()

  let methods = $state<Methods | null>(null)
  let absAvailable = $state(false)
  let users = $state<User[]>([])
  let error = $state('')
  let saved = $state('')

  let plexServer = $state<string | null>(null) // null = still loading
  let linking = $state(false)
  let plexChoices = $state<PlexServer[] | null>(null)

  // An install set up with a password can connect Plex afterwards: the
  // signed-in admin does the Plex sign-in, which links that server to them.
  async function connectPlex() {
    if (linking) return
    linking = true
    error = ''
    // Opened during the click, or popup blockers stop it.
    const win = window.open('', 'plex-auth', 'width=600,height=720')
    try {
      if (!win) {
        error = 'Allow pop-ups for this site to connect Plex, then try again.'
        return
      }
      const { authUrl } = await api.plexStart(false)
      win.location.href = authUrl
      const until = Date.now() + 5 * 60_000
      while (Date.now() < until) {
        const r = await api.plexPoll()
        if (r.status === 'ok') {
          flash('Plex connected.')
          await load()
          return
        }
        if (r.status === 'select-server') {
          plexChoices = r.servers
          return
        }
        await new Promise((res) => setTimeout(res, 1500))
      }
      error = 'Plex sign-in timed out. Try again.'
    } catch (e) {
      error = (e as Error).message
    } finally {
      win?.close()
      linking = false
    }
  }

  async function chooseServer(sv: PlexServer) {
    try {
      await api.plexChooseServer(sv.machineId)
      plexChoices = null
      flash(`Plex connected to ${sv.name}.`)
      await load()
    } catch (e) {
      error = (e as Error).message
      plexChoices = null
    }
  }

  // Blank = the default allowance; a number (0 = unlimited) is personal.
  function setUserLimit(u: User, v: string) {
    saveUser({ ...u, requestLimit: v.trim() === '' ? null : Math.max(0, Number(v)) })
  }

  let newName = $state('')
  let newPass = $state('')
  let newRole = $state<'user' | 'admin'>('user')

  async function load() {
    try {
      const [a, u, m] = await Promise.all([api.authSettings(), api.users(), api.me()])
      plexServer = m.plexServer
      methods = a.methods
      absAvailable = a.absAvailable
      users = u.users
    } catch (e) {
      error = (e as Error).message
    }
  }
  $effect(() => {
    load()
  })

  function flash(msg: string) {
    saved = msg
    setTimeout(() => (saved = ''), 2000)
  }

  async function saveMethods() {
    if (!methods) return
    try {
      methods = (await api.saveAuthSettings(methods)).methods
      flash('Sign-in methods saved.')
    } catch (e) {
      error = (e as Error).message
      load()
    }
  }

  async function saveUser(u: User) {
    error = ''
    try {
      const fresh = await api.updateUser(u)
      users = users.map((x) => (x.id === fresh.id ? fresh : x))
      flash(`${fresh.username} updated.`)
    } catch (e) {
      error = (e as Error).message
      load()
    }
  }

  async function addUser(e: SubmitEvent) {
    e.preventDefault()
    error = ''
    try {
      await api.createUser(newName, newPass, newRole)
      newName = newPass = ''
      newRole = 'user'
      users = (await api.users()).users
      flash('Account created.')
    } catch (e) {
      error = (e as Error).message
    }
  }

  const providerLabel = { plex: 'Plex', abs: 'Audiobookshelf', local: 'Password' }
</script>

{#if error}<p in:rise={{ y: 4, duration: 200 }} class="card mb-4 border-bad/40 p-3 text-sm text-bad" role="alert">{error}</p>{/if}
{#if saved}<p in:rise={{ y: 4, duration: 200 }} class="fixed right-4 bottom-20 z-30 rounded-lg border border-subtle bg-elevated px-4 py-2 text-sm text-ok md:bottom-4" role="status">{saved}</p>{/if}

<section class="mb-10">
  <h2 class="shelf-title mb-1">Sign-In Methods</h2>
  <p class="mb-3 max-w-2xl text-sm text-ink-3">How people get into Llibro. Plex is the main way; the others are for people without access to your Plex server.</p>
  {#if methods}
    <div class="card divide-y divide-subtle">
      <div class="flex flex-wrap items-center gap-4 p-4">
        <div class="min-w-0 flex-1 basis-56">
          <div class="font-medium">Plex</div>
          <div class="text-sm text-ink-3">
            {plexServer === '' ? 'Not connected. Sign in with the Plex account that owns your server to connect it.' : 'Anyone your Plex server is shared with can sign in.'}
          </div>
          {#if plexChoices}
            <div class="mt-3 flex flex-wrap gap-2">
              <span class="w-full text-sm text-ink-2">Which server is Llibro for?</span>
              {#each plexChoices as sv}
                <button class="btn-secondary btn-sm" onclick={() => chooseServer(sv)}>{sv.name}</button>
              {/each}
            </div>
          {/if}
        </div>
        {#if plexServer === null}
          <span class="text-xs text-ink-3">Loading…</span>
        {:else if plexServer}
          <span class="pill bg-ok/15 text-ok">{plexServer}</span>
        {:else}
          <button class="btn-primary btn-sm" onclick={connectPlex} disabled={linking}>
            {linking ? 'Waiting for Plex…' : 'Connect Plex'}
          </button>
        {/if}
      </div>
      <label class="switch-row p-4" class:opacity-60={!absAvailable}>
        <span class="font-medium">Audiobookshelf</span>
        <input type="checkbox" class="switch" bind:checked={methods.abs} disabled={!absAvailable} onchange={saveMethods} />
        <span class="switch-note text-sm">
            {absAvailable ? 'Sign in with an Audiobookshelf username and password.' : 'Connect Audiobookshelf first (Settings → Audiobookshelf).'}
          </span>
      </label>
      <label class="switch-row p-4">
        <span class="font-medium">Local Accounts</span>
        <input type="checkbox" class="switch" bind:checked={methods.local} onchange={saveMethods} />
        <span class="switch-note text-sm">Accounts you create below, for people without Plex.</span>
      </label>
    </div>
  {/if}
</section>

<section>
  <h2 class="shelf-title mb-3">Users <span class="num text-base text-ink-3">{users.length}</span></h2>
  <ul class="card mb-4 divide-y divide-subtle">
    {#each users as u (u.id)}
      <li class="flex flex-wrap items-center gap-x-5 gap-y-3 p-4">
        <div class="flex min-w-0 flex-1 basis-48 items-center gap-3">
          {#if u.thumb}
            <img src={u.thumb} alt="" class="size-9 rounded-full" referrerpolicy="no-referrer" />
          {:else}
            <span class="flex size-9 items-center justify-center rounded-full bg-elevated text-sm text-ink-2">{u.username[0]?.toUpperCase()}</span>
          {/if}
          <div class="min-w-0">
            <div class="truncate font-medium" class:text-ink-3={u.disabled}>
              {u.username}{#if u.id === me.id}<span class="ml-1.5 text-xs font-normal text-ink-3">(you)</span>{/if}
            </div>
            <div class="text-xs text-ink-3">{providerLabel[u.provider]}{u.disabled ? ' · Disabled' : ''}</div>
          </div>
        </div>
        <label class="flex items-center gap-2 text-sm text-ink-2">
          Role
          <select class="input input-sm w-auto" bind:value={u.role} onchange={() => saveUser(u)}>
            <option value="user">User</option>
            <option value="admin">Admin</option>
          </select>
        </label>
        {#if u.role !== 'admin'}
          <label class="flex items-center gap-2 text-sm text-ink-2">
            Limit
            <input
              type="number"
              min="0"
              placeholder="Default"
              value={u.requestLimit ?? ''}
              onchange={(e) => setUserLimit(u, (e.currentTarget as HTMLInputElement).value)}
              class="input input-sm num w-24"
            />
          </label>
          <!-- Admins' requests never wait for approval, so it's only a user setting. -->
          <label class="flex items-center gap-2 text-sm text-ink-2">
            <input type="checkbox" class="switch" bind:checked={u.autoApprove} onchange={() => saveUser(u)} />
            Auto-Approve
          </label>
        {/if}
        <label class="flex items-center gap-2 text-sm text-ink-2" title={u.id === me.id ? "You can't disable yourself" : ''}>
          <input
            type="checkbox"
            class="switch"
            checked={!u.disabled}
            disabled={u.id === me.id}
            onchange={(e) => saveUser({ ...u, disabled: !(e.currentTarget as HTMLInputElement).checked })}
          />
          Active
        </label>
      </li>
    {/each}
  </ul>

  <form class="card space-y-4 p-5" onsubmit={addUser}>
    <h3 class="font-medium">Add Local Account</h3>
    <div class="flex flex-wrap items-end gap-4">
      <label class="field flex-1 basis-40">
        <span class="label">Username</span>
        <input bind:value={newName} required autocomplete="off" class="input" />
      </label>
      <label class="field flex-1 basis-40">
        <span class="label">Password</span>
        <input bind:value={newPass} type="password" required minlength="8" autocomplete="new-password" class="input" />
      </label>
      <label class="field">
        <span class="label">Role</span>
        <select bind:value={newRole} class="input">
          <option value="user">User</option>
          <option value="admin">Admin</option>
        </select>
      </label>
      <button class="btn-primary">Add Account</button>
    </div>
    <p class="text-xs text-ink-3">
      Passwords need at least 8 characters.{#if methods && !methods.local} Turn on Local Accounts above so they can sign in.{/if}
    </p>
  </form>
</section>
