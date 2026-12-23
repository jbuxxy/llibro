// Typed calls to Llibro's API.

export type Series = { asin?: string; name: string; sequence?: string }

export type Product = {
  asin: string
  title: string
  subtitle?: string
  authors: string[]
  narrators: string[]
  series?: Series[]
  runtimeMin: number
  language?: string
  abridged?: boolean
  releaseDate?: string
  publisher?: string
  summary?: string
  coverUrl?: string
}

export type SearchResult = Product & { bookId?: number; requestId?: number; extra?: boolean; status: 'available' | 'other-version' | 'requested' | 'downloading' | 'none' }

export type ScanResult = { folders: number; removed: number; books: number; ms: number }

export type LibraryStatus = {
  running: boolean
  lastScan?: string
  lastError?: string
  disk?: ScanResult
  abs?: ScanResult
  absEnabled: boolean
}

export type Copy = {
  id: number
  source: 'disk' | 'abs'
  ref: string
  bookId?: number
  title: string
  author: string
  asin?: string
  isbn?: string
  audioFiles: number
  audioBytes: number
  formats: string[]
  durationSec: number
  audioSec?: number
  expectedSec?: number
  narrator?: string
  editionNarrator?: string
  editionAsin?: string
  editionSec?: number
  editionRegion?: string
  lengthCause?: 'language' | 'chapters' | 'speed' | 'short' | 'long' | 'other'
  lengthNote?: string
  fingerprint?: string
  stray?: string[]
  chapterCount?: number
  chaptersExpected?: number
  chaptersSample?: string
  audioDamage?: number // seconds where the audio stops decoding; 0 = fine
}

export type DuplicateGroup = { bookId: number; title: string; author: string; identical: boolean; copies: Copy[] }

export type Problems = {
  duplicates: DuplicateGroup[]
  misfiled: DuplicateGroup[]
  empty: Copy[]
  multiFile: Copy[]
  stray: Copy[]
  wrongLength: Copy[]
}

export type IndexerKind = 'prowlarr' | 'torznab' | 'newznab'

export type Indexer = {
  id: number
  name: string
  kind: IndexerKind
  url: string
  apiKey?: string
  hasKey?: boolean
  categories: string
  priority: number
  enabled: boolean
}

export type Verdict = {
  title: string
  indexer: string
  protocol: 'torrent' | 'usenet'
  size: number
  seeders: number
  leechers: number
  guid: string
  publishDate: string
  score: number
  reject?: string
  format: string
  kbps?: number
  collection?: boolean
  noPeers?: boolean
  note?: string
  minutes?: number
}

export type Releases = { releases: Verdict[]; errors?: string[] }

export type RequestStatus =
  | 'pending'
  | 'searching'
  | 'waiting'
  | 'downloading'
  | 'downloaded'
  | 'processing'
  | 'available'
  | 'failed'
  | 'cancelled'
  | 'denied'

export type BookRequest = {
  id: number
  bookId: number
  userId?: number
  username?: string
  asin: string
  title: string
  authors: string[]
  narrators: string[]
  series?: Series[]
  runtimeMin: number
  coverUrl?: string
  status: RequestStatus
  detail?: string
  attempts: number
  createdAt: number
  updatedAt: number
  replace?: boolean
  addVersion?: boolean
  note?: string
  nextSearchAt?: number
  download?: { id: number; title: string; indexer: string; protocol: string; size: number; status: string; progress: number; error?: string }
}

// Preview Rename: a library folder (and maybe its file) and what it'd become.
export type RenameItem = { folder: string; newFolder: string; file?: string; newFile?: string; album?: string; newAlbum?: string; title: string; blocked?: string }

// One book's result while a rename runs; the last line has done set.
export type RenameEvent = { folder?: string; ok?: boolean; error?: string; done?: boolean; renamed?: number }

