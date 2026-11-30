// Motion: the transitions, actions and helpers that make Llibro move.
//
// Only transform and opacity animate (smooth on a phone); arrivals ease out,
// departures ease in; nothing runs past ~450 ms. Anyone whose device asks for
// reduced motion gets none of it: every transition here takes 0 ms then, and
// app.css switches off the CSS animations.

import { cubicIn, cubicOut, quintOut } from 'svelte/easing'
import type { TransitionConfig } from 'svelte/transition'

export const reduced = () => typeof matchMedia !== 'undefined' && matchMedia('(prefers-reduced-motion: reduce)').matches
// Below Tailwind's sm breakpoint popups are bottom sheets.
const phone = () => typeof matchMedia !== 'undefined' && matchMedia('(max-width: 639.98px)').matches
const ms = (d: number) => (reduced() ? 0 : d)

type Dir = { direction: 'in' | 'out' | 'both' }

/** The dimmed layer behind a popup. */
export function backdrop(_node: Element, { duration = 240 } = {}): TransitionConfig {
  return { duration: ms(duration), css: (t) => `opacity:${t}` }
}

/** Sheet drag offset (px) at the moment a swipe closes it, so it leaves from where the finger let go. */
export const drag = { offset: 0 }

/**
 * A popup arriving or leaving. Phones: slides up from the bottom (and back
 * down). Wider screens: fades in, rising 8 px from 96%. A cover flying in
 * (flyIn) tracks it as it moves.
 */
export function sheet(_node: Element, _p: unknown, { direction }: Dir): TransitionConfig {
  const leaving = direction === 'out'
  if (phone()) {
    const from = leaving ? drag.offset : 0
    return {
      duration: ms(leaving ? 240 : 340),
      easing: leaving ? cubicIn : quintOut,
      css: (t) => `transform:translateY(calc(${from * t}px + ${1 - t} * (100% - ${from * t}px)))`,
    }
  }
  return {
    duration: ms(leaving ? 160 : 260),
    easing: leaving ? cubicIn : quintOut,
    css: (t) => `opacity:${t};transform:translateY(${(1 - t) * 8}px) scale(${0.96 + 0.04 * t})`,
  }
}

/** Fade in rising a little: pages, messages, rows. */
export function rise(_node: Element, { delay = 0, duration = 240, y = 8 } = {}): TransitionConfig {
  return { delay: ms(delay), duration: ms(duration), easing: cubicOut, css: (t) => `opacity:${t};transform:translateY(${(1 - t) * y}px)` }
}

/** Scale in from 85%: pills, badges, cards appearing in a grid. */
export function pop(_node: Element, { duration = 200 } = {}, { direction }: Dir = { direction: 'in' }): TransitionConfig {
  return {
    duration: ms(direction === 'out' ? 160 : duration),
    easing: direction === 'out' ? cubicIn : cubicOut,
    css: (t) => `opacity:${t};transform:scale(${0.85 + 0.15 * t})`,
  }
}

/**
 * Something leaving a row or a list: it fades and shrinks while the space it
 * took (and the gap after it) closes, so its neighbours slide over. axis 'x'
 * for a row of cards, 'y' for a list. The content keeps its size and is
 * clipped, so nothing reflows mid-way.
 */
export function collapse(node: HTMLElement, { axis = 'y', duration = 420 }: { axis?: 'x' | 'y'; duration?: number } = {}): TransitionConfig {
  const cs = getComputedStyle(node)
  const parent = node.parentElement ? getComputedStyle(node.parentElement) : null
  const inner = node.firstElementChild as HTMLElement | null
  if (axis === 'x') {
    const w = node.offsetWidth
    const gap = parseFloat(parent?.columnGap || '') || 0
    if (inner) inner.style.cssText += `;width:${inner.offsetWidth}px;flex:none`
    return {
      duration: ms(duration),
      easing: quintOut,
      css: (t) => `opacity:${t};transform:scale(${0.85 + 0.15 * t});width:${t * w}px;min-width:0;margin-right:${(t - 1) * gap}px;overflow:hidden`,
    }
  }
  const h = node.offsetHeight
  const gap = parseFloat(parent?.rowGap || '') || 0
  const mt = parseFloat(cs.marginTop) || 0
  const mb = parseFloat(cs.marginBottom) || 0
  return {
    duration: ms(duration),
    easing: quintOut,
    css: (t) =>
      `opacity:${t};transform:scale(${0.96 + 0.04 * t});height:${t * h}px;margin-top:${t * mt}px;margin-bottom:${t * mb - (1 - t) * gap}px;overflow:hidden`,
  }
}

