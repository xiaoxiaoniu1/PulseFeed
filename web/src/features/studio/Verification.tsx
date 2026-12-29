import {
  CircleAlert,
  CircleCheck,
  CircleHelp,
  MessageCircle,
} from 'lucide-react'
import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { ApiError, getSession, request } from '../../lib/api'

// SHA-256 round constants (FIPS 180-4).
const K = [
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b,
  0x59f111f1, 0x923f82a4, 0xab1c5ed5, 0xd807aa98, 0x12835b01,
  0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7,
  0xc19bf174, 0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc,
  0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da, 0x983e5152,
  0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147,
  0x06ca6351, 0x14292967, 0x27b70a85, 0x2e1b2138, 0x4d2c6dfc,
  0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819,
  0xd6990624, 0xf40e3585, 0x106aa070, 0x19a4c116, 0x1e376c08,
  0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f,
  0x682e6ff3, 0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208,
  0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]

function rotr(x: number, n: number) {
  return (x >>> n) | (x << (32 - n))
}

// Bind consent to the exact text and citation order before sending anything.
function contentHashSync(body: string, sourceIds: number[]) {
  const bytes = new TextEncoder().encode(
    body + '\x00' + sourceIds.join(','),
  )
  const padded = new Uint8Array(Math.ceil((bytes.length + 9) / 64) * 64)
  padded.set(bytes)
  padded[bytes.length] = 0x80
  const view = new DataView(padded.buffer)
  // The high 32 bits of the bit length are always zero for a 280-rune draft.
  view.setUint32(padded.length - 4, bytes.length * 8)

  const hash = new Uint32Array([
    0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f,
    0x9b05688c, 0x1f83d9ab, 0x5be0cd19,
  ])
  const w = new Uint32Array(64)
  for (let offset = 0; offset < padded.length; offset += 64) {
    let [a, b, c, d, e, f, g, h] = hash
    for (let i = 0; i < 64; i++) {
      if (i < 16) {
        w[i] = view.getUint32(offset + 4 * i)
      } else {
        const x = w[i - 15]
        const y = w[i - 2]
        const s0 = rotr(x, 7) ^ rotr(x, 18) ^ (x >>> 3)
        const s1 = rotr(y, 17) ^ rotr(y, 19) ^ (y >>> 10)
        w[i] = w[i - 16] + s0 + w[i - 7] + s1
      }
      const sum1 = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25)
      const sum0 = rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22)
      const t1 = h + sum1 + ((e & f) ^ (~e & g)) + K[i] + w[i]
      const t2 = sum0 + ((a & b) ^ (a & c) ^ (b & c))
      h = g
      g = f
      f = e
      e = (d + t1) >>> 0
      d = c
      c = b
      b = a
      a = (t1 + t2) >>> 0
    }
    const block = [a, b, c, d, e, f, g, h]
    for (let i = 0; i < 8; i++) hash[i] += block[i]
  }
  return Array.from(hash, (n) => n.toString(16).padStart(8, '0')).join(
    '',
  )
}

const labels = {
  supported: { label: 'Supported', Icon: CircleCheck },
  contradicted: { label: 'Contradicted', Icon: CircleAlert },
  insufficient: { label: 'Insufficient evidence', Icon: CircleHelp },
  not_checkable: { label: 'Opinion', Icon: MessageCircle },
}

type Result = {
  draft_id: number | null
  version: number | null
  content_hash: string
  verdict: 'supported' | 'partial' | 'contradicted' | 'insufficient'
  claims: {
    text: string
    status: keyof typeof labels
    source_ids: number[]
    quote: string
    reason: string
  }[]
}

type State =
  | { status: 'unchecked' | 'checking' | 'stale' }
  | { status: 'verified'; result: Result }
  | { status: 'failed'; message: string }

type Props = {
  body: string
  ids: number[]
  saved?: { id: number; version: number }
  me?: string
  hidden?: boolean
}

