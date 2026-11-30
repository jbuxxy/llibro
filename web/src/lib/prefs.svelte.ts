// Shared runtime settings for the Settings sections. Each section edits its
// own fields and saves them on top of the current values.
import { api, type GeneralSettings, type Prefs } from './api'

export const prefs = $state<{ cur: GeneralSettings | null; error: string }>({ cur: null, error: '' })

export async function loadPrefs() {
  try {
    prefs.cur = await api.general()
    prefs.error = ''
  } catch (e) {
    prefs.error = (e as Error).message
  }
}

const keys: (keyof Prefs)[] = [
  'publicUrl', 'logLevel', 'mediaDir', 'audibleRegion', 'scanHours', 'trashDays', 'absUrl', 'stallMinutes',
  'retryHours', 'maxAttempts', 'keepSeeding', 'seedMinutes', 'workDir', 'maxKbps', 'compressKbps', 'skipAudnexus', 'approveAll', 'checkAudio',
]

/** Saves changes on top of the saved settings; throws the server's message. */
export async function savePrefs(changes: Partial<Prefs> & { absApiKey?: string; clearAbsKey?: boolean }) {
  if (!prefs.cur) throw new Error('Settings are still loading')
  const base = Object.fromEntries(keys.map((k) => [k, prefs.cur![k]])) as Prefs
  prefs.cur = await api.saveGeneral({ ...base, ...changes })
  return prefs.cur
}