// ── Cover flight: a book card's cover flies into its popup ──────────────
//
// The card records its cover when tapped (from); the popup's cover calls
// flyIn once it's mounted. A copy of the image flies from the card to the
// popup over everything, following the popup as it slides in, and back on
// close if the card is still on screen.

export const flight: { from: HTMLElement | null } = { from: null }

/** Remember the tapped card's cover (call from the card's click handler). */
export function launch(e: Event) {
  const img = (e.currentTarget as HTMLElement | null)?.querySelector<HTMLElement>('[data-cover] img')
  flight.from = img && !reduced() ? img : null
}

/** A box's look at either end of a flight: corner radii and border. */
type Look = { radii: number[]; border: number; color: string }
function look(el: Element): Look {
  const c = getComputedStyle(el)
  const px = (v: string) => parseFloat(v) || 0
  return {
    radii: [c.borderTopLeftRadius, c.borderTopRightRadius, c.borderBottomRightRadius, c.borderBottomLeftRadius].map(px),
    border: px(c.borderTopWidth),
    color: c.borderTopColor,
  }
}

/**
 * Fly a copy of img from one box to another. Both ends are read every frame,
 * so the copy follows a popup that is itself sliding or scaling into place
 * and lands exactly on it. It moves by transform only; its corners and
 * border blend from one end's to the other's and are kept true while it's
 * scaled, so each end looks exactly like the cover it replaces.
 */
function fly(img: HTMLImageElement, from: () => DOMRect, to: () => DOMRect, a: Look, b: Look, duration: number, done: () => void) {
  const clone = img.cloneNode() as HTMLImageElement
  // Drawn at once from the cache: no blank first frame.
  clone.loading = 'eager'
  clone.decoding = 'sync'
  clone.removeAttribute('class')
  const f0 = from()
  // It flies in a layer that ends at the phone's bottom toolbar, so the
  // toolbar stays on top (a card behind it is reached by sliding under it).
  const layer = document.createElement('div')
  const bar = document.querySelector<HTMLElement>('nav.bottom-nav')?.getBoundingClientRect()
  Object.assign(layer.style, {
    position: 'fixed', left: '0', top: '0', width: '100vw', height: bar && bar.height ? `${bar.top}px` : '100dvh',
    overflow: 'hidden', zIndex: '60', pointerEvents: 'none',
  })
  Object.assign(clone.style, {
    position: 'absolute', left: '0', top: '0', width: `${f0.width}px`, height: `${f0.height}px`, boxSizing: 'border-box',
    margin: '0', objectFit: 'cover', pointerEvents: 'none', transformOrigin: '0 0',
    borderStyle: 'solid',
    opacity: '1', transition: 'none', willChange: 'transform', // not the (hidden) original's
  })
  layer.appendChild(clone)
  document.body.appendChild(layer)
  const hasBorder = a.border > 0 || b.border > 0
  const color = b.border ? b.color : a.color
  // An end that's gone (the popup removed) stays where it was last seen.
  let lastFrom = f0
  let lastTo = to()
  const live = (get: () => DOMRect, last: DOMRect) => {
    const r = get()
    return r.width ? r : last
  }
  const start = performance.now()
  const draw = (p: number) => {
    const e = quintOut(p)
    const r0 = (lastFrom = live(from, lastFrom))
    const r1 = (lastTo = live(to, lastTo))
    const mix = (u: number, v: number) => u + (v - u) * e
    const sx = mix(r0.width, r1.width) / f0.width
    const sy = mix(r0.height, r1.height) / f0.height
    clone.style.transform = `translate(${mix(r0.left, r1.left)}px, ${mix(r0.top, r1.top)}px) scale(${sx}, ${sy})`
    // Undo the scale on corners and border, so they look as they should.
    const radii = a.radii.map((v, k) => mix(v, b.radii[k]))
    clone.style.borderRadius = `${radii.map((v) => `${v / sx}px`).join(' ')} / ${radii.map((v) => `${v / sy}px`).join(' ')}`
    // The border fades rather than thins: browsers snap widths to whole pixels.
    clone.style.borderWidth = hasBorder ? `${1 / ((sx + sy) / 2)}px` : '0'
    clone.style.borderColor = `color-mix(in srgb, ${color} ${Math.round(mix(a.border ? 100 : 0, b.border ? 100 : 0))}%, transparent)`
  }
  draw(0)
  const step = (now: number) => {
    // A frame's timestamp is when the frame began, which can be a hair before
    // the flight started: never let progress go negative (the easing would
    // throw the cover backwards for a frame).
    const p = Math.min(1, Math.max(0, (now - start) / duration))
    draw(p)
    if (p < 1) requestAnimationFrame(step)
    else {
      layer.remove()
      done()
    }
  }
  requestAnimationFrame(step)
}

