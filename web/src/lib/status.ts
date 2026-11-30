// How a book's state reads everywhere: label and pill colours.
import type { BookRequest, LibraryBook, RequestStatus } from './api'

export const requestLabel: Record<RequestStatus, string> = {
  pending: 'Needs Approval',
  searching: 'Searching',
  waiting: 'Wanted',
  downloading: 'Downloading',
  downloaded: 'Downloaded',
  processing: 'Adding to Library',
  available: 'In Library',
  failed: 'Failed',
  cancelled: 'Cancelled',
  denied: 'Denied',
}

export const requestTone: Record<RequestStatus, string> = {
  pending: 'text-warn bg-warn/15',
  searching: 'text-amber-brand bg-amber-soft',
  waiting: 'text-ink-2 bg-elevated',
  downloading: 'text-amber-brand bg-amber-soft',
  downloaded: 'text-amber-brand bg-amber-soft',
  processing: 'text-amber-brand bg-amber-soft',
  available: 'text-ok bg-ok/15',
  failed: 'text-bad bg-bad/15',
  cancelled: 'text-ink-3 bg-elevated',
  denied: 'text-ink-3 bg-elevated',
}

export const activeStatuses: RequestStatus[] = ['pending', 'searching', 'waiting', 'downloading', 'downloaded', 'processing']

export function isActive(r?: BookRequest): r is BookRequest {
  return !!r && activeStatuses.includes(r.status)
}

export function progress(r?: BookRequest): number | null {
  return r && r.status === 'downloading' && r.download ? Math.round(r.download.progress * 100) : null
}

/** The one badge a library book shows. */
export function badge(b: LibraryBook): { text: string; tone: string } {
  if (b.decisions?.length) return { text: 'Needs Decision', tone: requestTone.pending }
  const r = b.requests?.find((q) => isActive(q)) ?? b.request
  if (b.inLibrary) {
    if (isActive(r)) {
      const what = r.addVersion ? 'Adding Version' : 'Replacing'
      return { text: r.status === 'downloading' ? `${what} ${progress(r)}%` : what, tone: requestTone.downloading }
    }
    return { text: 'In Library', tone: requestTone.available }
  }
  if (!r) return { text: 'Missing', tone: requestTone.failed }
  const p = progress(r)
  return { text: p !== null ? `Downloading ${p}%` : requestLabel[r.status], tone: requestTone[r.status] }
}
