// Llibro's own confirmation dialog, instead of the browser's confirm():
// Safari on iPhone can block a site's dialogs after a few, and confirm()
// then returns false silently, so buttons seem to do nothing.
type Question = { message: string; danger: boolean; resolve: (yes: boolean) => void }

export const dialog = $state<{ current: Question | null }>({ current: null })

/** Shows message with No / Yes; resolves true for Yes. */
export function ask(message: string): Promise<boolean> {
  dialog.current?.resolve(false)
  return new Promise((resolve) => {
    dialog.current = { message, danger: /^(delete|remove|cancel|permanently|disconnect)/i.test(message), resolve }
  })
}

export function answer(yes: boolean) {
  const q = dialog.current
  dialog.current = null
  q?.resolve(yes)
}