/**
 * Where el will be once its popup has finished sliding or scaling in: its
 * box now, with the popup's current transform undone. (The popup's
 * transform is a translate plus a scale about its centre.)
 */
function settled(el: HTMLElement): DOMRect {
  const r = el.getBoundingClientRect()
  const panel = el.closest<HTMLElement>('[role=dialog], [role=alertdialog]')
  if (!panel) return r
  const t = getComputedStyle(panel).transform
  if (!t || t === 'none') return r
  const m = new DOMMatrix(t)
  const p = panel.getBoundingClientRect()
  const s = m.a || 1
  // The untransformed panel shares the transformed one's centre, less the translation.
  const left = p.left + p.width / 2 - m.e - panel.offsetWidth / 2
  const top = p.top + p.height / 2 - m.f - panel.offsetHeight / 2
  return new DOMRect(left + (r.left - p.left) / s, top + (r.top - p.top) / s, r.width / s, r.height / s)
}

/**
 * In the popup: fly the tapped card's cover to this element, straight to
 * where it will settle (it doesn't wait for, or follow, the popup's slide).
 * Returns the fly-back for closing.
 */
export function flyIn(node: HTMLElement): () => void {
  // The cover itself, not a wrapper that may stretch to its row's height.
  const target = node.querySelector<HTMLElement>('[data-cover]') ?? node
  const img = flight.from as HTMLImageElement | null
  flight.from = null
  if (!img || !img.isConnected || reduced() || !img.src) return () => {}
  // The card's cover frame (its image may be zoomed a little on hover).
  const card = img.closest<HTMLElement>('[data-cover]') ?? img
  const from = card.getBoundingClientRect()
  if (!from.width) return () => {}
  const cardLook = look(card)
  const popupLook = look(target)
  target.style.opacity = '0'
  // Worked out once, now, before the popup starts moving: a frame read
  // mid-slide can report the box and the transform out of step.
  let end = settled(target)
  // But content arriving mid-flight (a summary) changes the popup's height,
  // and with it where the cover settles: a phone sheet is anchored to the
  // bottom, so its top moves by the whole change; a centred popup by half.
  // Layout heights only, never the moving transform.
  const panel = target.closest<HTMLElement>('[role=dialog], [role=alertdialog]')
  let stop = () => {}
  if (panel && typeof ResizeObserver !== 'undefined') {
    // How the popup's container places it: at the bottom (phones) or
    // centred. Read from the layout itself; comparing the popup's edge with
    // the window height fails where browser toolbars make the two differ
    // (Chrome on iPhone).
    const align = panel.parentElement ? getComputedStyle(panel.parentElement).alignItems : 'center'
    // (end, flex-end and Tailwind's flow-end all mean the bottom.)
    const share = align.endsWith('end') ? 1 : align.endsWith('start') ? 0 : 0.5
    let h = panel.offsetHeight
    const ro = new ResizeObserver(() => {
      const dh = panel.offsetHeight - h
      h = panel.offsetHeight
      if (dh) end = new DOMRect(end.x, end.y - dh * share, end.width, end.height)
    })
    ro.observe(panel)
    stop = () => ro.disconnect()
  }
  fly(img, () => from, () => end, cardLook, popupLook, 480, () => {
    stop()
    target.style.opacity = ''
  })
  // Closing: from where the cover is right now straight back to the card,
  // while the popup slides away on its own.
  return () => {
    if (!card.isConnected || reduced()) return
    const back = card.getBoundingClientRect()
    if (!back.width || back.bottom < 0 || back.top > innerHeight) return
    // Hidden and shown at once: covers otherwise fade (their load fade-in).
    img.style.transition = 'none'
    img.style.opacity = '0'
    const leaving = target.getBoundingClientRect()
    target.style.opacity = '0'
    fly(img, () => leaving, () => card.getBoundingClientRect(), popupLook, cardLook, 420, () => {
      img.style.opacity = ''
      requestAnimationFrame(() => (img.style.transition = ''))
    })
  }
}