// renameApply renames the given folders, reporting each one as the server
// finishes it (the response streams one JSON line per book).
async function renameApply(folders: string[], onEvent: (e: RenameEvent) => void): Promise<RenameEvent> {
  let res: Response
  try {
    res = await fetch('/api/library/rename', send('POST', { folders }))
  } catch {
    throw new ApiError("Can't reach Llibro", 0)
  }
  if (!res.ok || !res.body) {
    const body = await res.json().catch(() => ({}))
    if (res.status === 401) onSignedOut()
    throw new ApiError(body.error ?? `Request failed (${res.status})`, res.status)
  }
  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
  let buf = ''
  let last: RenameEvent = { done: true, renamed: 0 }
  for (;;) {
    const { value, done } = await reader.read()
    if (value) buf += value
    let nl: number
    while ((nl = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, nl).trim()
      buf = buf.slice(nl + 1)
      if (!line) continue
      const ev = JSON.parse(line) as RenameEvent
      if (ev.done) last = ev
      else onEvent(ev)
    }
    if (done) break
  }
  return last
}

// Match Missing Series: an Audiobookshelf book with no series.
export type SeriesGap = { id: string; title: string; author: string }

// One book's Quick Match result; the last line has done set.
export type SeriesEvent = { id?: string; ok?: boolean; series?: string; error?: string; done?: boolean; matched?: number }

// seriesMatch quick-matches the given Audiobookshelf books, reporting each as
// the server finishes it (one JSON line per book).
async function seriesMatch(ids: string[], onEvent: (e: SeriesEvent) => void): Promise<SeriesEvent> {
  let res: Response
  try {
    res = await fetch('/api/library/series-match', send('POST', { ids }))
  } catch {
    throw new ApiError("Can't reach Llibro", 0)
  }
  if (!res.ok || !res.body) {
    const body = await res.json().catch(() => ({}))
    if (res.status === 401) onSignedOut()
    throw new ApiError(body.error ?? `Request failed (${res.status})`, res.status)
  }
  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
  let buf = ''
  let last: SeriesEvent = { done: true, matched: 0 }
  for (;;) {
    const { value, done } = await reader.read()
    if (value) buf += value
    let nl: number
    while ((nl = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, nl).trim()
      buf = buf.slice(nl + 1)
      if (!line) continue
      const ev = JSON.parse(line) as SeriesEvent
      if (ev.done) last = ev
      else onEvent(ev)
    }
    if (done) break
  }
  return last
}

// A keep-or-delete question about a copy that isn't the version asked for.
export type Decision = { id: number; bookId: number; requestId?: number; folder: string; reason: string; kind?: 'length' | 'wrong-version' | 'extra' | ''; createdAt: number }

// One copy of a book in the library: a narration, or a production of it.
export type Version = {
  edition?: string // "Full Cast", "Dramatized", "Abridged"; none for a plain narration
  item?: number // the copy: its own cover is /api/books/{id}/cover?item=
  folder?: string
  narrator?: string // who reads it, matched by length when possible
  label?: string // what the files say, when that's different
  asin?: string
  seconds?: number
  match?: 'verified' | 'mislabelled' | 'ambiguous' | 'unmatched' | 'noeditions' | ''
  favorite?: boolean // starred: the book shows its cover
}

// A book on the Library page: in the library, requested, or both.
export type LibraryBook = {
  id: number
  title: string
  author: string
  series?: string
  seriesSeq?: string
  asin?: string
  coverUrl?: string
  durationSec?: number
  addedAt: string
  inLibrary: boolean
  folder?: string
  versions: Version[]
  requests: BookRequest[] // active: the book, or more versions of it
  decisions: Decision[] // admins: copies waiting for a keep-or-delete answer
  request?: BookRequest // latest that isn't cancelled or denied
}

export type ClientKind = 'qbittorrent' | 'sabnzbd'

export type DownloadClient = {
  id: number
  name: string
  kind: ClientKind
  url: string
  username?: string
  password?: string
  apiKey?: string
  hasPassword?: boolean
  hasKey?: boolean
  category: string
  enabled: boolean
}

export type CleanupKind = 'trash-empty' | 'trash-stray' | 'trash-duplicate' | 'merge' | 'review' | 'review-length' | 'trash-copy' | 'fix-label' | 'compress' | 'add-chapters' | 'damaged'

export type CleanupAction = {
  id: string
  kind: CleanupKind
  title: string
  detail: string
  keep?: Copy
  items: Copy[]
  files?: string[]
  replacing?: RequestStatus
  progress?: number
  kbps?: number
  targetKbps?: number
  saves?: number
  ignored?: boolean
}

