import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { createMemoryRouter, RouterProvider } from 'react-router'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setSession } from '../../lib/api'
import { Studio } from './Studio'
import { Verification } from './Verification'

const initial = { me: 'alice', body: 'A', ids: [9, 3] }
const hashA =
  '5b6d88363966f129bbc3db4e448118e5a2d8f834b101bc7b953389c41ac1647b'
const hashB =
  'bdf55f1e0c0bb7002fd7ea2bf9d47b116814a472ab1137a9e155f1a289ba42ab'
const stale = 'Draft edited since last check · Re-check evidence'
const button = (name: string) => screen.getByRole('button', { name })
const check = () => fireEvent.click(button('Check evidence'))
const fetch = vi.fn()

beforeEach(() => {
  setSession({ handle: 'alice', token: 'secret' })
  vi.stubGlobal('fetch', fetch)
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  fetch.mockReset()
  localStorage.clear()
})

function report(content_hash: string, reason: string) {
  return {
    draft_id: null,
    version: null,
    content_hash,
    verdict: 'supported',
    claims: [
      {
        status: 'supported',
        text: 'A',
        source_ids: [9],
        quote: 'Original',
        reason,
      },
    ],
  }
}

// Independent SHA-256 vectors from Node's createHash, including the
// 56-byte padding boundary and a multi-block, 280-code-point draft.
test.each([
  [
    'hello',
    [1],
    '6bfc122fa9cf1c57a1a1f4af6c21bbce048c9ceeb5e53cafa540c9fd76b1f85d',
  ],
  [
    '中文',
    [32, 7],
    '683446c6004ee6f9adbd800e38c1edb15e154712633fb61485dac35c28890271',
  ],
  [
    '🐱',
    [42],
    '84f86f173a39df8e5119c1490f755a757f7e68fb03c106e12e142469116d997c',
  ],
  [
    '  第一行\n第二行 🐱 ',
    [81, 2, 73],
    '754c25aa37f7f5ea4403ad5619af3a09d2fa415af248b1aa0ee403a8b56f0fba',
  ],
  [
    '  第一行\n第二行 🐱 ',
    [73, 2, 81],
    '5ecc4d3ef5937028c3156743c5ec9a4af41f8880eb3f6f38decedb79eb0059dd',
  ],
  [
    'a'.repeat(54),
    [1],
    '10faa2c2a46178a2ad583ddc2c0168830eb0ba1ff534b829bf7f30cf154fbff5',
  ],
  [
    '🐱'.repeat(280),
    [54321, 6, 834],
    '88433112d5439d5cc8c3854abb7baf540f67e905cb0c3f15ac25024c6e811cdb',
  ],
])(
  'unsaved check sends exact text and ordered SHA-256 vector %#',
  async (body, ids, hash) => {
    fetch.mockResolvedValueOnce(Response.json(report(hash, 'Checked')))
    render(<Verification me="alice" body={body} ids={ids} />)
    expect(
      screen.getByText(
        'Checking evidence sends this draft text and its cited public posts once to the configured AI model. It never saves or publishes.',
      ),
    ).toBeTruthy()
    expect(fetch).not.toHaveBeenCalled()
    check()
    await screen.findByText('Checked')
    expect(fetch).toHaveBeenCalledTimes(1)
    const [url, init] = fetch.mock.calls[0]
    expect(url).toBe('/api/ideas/verify')
    expect(init.method).toBe('POST')
    expect(init.signal.aborted).toBe(false)
    expect(JSON.parse(init.body)).toEqual({
      body,
      source_ids: ids,
      content_hash: hash,
      consent: true,
    })
  },
)