export function Verification({ body, ids, saved, me, hidden }: Props) {
  const [state, setState] = useState<State>({ status: 'unchecked' })
  const controller = useRef<AbortController | null>(null)
  const requestSeq = useRef(0)
  const draftId = saved?.id ?? null
  const sourceKey = ids.join(',')
  const hash = contentHashSync(body, ids)
  const editor = useRef({ me, draftId, hash, checked: false })
  const invalidate = useCallback(() => {
    requestSeq.current++
    controller.current?.abort()
    controller.current = null
  }, [])

  // Invalidate before paint, even when the user edits A → B → A.
  // Saving a new version of identical content keeps its verdict.
  useLayoutEffect(() => {
    const previous = editor.current
    const sameDraft = previous.me === me && previous.draftId === draftId
    const checked = sameDraft && previous.checked
    editor.current = { me, draftId, hash, checked }
    if (!sameDraft || previous.hash !== hash) {
      setState({ status: checked ? 'stale' : 'unchecked' })
    }
    return invalidate
  }, [me, draftId, body, sourceKey, hash, invalidate])

  async function check() {
    if (getSession()?.handle !== me) return
    if (body.includes('\x00')) {
      setState({
        status: 'failed',
        message: 'Remove the NUL character before checking evidence.',
      })
      return
    }
    invalidate()
    const seq = requestSeq.current
    const pending = new AbortController()
    controller.current = pending
    const { signal } = pending
    const isCurrent = () =>
      seq === requestSeq.current &&
      !signal.aborted &&
      editor.current.me === me &&
      editor.current.draftId === draftId &&
      editor.current.hash === hash &&
      getSession()?.handle === me

    setState({ status: 'checking' })
    try {
      const result = await request<Result>(
        '/ideas/verify',
        {
          method: 'POST',
          signal,
          json: {
            ...(saved && {
              draft_id: saved.id,
              version: saved.version,
            }),
            body,
            source_ids: ids,
            content_hash: hash,
            consent: true,
          },
        },
        0,
      )
      if (!isCurrent()) return
      if (
        (result.draft_id ?? null) !== draftId ||
        (result.version ?? null) !== (saved?.version ?? null) ||
        result.content_hash !== hash
      ) {
        throw new Error(
          'The check did not match this draft. Try again.',
        )
      }
      editor.current.checked = true
      setState({ status: 'verified', result })
    } catch (error) {
      if (!isCurrent()) return
      const message =
        error instanceof ApiError && error.status === 409
          ? 'This draft changed elsewhere. Reopen it to check the latest version.'
          : error instanceof Error
            ? error.message
            : 'Could not check evidence.'
      setState({ status: 'failed', message })
    } finally {
      if (controller.current === pending) controller.current = null
    }
  }

  if (hidden) return null
  const checking = state.status === 'checking'
  return (
    <section className="space-y-2 rounded-xl border border-line p-3 text-sm">
      <p className="text-xs leading-relaxed text-mute">
        Checking evidence sends this draft text and its cited public
        posts once to the configured AI model. It never saves or
        publishes.
      </p>
      <button className="btn-quiet" disabled={checking} onClick={check}>
        {checking ? 'Checking…' : 'Check evidence'}
      </button>
      <div aria-live="polite">
        {state.status === 'stale' && (
          <p className="text-accent-ink">
            Draft edited since last check · Re-check evidence
          </p>
        )}
        {state.status === 'failed' && (
          <p role="alert" className="text-accent-ink">
            {state.message}
          </p>
        )}
        {state.status === 'verified' && (
          <Verdict result={state.result} />
        )}
      </div>
    </section>
  )
}

function Verdict({ result }: { result: Result }) {
  const verdict =
    result.verdict === 'partial'
      ? 'Partial support'
      : labels[result.verdict].label
  return (
    <div className="space-y-3 wrap-anywhere">
      <p className="font-semibold">Overall · {verdict}</p>
      {result.claims.map((claim, i) => {
        const { label, Icon } = labels[claim.status]
        return (
          <div key={i} className="space-y-1 border-t border-line pt-2">
            <span className="inline-flex items-center gap-1 rounded-full bg-hover px-2 py-1 text-xs font-medium">
              <Icon size={14} aria-hidden />
              {label}
            </span>
            <p className="whitespace-pre-wrap">{claim.text}</p>
            <p className="text-mute">{claim.reason}</p>
            {claim.source_ids?.length > 0 && (
              <blockquote className="border-l-2 border-accent pl-3 whitespace-pre-wrap">
                <span className="text-xs text-accent-ink">
                  {claim.source_ids.map((id) => '#' + id).join(', ')}
                </span>{' '}
                {claim.quote}
              </blockquote>
            )}
          </div>
        )
      })}
    </div>
  )
}