export type CleanupStatus = {
  busy: boolean
  running: string[]
  queued?: string[]
  titles?: Record<string, string>
  progress?: Record<string, number>
  last?: { id: string; ok: boolean; error?: string }[]
}

export type TrashBatch = { batch: string; at: string; paths: string[] }

export type AlertEvent = 'pending' | 'available' | 'failed' | 'decision'

export type NotifyService = 'ntfy' | 'discord' | 'pushover' | 'telegram' | 'gotify' | 'email' | 'slack' | 'matrix' | 'webhook'

export type NotificationSettings = {
  ntfyUrl: string
  hasNtfyToken: boolean
  hasDiscord: boolean
  hasPushover: boolean
  hasTelegram: boolean
  telegramChat: string
  gotifyUrl: string
  hasGotify: boolean
  hasWebhook: boolean
  hasSlack: boolean
  matrixUrl: string
  matrixRoom: string
  hasMatrix: boolean
  smtpHost: string
  smtpPort: number
  smtpSecurity: string
  smtpUser: string
  hasSmtpPassword: boolean
  emailFrom: string
  emailTo: string
  configured: NotifyService[] | null
  events: AlertEvent[]
}

// Settings an admin can change at runtime (everything except what the
// container needs before it starts: see EnvInfo).
export type Prefs = {
  publicUrl: string
  logLevel: string
  mediaDir: string
  audibleRegion: string
  scanHours: number
  trashDays: number
  checkAudio: boolean
  absUrl: string
  stallMinutes: number
  retryHours: number
  maxAttempts: number
  keepSeeding: boolean
  seedMinutes: number // -1: remove right away
  workDir: string
  maxKbps: number
  compressKbps: number
  skipAudnexus: boolean
  approveAll: boolean
}

export type EnvInfo = {
  port: number
  configDir: string
  database: string
  puid: number
  pgid: number
  plexServerId: string
  secretKeyEnv: boolean
}

export type GeneralSettings = Prefs & {
  hasAbsKey: boolean
  regions: string[]
  logLevels: string[]
  env: EnvInfo
}

export class ApiError extends Error {
  constructor(
    message: string,
    public status: number,
  ) {
    super(message)
  }
}

export type User = {
  id: number
  username: string
  email?: string
  thumb?: string
  provider: 'plex' | 'abs' | 'local'
  role: 'admin' | 'user'
  autoApprove: boolean
  disabled: boolean
  requestLimit: number | null
}

export type Quota = { limit: number; days: number; used: number }
export type Limits = { count: number; days: number }

export type Methods = { abs: boolean; local: boolean }

export type Me = { user: User | null; methods: Methods; setup: boolean; plexServer: string }

export type PlexServer = { name: string; machineId: string; owned: boolean }

export type PlexPoll =
  | { status: 'pending' }
  | { status: 'ok'; user: User }
  | { status: 'select-server'; servers: PlexServer[] }

// Called when any request comes back 401 (session expired): App shows sign-in.
let onSignedOut = () => {}
export function whenSignedOut(fn: () => void) {
  onSignedOut = fn
}

// Request actions that are safe to send twice (cancelling a cancelled
// request changes nothing), so they may be retried like reads.
const repeatable = /^\/api\/requests\/\d+\/(cancel|approve|deny|retry)$/

