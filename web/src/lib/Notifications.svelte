<!-- Settings → Notifications. One pill per service in a scrolling row (a dot
     marks those set up); the chosen one's fields show below, with its own
     Save, Send Test and Remove. What to be told about is shared, in its own
     card. -->
<script lang="ts">
  import { rise } from './motion'
  import { api, type AlertEvent, type NotificationSettings, type NotifyService } from './api'

  let cur = $state<NotificationSettings | null>(null)
  let service = $state<NotifyService>('ntfy')
  // Plain fields are shown as saved; secrets start blank (blank keeps them).
  let f = $state({
    ntfyUrl: '',
    ntfyToken: '',
    discordWebhook: '',
    pushoverUser: '',
    pushoverToken: '',
    telegramToken: '',
    telegramChat: '',
    gotifyUrl: '',
    gotifyToken: '',
    webhookUrl: '',
    slackWebhook: '',
    matrixUrl: '',
    matrixToken: '',
    matrixRoom: '',
    smtpHost: '',
    smtpPort: null as number | null, // empty = the security setting's usual port
    smtpSecurity: 'starttls',
    smtpUser: '',
    smtpPassword: '',
    emailFrom: '',
    emailTo: '',
  })
  let events = $state<AlertEvent[]>([])
  let busy = $state(false)
  // Feedback stays with what it's about: the service card, or Notify When.
  let msg = $state<{ where: 'service' | 'events'; text: string; bad: boolean } | null>(null)

  const services: { id: NotifyService; label: string }[] = [
    { id: 'ntfy', label: 'ntfy' },
    { id: 'discord', label: 'Discord' },
    { id: 'pushover', label: 'Pushover' },
    { id: 'telegram', label: 'Telegram' },
    { id: 'gotify', label: 'Gotify' },
    { id: 'email', label: 'Email' },
    { id: 'slack', label: 'Slack' },
    { id: 'matrix', label: 'Matrix' },
    { id: 'webhook', label: 'Webhook' },
  ]
  const eventLabels: { id: AlertEvent; label: string }[] = [
    { id: 'pending', label: 'Request Needs Approval' },
    { id: 'available', label: 'Book Added to Library' },
    { id: 'failed', label: 'Request Failed' },
    { id: 'decision', label: 'Download Needs a Decision' },
  ]
  const isOn = (s: NotifyService) => !!cur?.configured?.includes(s)

  // The fields shown as saved (not secret). Every save sends them, so the
  // services not on screen stay as they are.
  const plain = (n: NotificationSettings) => ({
    ntfyUrl: n.ntfyUrl,
    telegramChat: n.telegramChat,
    gotifyUrl: n.gotifyUrl,
    matrixUrl: n.matrixUrl,
    matrixRoom: n.matrixRoom,
    smtpHost: n.smtpHost,
    smtpPort: n.smtpPort || null,
    smtpSecurity: n.smtpSecurity || 'starttls',
    smtpUser: n.smtpUser,
    emailFrom: n.emailFrom,
    emailTo: n.emailTo,
  })

  function apply(n: NotificationSettings, pick = false) {
    cur = n
    events = n.events
    f = {
      ...f,
      ...plain(n),
      ntfyToken: '',
      discordWebhook: '',
      pushoverUser: '',
      pushoverToken: '',
      telegramToken: '',
      gotifyToken: '',
      webhookUrl: '',
      slackWebhook: '',
      matrixToken: '',
      smtpPassword: '',
    }
    if (pick && n.configured?.length) service = n.configured[0]
  }

  $effect(() => {
    api
      .notifications()
      .then((n) => apply(n, true))
      .catch((e) => (msg = { where: 'service', text: e.message, bad: true }))
  })

  function choose(s: NotifyService) {
    const ticked = events // Notify When is its own card: its ticks stay
    if (cur) apply(cur) // unsaved edits to the other service are dropped
    events = ticked
    service = s
    if (msg?.where === 'service') msg = null
  }

  // Each service's own fields. A save sends only the one on screen; the
  // others go as saved (their plain fields as they are, secrets blank =
  // keep), so something half-typed elsewhere can't block or change them.
  const fields: Record<NotifyService, (keyof typeof f)[]> = {
    ntfy: ['ntfyUrl', 'ntfyToken'],
    discord: ['discordWebhook'],
    pushover: ['pushoverUser', 'pushoverToken'],
    telegram: ['telegramToken', 'telegramChat'],
    gotify: ['gotifyUrl', 'gotifyToken'],
    webhook: ['webhookUrl'],
    slack: ['slackWebhook'],
    matrix: ['matrixUrl', 'matrixToken', 'matrixRoom'],
    email: ['smtpHost', 'smtpPort', 'smtpSecurity', 'smtpUser', 'smtpPassword', 'emailFrom', 'emailTo'],
  }

  async function save(where: 'service' | 'events', extra: Record<string, boolean | string> = {}, done = 'Saved.') {
    if (!cur) return
    busy = true
    msg = null
    const body: Record<string, unknown> = { ...plain(cur), events: cur.events }
    if (where === 'service') for (const k of fields[service]) body[k] = f[k]
    else body.events = events
    try {
      apply(await api.saveNotifications({ ...(body as { events: AlertEvent[]; ntfyUrl: string }), ...extra }))
      msg = { where, text: done, bad: false }
    } catch (e) {
      msg = { where, text: (e as Error).message, bad: true }
    } finally {
      busy = false
    }
  }

  async function test() {
    busy = true
    msg = null
    try {
      const r = await api.testNotifications(service)
      msg = r.ok ? { where: 'service', text: 'Test sent. Check it arrived.', bad: false } : { where: 'service', text: r.error ?? 'Test failed', bad: true }
    } catch (e) {
      msg = { where: 'service', text: (e as Error).message, bad: true }
    } finally {
      busy = false
    }
  }

  // Remove the chosen service's settings.
  const clears: Record<NotifyService, Record<string, boolean | string>> = {
    ntfy: { ntfyUrl: '', clearToken: true },
    discord: { clearDiscord: true },
    pushover: { clearPushover: true },
    telegram: { clearTelegram: true, telegramChat: '' },
    gotify: { clearGotify: true, gotifyUrl: '' },
    webhook: { clearWebhook: true },
    slack: { clearSlack: true },
    matrix: { clearMatrix: true },
    email: { clearEmail: true },
  }
  // Keep the chosen pill in view in the scrolling row.
  let row = $state<HTMLElement>()
  $effect(() => {
    void service
    row?.querySelector('[aria-pressed="true"]')?.scrollIntoView({ inline: 'nearest', block: 'nearest', behavior: 'smooth' })
  })
  const label = $derived(services.find((s) => s.id === service)?.label ?? '')