test('all verdict labels are shown until the text or ordered sources change', async () => {
  const result = report(hashA, 'Matches the post')
  fetch.mockResolvedValueOnce(
    Response.json({
      ...result,
      verdict: 'partial',
      claims: [
        'supported',
        'contradicted',
        'insufficient',
        'not_checkable',
      ].map((status) => ({ ...result.claims[0], status })),
    }),
  )
  const { rerender } = render(<Verification {...initial} />)
  check()
  await screen.findByText('Overall · Partial support')
  for (const label of [
    'Supported',
    'Contradicted',
    'Insufficient evidence',
    'Opinion',
  ]) {
    expect(screen.getByText(label)).toBeTruthy()
  }
  rerender(<Verification {...initial} body="A " />)
  expect(screen.getByText(stale)).toBeTruthy()
  expect(screen.queryByText('Supported')).toBeNull()
  rerender(<Verification {...initial} />)
  expect(screen.getByText(stale)).toBeTruthy()
  fetch.mockResolvedValueOnce(Response.json(result))
  check()
  await screen.findByText('Supported')
  rerender(<Verification {...initial} ids={[3, 9]} />)
  expect(screen.getByText(stale)).toBeTruthy()
  expect(screen.queryByText('Supported')).toBeNull()
  rerender(<Verification {...initial} saved={{ id: 12, version: 2 }} />)
  expect(screen.queryByText(stale)).toBeNull()
  expect(fetch).toHaveBeenCalledTimes(2)
})

test('editing during a re-check keeps the earlier verdict stale', async () => {
  fetch
    .mockResolvedValueOnce(Response.json(report(hashA, 'Checked')))
    .mockImplementationOnce(() => new Promise(() => {}))
  const { rerender } = render(<Verification {...initial} />)
  check()
  await screen.findByText('Supported')
  check()
  rerender(<Verification {...initial} body="B" />)
  expect(fetch.mock.calls[1][1].signal.aborted).toBe(true)
  expect(screen.queryByText('Supported')).toBeNull()
  expect(screen.getByText(stale)).toBeTruthy()
})

test.each(['B', 'A'])(
  'only R2 wins after editing A → B and checking %s',
  async (body) => {
    // Deliberately resolve even aborted requests, in reverse order.
    const replies: ((response: Response) => void)[] = []
    fetch.mockImplementation(
      () => new Promise<Response>((resolve) => replies.push(resolve)),
    )
    const { rerender } = render(<Verification {...initial} />)
    check()
    expect(button('Checking…').matches(':disabled')).toBe(true)
    rerender(<Verification {...initial} body="B" />)
    expect(fetch.mock.calls[0][1].signal.aborted).toBe(true)
    if (body === 'A') rerender(<Verification {...initial} />)
    check()
    const hash = body === 'A' ? hashA : hashB
    expect(JSON.parse(fetch.mock.calls[1][1].body).content_hash).toBe(
      hash,
    )
    await act(async () => replies[1](Response.json(report(hash, 'R2'))))
    expect(screen.getByText('R2')).toBeTruthy()
    await act(async () =>
      replies[0](Response.json(report(hashA, 'R1'))),
    )
    expect(screen.queryByText('R1')).toBeNull()
    expect(screen.getByText('R2')).toBeTruthy()
    expect(fetch).toHaveBeenCalledTimes(2)
  },
)

test('changing draft, account or removing the editor cancels the pending check', () => {
  fetch.mockImplementation(() => new Promise(() => {}))
  const { rerender, unmount } = render(<Verification {...initial} />)
  check()
  const saved = { id: 12, version: 2 }
  rerender(<Verification {...initial} saved={saved} />)
  expect(fetch.mock.calls[0][1].signal.aborted).toBe(true)
  check()
  setSession({ handle: 'bob', token: 'other' })
  rerender(<Verification {...initial} me="bob" saved={saved} />)
  expect(fetch.mock.calls[1][1].signal.aborted).toBe(true)
  check()
  unmount()
  expect(fetch.mock.calls[2][1].signal.aborted).toBe(true)
})

test('a NUL in the draft is rejected without sending or rewriting it', () => {
  render(<Verification {...initial} body={'A\x00B'} />)
  check()
  expect(screen.getByRole('alert').textContent).toContain('NUL')
  expect(fetch).not.toHaveBeenCalled()
})