// ── Sliding indicators ───────────────────────────────────────────────────
//
// use:thumb draws one highlight inside a group of choices (segmented
// buttons, nav links) that glides to whichever is active, instead of each
// choice switching its own background.
//
//   selector: how to find the active child ([aria-pressed="true"] by default)
//   bar:      'left' / 'top' draws a 3 px accent bar on that edge instead of
//             a filled background (the sidebar's and bottom nav's style)

type ThumbOpts = { selector?: string; bar?: 'left' | 'top' | null; cls?: string }

export function thumb(node: HTMLElement, opts: ThumbOpts = {}) {
  let o = { selector: '[aria-pressed="true"]', bar: null, cls: '', ...opts }
  const el = document.createElement('span')
  el.className = `thumb ${o.bar ? `thumb-bar-${o.bar}` : 'thumb-fill'} ${o.cls}`
  el.setAttribute('aria-hidden', 'true')
  if (getComputedStyle(node).position === 'static') node.style.position = 'relative'
  node.prepend(el)
  let ready = false

  function place() {
    const active = node.querySelector<HTMLElement>(o.selector)
    if (!active || !active.offsetWidth) {
      el.style.opacity = '0'
      return
    }
    el.style.opacity = '1'
    el.style.width = `${active.offsetWidth}px`
    el.style.height = `${active.offsetHeight}px`
    // Offsets add up to the group: the choice may sit in its own positioned
    // wrapper (Settings' <li class="relative">), whose offsets it reports.
    let x = 0
    let y = 0
    for (let e: HTMLElement | null = active; e && e !== node; e = e.offsetParent as HTMLElement | null) {
      x += e.offsetLeft
      y += e.offsetTop
    }
    el.style.transform = `translate(${x}px, ${y}px)`
    if (!ready) requestAnimationFrame(() => requestAnimationFrame(() => el.classList.add('thumb-ready'))) // no glide on first paint
    ready = true
  }
  place()
  const mo = new MutationObserver(place)
  mo.observe(node, { subtree: true, attributes: true, attributeFilter: ['aria-pressed', 'aria-current', 'class'], childList: true })
  const ro = new ResizeObserver(place)
  ro.observe(node)
  addEventListener('resize', place)
  document.fonts?.ready.then(place)
  return {
    update(next: ThumbOpts) {
      o = { ...o, ...next }
      place()
    },
    destroy() {
      mo.disconnect()
      ro.disconnect()
      removeEventListener('resize', place)
      el.remove()
    },
  }
}

/** A number that counts up to its value, and on to each new one (Cleanup stats, filter counts). */
export function countTo(node: HTMLElement, value: number) {
  let shown = 0
  let raf = 0
  node.textContent = '0'
  const api = {
    update(next: number) {
      cancelAnimationFrame(raf)
      if (reduced() || next === shown) {
        shown = next
        node.textContent = String(next)
        return
      }
      const from = shown
      const start = performance.now()
      const step = (now: number) => {
        const t = Math.min(1, Math.max(0, (now - start) / 450))
        shown = Math.round(from + (next - from) * cubicOut(t))
        node.textContent = String(shown)
        if (t < 1) raf = requestAnimationFrame(step)
      }
      raf = requestAnimationFrame(step)
    },
    destroy() {
      cancelAnimationFrame(raf)
    },
  }
  api.update(value)
  return api
}

/**
 * On a popup's cover: the tapped card's cover flies here, starting with the
 * popup. Hands back the fly-back for closing.
 */
export function landing(node: HTMLElement, set: (back: () => void) => void) {
  set(flyIn(node)) // at once: the flight starts with the popup, not a frame later
}