</script>

{#snippet saved(on: boolean)}
  {#if on}<span class="pill ml-1 bg-ok/15 text-ok">Saved</span>{/if}
{/snippet}

<section class="mb-10">
  <h2 class="shelf-title mb-1">Notifications</h2>
  <p class="mb-3 max-w-2xl text-sm text-ink-3">Set up as many services as you like; each one gets every alert ticked under Notify When.</p>
  {#if cur}
    <div class="card mb-6">
      <!-- Scrolls sideways on a phone; the pills bleed to the card's edges. -->
      <div bind:this={row} class="flex gap-2 overflow-x-auto border-b border-subtle px-5 py-3" role="group" aria-label="Notification services">
        {#each services as s}
          <button type="button" class="chip shrink-0" aria-pressed={service === s.id} onclick={() => choose(s.id)}>
            {#if isOn(s.id)}<span class="size-1.5 rounded-full bg-ok" aria-label="set up"></span>{/if}
            {s.label}
          </button>
        {/each}
      </div>

      <form class="space-y-5 p-5" onsubmit={(e) => (e.preventDefault(), save('service'))}>
        {#key service}
          <div in:rise={{ y: 4, duration: 180 }} class="grid gap-5 sm:grid-cols-2">
            {#if service === 'ntfy'}
              <label class="field">
                <span class="label">Topic URL</span>
                <input bind:value={f.ntfyUrl} placeholder="https://ntfy.sh/my-llibro" class="input" />
                <span class="hint">ntfy.sh or your own server, then the topic. Subscribe to the same topic in the ntfy app.</span>
              </label>
              <label class="field">
                <span class="label">Access Token {@render saved(cur.hasNtfyToken)}</span>
                <input bind:value={f.ntfyToken} type="password" autocomplete="off" placeholder={cur.hasNtfyToken ? 'Leave empty to keep the saved token' : ''} class="input" />
                <span class="hint">Only for protected topics.</span>
              </label>
            {:else if service === 'discord'}
              <label class="field sm:col-span-2">
                <span class="label">Webhook URL {@render saved(cur.hasDiscord)}</span>
                <input bind:value={f.discordWebhook} type="password" autocomplete="off" placeholder={cur.hasDiscord ? 'Leave empty to keep the saved webhook' : 'https://discord.com/api/webhooks/…'} class="input" />
                <span class="hint">In Discord: Server Settings → Integrations → Webhooks → New Webhook → Copy Webhook URL.</span>
              </label>
            {:else if service === 'pushover'}
              <label class="field">
                <span class="label">User Key {@render saved(cur.hasPushover)}</span>
                <input bind:value={f.pushoverUser} type="password" autocomplete="off" placeholder={cur.hasPushover ? 'Leave empty to keep the saved key' : ''} class="input" />
                <span class="hint">On pushover.net, at the top of your dashboard once signed in. A group key works too.</span>
              </label>
              <label class="field">
                <span class="label">API Token {@render saved(cur.hasPushover)}</span>
                <input bind:value={f.pushoverToken} type="password" autocomplete="off" placeholder={cur.hasPushover ? 'Leave empty to keep the saved token' : ''} class="input" />
                <span class="hint">On pushover.net: Create an Application/API Token (name it Llibro). New books arrive quietly; the rest alert normally.</span>
              </label>
            {:else if service === 'telegram'}
              <label class="field">
                <span class="label">Bot Token {@render saved(cur.hasTelegram)}</span>
                <input bind:value={f.telegramToken} type="password" autocomplete="off" placeholder={cur.hasTelegram ? 'Leave empty to keep the saved token' : '123456789:ABC…'} class="input" />
                <span class="hint">Message @BotFather in Telegram, send /newbot, and paste the token it gives you.</span>
              </label>
              <label class="field">
                <span class="label">Chat ID</span>
                <input bind:value={f.telegramChat} placeholder="123456789" class="input num" />
                <span class="hint">Message your bot first, then ask @userinfobot for your ID. Groups start with -100; channels can use @name (add the bot as an admin).</span>
              </label>
            {:else if service === 'gotify'}
              <label class="field">
                <span class="label">Server URL</span>
                <input bind:value={f.gotifyUrl} placeholder="https://gotify.example.com" class="input" />
              </label>
              <label class="field">
                <span class="label">App Token {@render saved(cur.hasGotify)}</span>
                <input bind:value={f.gotifyToken} type="password" autocomplete="off" placeholder={cur.hasGotify ? 'Leave empty to keep the saved token' : ''} class="input" />
                <span class="hint">In Gotify: Apps → Create Application (name it Llibro). New books arrive quietly.</span>
              </label>
            {:else if service === 'slack'}
              <label class="field sm:col-span-2">
                <span class="label">Webhook URL {@render saved(cur.hasSlack)}</span>
                <input bind:value={f.slackWebhook} type="password" autocomplete="off" placeholder={cur.hasSlack ? 'Leave empty to keep the saved webhook' : 'https://hooks.slack.com/services/…'} class="input" />
                <span class="hint">At api.slack.com/apps: Create New App → Incoming Webhooks → turn on → Add New Webhook to Workspace, pick the channel, copy the URL.</span>
              </label>
            {:else if service === 'matrix'}
              <label class="field">
                <span class="label">Homeserver</span>
                <input bind:value={f.matrixUrl} placeholder="https://matrix.org" class="input" />
              </label>
              <label class="field">
                <span class="label">Room ID</span>
                <input bind:value={f.matrixRoom} placeholder="!abcdef:matrix.org" class="input" />
                <span class="hint">In Element: Room Settings → Advanced → Internal Room ID. Invite the bot account to the room first.</span>
              </label>
              <label class="field sm:col-span-2">
                <span class="label">Access Token {@render saved(cur.hasMatrix)}</span>
                <input bind:value={f.matrixToken} type="password" autocomplete="off" placeholder={cur.hasMatrix ? 'Leave empty to keep the saved token' : ''} class="input" />
                <span class="hint">Best from a separate bot account: sign in as it in Element, then Settings → Help & About → Access Token.</span>
              </label>
            {:else if service === 'email'}
              <label class="field">
                <span class="label">Mail Server</span>
                <input bind:value={f.smtpHost} placeholder="smtp.gmail.com" class="input" autocapitalize="off" />
              </label>
              <div class="grid grid-cols-[minmax(0,1fr)_6rem] gap-3">
                <label class="field">
                  <span class="label">Security</span>
                  <select
                    bind:value={f.smtpSecurity}
                    class="input"
                    onchange={() => {
                      if (!f.smtpPort || [25, 465, 587].includes(f.smtpPort)) f.smtpPort = null // follow the usual port
                    }}
                  >
                    <option value="starttls">STARTTLS (587)</option>
                    <option value="tls">SSL/TLS (465)</option>
                    <option value="none">None (25)</option>
                  </select>
                </label>
                <label class="field">
                  <span class="label">Port</span>
                  <input bind:value={f.smtpPort} type="number" min="0" max="65535" placeholder="Auto" class="input num" />
                </label>
              </div>
              <label class="field">
                <span class="label">Username</span>
                <input bind:value={f.smtpUser} autocomplete="off" autocapitalize="off" placeholder="Leave empty if the server needs no sign-in" class="input" />
              </label>
              <label class="field">
                <span class="label">Password {@render saved(cur.hasSmtpPassword)}</span>
                <input bind:value={f.smtpPassword} type="password" autocomplete="off" placeholder={cur.hasSmtpPassword ? 'Leave empty to keep the saved password' : ''} class="input" />
                <span class="hint">For Gmail or iCloud, an app password, not your account password.</span>
              </label>
              <label class="field">
                <span class="label">From</span>
                <input bind:value={f.emailFrom} placeholder="Llibro <llibro@example.com>" class="input" autocapitalize="off" />
              </label>
              <label class="field">
                <span class="label">Send To</span>
                <input bind:value={f.emailTo} placeholder="you@example.com" class="input" autocapitalize="off" />
                <span class="hint">Separate several addresses with commas.</span>
              </label>
            {:else}
              <label class="field sm:col-span-2">
                <span class="label">Webhook URL {@render saved(cur.hasWebhook)}</span>
                <input bind:value={f.webhookUrl} type="password" autocomplete="off" placeholder={cur.hasWebhook ? 'Leave empty to keep the saved address' : 'https://…'} class="input" />
                <span class="hint">
                  For anything else: Home Assistant, n8n, Apprise and the like. Llibro POSTs JSON:
                  <span class="path">{'{"event", "title", "body", "url", "app": "llibro"}'}</span>. Events are pending, available, failed, decision and test.
                </span>
              </label>
            {/if}
          </div>
        {/key}
        <div class="flex flex-wrap items-center gap-3 border-t border-subtle pt-4">
          <button class="btn-primary" disabled={busy}>Save</button>
          {#if isOn(service)}
            <button type="button" class="btn-secondary" disabled={busy} onclick={test}>Send Test</button>
            <button type="button" class="btn-secondary danger" disabled={busy} onclick={() => save('service', clears[service], `${label} removed.`)}>Remove {label}</button>
          {/if}
          {#if msg?.where === 'service'}
            <span in:rise={{ y: 4, duration: 200 }} class="text-sm {msg.bad ? 'text-bad' : 'text-ok'}" role={msg.bad ? 'alert' : 'status'}>{msg.text}</span>
          {/if}
        </div>
      </form>
    </div>

    <h3 class="mb-2 text-sm font-semibold">Notify When</h3>
    <form class="card space-y-5 p-5" onsubmit={(e) => (e.preventDefault(), save('events'))}>
      <fieldset class="flex flex-wrap gap-x-6 gap-y-2 text-sm text-ink">
        <legend class="sr-only">Notify When</legend>
        {#each eventLabels as ev}
          <label class="flex items-center gap-2">
            <input type="checkbox" class="size-4 accent-amber-500" value={ev.id} bind:group={events} />
            {ev.label}
          </label>
        {/each}
      </fieldset>
      <div class="flex flex-wrap items-center gap-3 border-t border-subtle pt-4">
        <button class="btn-primary" disabled={busy}>Save</button>
        {#if msg?.where === 'events'}
          <span in:rise={{ y: 4, duration: 200 }} class="text-sm {msg.bad ? 'text-bad' : 'text-ok'}" role={msg.bad ? 'alert' : 'status'}>{msg.text}</span>
        {/if}
      </div>
    </form>
  {:else if msg}
    <p class="card p-4 text-sm text-bad" role="alert">{msg.text}</p>
  {/if}
</section>