async function call<T>(path: string, init?: RequestInit, timeoutMs = 20000): Promise<T> {
  let res: Response | undefined
  let timedOut = false
  // Reads (and repeatable actions) ride out a short outage: Llibro
  // restarting after an update, a network blip. Other changes are sent once.
  const safe = !init?.method || init.method === 'GET' || repeatable.test(path)
  // Other changes get one more try only when the first fails at once: Safari
  // sends on a connection the proxy has already closed, and that request
  // never reaches Llibro. A slower failure may have been acted on.
  const tries = safe ? 3 : 2
  for (let i = 0; i < tries; i++) {
    const started = Date.now()
    // Never hang: give up on one attempt after timeoutMs (searches pass a
    // longer one), unless the caller has its own abort signal.
    const ctrl = init?.signal ? null : new AbortController()
    const timer = ctrl ? setTimeout(() => ((timedOut = true), ctrl.abort()), timeoutMs) : 0
    try {
      res = await fetch(path, ctrl ? { ...init, signal: ctrl.signal } : init)
      break
    } catch (e) {
      if ((e as Error).name === 'AbortError' && !timedOut) throw e
      if (!safe && (timedOut || Date.now() - started > 1500)) break
      if (i < tries - 1) await new Promise((r) => setTimeout(r, safe ? 1200 * (i + 1) : 300))
    } finally {
      clearTimeout(timer)
    }
  }
  if (!res) throw new ApiError(timedOut ? 'Llibro took too long to answer. Try again.' : "Can't reach Llibro", 0)
  const body = await res.json().catch(() => ({}))
  if (res.status === 401 && !path.startsWith('/api/auth/')) onSignedOut()
  if (!res.ok) throw new ApiError(body.error ?? `Request failed (${res.status})`, res.status)
  return body as T
}

const send = (method: string, body?: unknown): RequestInit => ({
  method,
  headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
  body: body === undefined ? undefined : JSON.stringify(body),
})

// A row of recommendations on Discover.
export type DiscoverShelf = { id: string; title: string; subtitle?: string; items: SearchResult[] }