test('a rate limit never retries the consented request', async () => {
  vi.useFakeTimers()
  fetch.mockImplementation(async () =>
    Response.json({ error: 'Slow down' }, { status: 429 }),
  )
  render(<Verification {...initial} />)
  check()
  await act(() => vi.advanceTimersByTimeAsync(3000))
  expect(fetch).toHaveBeenCalledTimes(1)
  expect(screen.getByRole('alert').textContent).toBe('Slow down')
})

test('a mismatched echo and a version conflict cannot validate a draft', async () => {
  fetch
    .mockResolvedValueOnce(Response.json(report(hashB, 'Wrong body')))
    .mockResolvedValueOnce(
      Response.json({ error: 'conflict' }, { status: 409 }),
    )
  const { rerender } = render(<Verification {...initial} />)
  check()
  expect((await screen.findByRole('alert')).textContent).toContain(
    'did not match',
  )
  expect(screen.queryByText('Supported')).toBeNull()
  rerender(<Verification {...initial} saved={{ id: 12, version: 2 }} />)
  check()
  expect((await screen.findByRole('alert')).textContent).toContain(
    'changed elsewhere',
  )
})

test('Studio checks the saved draft only on request and keeps the result across a version-only save', async () => {
  const draft = {
    id: 12,
    version: 2,
    body: 'Before',
    source_ids: [9, 3],
    updated_at: '2026-12-15T00:00:00Z',
    published_post_id: null,
  }
  const sources = [9, 3].map((id) => ({
    id,
    handle: 'bob',
    body: 'Original',
  }))
  const saved = { ...draft, version: 3, body: 'A' }
  fetch
    .mockResolvedValueOnce(Response.json({ drafts: [draft] }))
    .mockResolvedValueOnce(Response.json({ ...draft, sources }))
    .mockResolvedValueOnce(
      Response.json({
        ...report(hashA, 'Checked'),
        draft_id: 12,
        version: 2,
      }),
    )
    .mockResolvedValueOnce(Response.json(saved))
    .mockResolvedValueOnce(Response.json({ drafts: [saved] }))
  const router = createMemoryRouter([{ path: '/', Component: Studio }])
  render(
    <QueryClientProvider client={new QueryClient()}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  expect(screen.queryByText('Check evidence')).toBeNull()
  fireEvent.click(await screen.findByText('Before'))
  await screen.findByDisplayValue('Before')
  const edit = (value: string) =>
    fireEvent.change(screen.getByLabelText('Draft text'), {
      target: { value },
    })
  for (const invalid of ['  ', '🐱'.repeat(281)]) {
    edit(invalid)
    expect(screen.queryByText('Check evidence')).toBeNull()
  }
  edit('A')
  expect(fetch).toHaveBeenCalledTimes(2)
  check()
  await screen.findByText('Supported')
  expect(JSON.parse(fetch.mock.calls[2][1].body)).toEqual({
    draft_id: 12,
    version: 2,
    body: 'A',
    source_ids: [9, 3],
    content_hash: hashA,
    consent: true,
  })
  expect(screen.getByDisplayValue('A')).toBeTruthy()
  expect(fetch).toHaveBeenCalledTimes(3)
  fireEvent.click(button('Save draft'))
  await waitFor(() =>
    expect(button('Review post').matches(':disabled')).toBe(false),
  )
  expect(screen.getByText('Supported')).toBeTruthy()
  fireEvent.click(button('Review post'))
  expect(screen.queryByText('Check evidence')).toBeNull()
  fireEvent.click(button('Back to edit'))
  expect(screen.getByText('Supported')).toBeTruthy()
  edit('')
  expect(screen.queryByText('Check evidence')).toBeNull()
  edit('Edited after clear')
  expect(
    screen.getByText(
      'Draft edited since last check · Re-check evidence',
    ),
  ).toBeTruthy()
  fireEvent.click(screen.getByText('Remove sources'))
  expect(screen.queryByText('Check evidence')).toBeNull()
  expect(fetch.mock.calls.map(([path]) => path)).toEqual([
    '/api/drafts',
    '/api/drafts/12',
    '/api/ideas/verify',
    '/api/drafts/12',
    '/api/drafts',
  ])
})