export const api = {
  discover: () => call<{ shelves: DiscoverShelf[] }>('/api/discover', {}, 180000),
  apiKey: () => call<{ key: string; feed: string }>('/api/settings/api-key'),
  regenerateApiKey: () => call<{ key: string; feed: string }>('/api/settings/api-key', send('POST')),
  search: (q: string, signal?: AbortSignal) =>
    call<{ results: SearchResult[] }>(`/api/search?q=${encodeURIComponent(q)}`, { signal }),
  libraryStatus: () => call<LibraryStatus>('/api/library/status'),
  scanLibrary: () => call<{ queued: boolean }>('/api/library/scan', send('POST')),
  problems: () => call<Problems>('/api/library/problems'),

  me: () => call<Me>('/api/auth/me'),
  plexStart: (sameTab: boolean) =>
    call<{ authUrl: string; qrUrl: string; linkCode: string }>(`/api/auth/plex/start${sameTab ? '?sameTab=1' : ''}`, send('POST')),
  plexPoll: () => call<PlexPoll>('/api/auth/plex/poll'),
  plexChooseServer: (machineId: string) =>
    call<{ status: 'ok'; user: User }>('/api/auth/plex/server', send('POST', { machineId })),
  passwordLogin: (kind: 'local' | 'abs', username: string, password: string) =>
    call<{ status: 'ok'; user: User }>(`/api/auth/${kind}`, send('POST', { username, password })),
  setupLocal: (username: string, password: string) =>
    call<{ status: 'ok'; user: User }>('/api/auth/setup-local', send('POST', { username, password })),
  logout: () => call<{ ok: boolean }>('/api/auth/logout', send('POST')),

  indexers: () => call<{ indexers: Indexer[] }>('/api/indexers'),
  saveIndexer: (i: Partial<Indexer>) =>
    call<Indexer>(i.id ? `/api/indexers/${i.id}` : '/api/indexers', send(i.id ? 'PUT' : 'POST', i)),
  deleteIndexer: (id: number) => call<{ ok: boolean }>(`/api/indexers/${id}`, send('DELETE')),
  testIndexer: (i: Partial<Indexer>) =>
    call<{ ok: boolean; results?: number; error?: string }>('/api/indexers/test', send('POST', i), 60000),
  releases: (asin: string, signal?: AbortSignal, narratorOnly = false, hint?: { title?: string; authors?: string[]; narrators?: string[] }) => {
    const q = new URLSearchParams()
    if (narratorOnly) q.set('narrator', '1')
    if (hint?.title) q.set('title', hint.title)
    for (const a of hint?.authors ?? []) q.append('author', a)
    for (const n of hint?.narrators ?? []) q.append('readBy', n)
    const s = q.toString()
    return call<Releases>(`/api/releases/${encodeURIComponent(asin)}${s ? `?${s}` : ''}`, { signal }, 240000)
  },

  requests: (scope: 'all' | 'mine' = 'all') => call<{ requests: BookRequest[] }>(`/api/requests?scope=${scope}`),
  createRequest: (asin: string, opts: { replace?: boolean; version?: boolean; guid?: string; unblock?: boolean; title?: string; note?: string; bookTitle?: string; authors?: string[]; narrators?: string[] } = {}) =>
    call<BookRequest>('/api/requests', send('POST', { asin, ...opts }), 150000),
  libraryBooks: () => call<{ books: LibraryBook[] }>('/api/library/books'),
  authorImages: () => call<{ images: Record<string, string> }>('/api/library/authors'),
  fixMatch: (folder: string, asin: string) => call<{ ok: boolean; title: string }>('/api/library/match', send('POST', { folder, asin })),
  decide: (id: number, keep: boolean) => call<{ ok: boolean }>('/api/library/decide', send('POST', { id, keep })),
  rightVersion: (folder: string) => call<BookRequest>('/api/library/right-version', send('POST', { folder })),
  freshCopy: (folder: string) => call<BookRequest>('/api/library/fresh-copy', send('POST', { folder })),
  renamePreview: () => call<{ renames: RenameItem[] }>('/api/library/rename', {}, 90000),
  renameApply,
  seriesMissing: () => call<{ books: SeriesGap[] }>('/api/library/series-missing', {}, 90000),
  seriesMatch,
  setFavorite: (folder: string, favorite: boolean) => call<{ ok: boolean }>('/api/library/favorite', send('POST', { folder, favorite }), 30000),
  series: (seriesAsin: string, signal?: AbortSignal, current?: string, name?: string) => {
    const q = new URLSearchParams()
    if (current) q.set('current', current)
    if (name) q.set('name', name)
    const s = q.toString()
    return call<{ books: SearchResult[] }>(`/api/series/${encodeURIComponent(seriesAsin)}${s ? `?${s}` : ''}`, { signal })
  },
  summary: (asin: string, signal?: AbortSignal) => call<{ summary: string; releaseDate?: string; series?: { asin?: string; name: string; sequence?: string }[] }>(`/api/audible/${encodeURIComponent(asin)}/summary`, { signal }),
  deleteFolder: (folder: string) => call<{ ok: boolean }>('/api/library/delete', send('POST', { folder })),
  requestAction: (id: number, action: 'approve' | 'deny' | 'cancel' | 'retry', as?: 'version' | 'replace') =>
    call<BookRequest>(`/api/requests/${id}/${action}`, send('POST', as ? { as } : undefined)),
  searchRequests: (scope: 'all' | 'mine') => call<{ searched: number }>(`/api/requests/search?scope=${scope}`, send('POST')),
  requestReleases: (id: number, signal?: AbortSignal) => call<Releases>(`/api/requests/${id}/releases`, { signal }, 240000),
  grab: (id: number, guid: string, opts: { unblock?: boolean; title?: string } = {}) =>
    call<BookRequest>(`/api/requests/${id}/grab`, send('POST', { guid, ...opts }), 150000),

  clients: () => call<{ clients: DownloadClient[] }>('/api/clients'),
  saveClient: (c: Partial<DownloadClient>) =>
    call<DownloadClient>(c.id ? `/api/clients/${c.id}` : '/api/clients', send(c.id ? 'PUT' : 'POST', c)),
  deleteClient: (id: number) => call<{ ok: boolean }>(`/api/clients/${id}`, send('DELETE')),
  testClient: (c: Partial<DownloadClient>) => call<{ ok: boolean; error?: string }>('/api/clients/test', send('POST', c), 60000),

  cleanup: () => call<{ actions: CleanupAction[]; status: CleanupStatus }>('/api/cleanup'),
  cleanupStatus: () => call<CleanupStatus>('/api/cleanup/status'),
  version: () => call<{ version: string; database: string; uptime: number }>('/api/version'),
  applyCleanup: (ids: string[]) => call<CleanupStatus>('/api/cleanup/apply', send('POST', { ids })),
  ignoreCleanup: (ids: string[], on: boolean) => call<{ ok: boolean }>('/api/cleanup/ignore', send('POST', { ids, on })),
  trash: () => call<{ trash: TrashBatch[] }>('/api/cleanup/trash'),
  emptyTrash: () => call<{ emptied: number }>('/api/cleanup/trash/empty', send('POST', {})),
  acceptLength: (ref: string) => call<{ ok: boolean }>('/api/cleanup/accept-length', send('POST', { ref })),
  restoreTrash: (batch: string) =>
    call<{ restored: string[]; skipped: string[] }>(`/api/cleanup/trash/${encodeURIComponent(batch)}/restore`, send('POST')),

  general: () => call<GeneralSettings>('/api/settings/general'),
  saveGeneral: (b: Prefs & { absApiKey?: string; clearAbsKey?: boolean }) =>
    call<GeneralSettings>('/api/settings/general', send('PUT', b)),
  testABS: (absUrl: string, absApiKey: string) =>
    call<{ ok: boolean; libraries?: number; error?: string }>('/api/settings/general/test-abs', send('POST', { absUrl, absApiKey }), 60000),
  quota: () => call<Quota>('/api/requests/quota'),
  limits: () => call<Limits>('/api/settings/limits'),
  saveLimits: (l: Limits) => call<Limits>('/api/settings/limits', send('PUT', l)),
  notifications: () => call<NotificationSettings>('/api/settings/notifications'),
  saveNotifications: (b: {
    ntfyUrl: string
    ntfyToken?: string
    discordWebhook?: string
    pushoverToken?: string
    pushoverUser?: string
    telegramToken?: string
    telegramChat?: string
    gotifyUrl?: string
    gotifyToken?: string
    webhookUrl?: string
    slackWebhook?: string
    matrixUrl?: string
    matrixToken?: string
    matrixRoom?: string
    smtpHost?: string
    smtpPort?: number | null
    smtpSecurity?: string
    smtpUser?: string
    smtpPassword?: string
    emailFrom?: string
    emailTo?: string
    events: AlertEvent[]
    clearToken?: boolean
    clearDiscord?: boolean
    clearPushover?: boolean
    clearTelegram?: boolean
    clearGotify?: boolean
    clearWebhook?: boolean
    clearSlack?: boolean
    clearMatrix?: boolean
    clearEmail?: boolean
  }) => call<NotificationSettings>('/api/settings/notifications', send('PUT', b)),
  testNotifications: (service?: NotifyService) => call<{ ok: boolean; error?: string }>('/api/settings/notifications/test', send('POST', { service: service ?? '' })),

  authSettings: () => call<{ methods: Methods; absAvailable: boolean }>('/api/settings/auth'),
  saveAuthSettings: (m: Methods) => call<{ methods: Methods }>('/api/settings/auth', send('PUT', m)),
  users: () => call<{ users: User[] }>('/api/users'),
  createUser: (username: string, password: string, role: 'admin' | 'user') =>
    call<User>('/api/users', send('POST', { username, password, role })),
  updateUser: (u: User) =>
    call<User>(`/api/users/${u.id}`, send('PATCH', { role: u.role, autoApprove: u.autoApprove, disabled: u.disabled, requestLimit: u.requestLimit })),
}

// 738 → "12h 18m"
export function runtime(min: number): string {
  if (!min) return ''
  const h = Math.floor(min / 60)
  const m = min % 60
  return h ? (m ? `${h}h ${m}m` : `${h}h`) : `${m}m`
}

// 2232000000 → "2.1 GB"
export function bytes(n: number): string {
  if (n < 1024 ** 2) return `${Math.round(n / 1024)} KB`
  if (n < 1024 ** 3) return `${Math.round(n / 1024 ** 2)} MB`
  return `${(n / 1024 ** 3).toFixed(1)} GB`
}

// Audible image URLs take a size hint: ._SL500_. → ._SL{px}_.
export function cover(url: string | undefined, px: number): string | undefined {
  return url?.replace(/\._SL\d+_\./, `._SL${px}_.`)
}

export function ago(iso?: string): string {
  if (!iso) return 'never'
  const s = Math.round((Date.now() - new Date(iso).getTime()) / 1000)
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.round(s / 60)} min ago`
  if (s < 86400) return `${Math.round(s / 3600)} h ago`
  return new Date(iso).toLocaleDateString()
}
