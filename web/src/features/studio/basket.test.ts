import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
} from '@testing-library/react'
import { createElement, Fragment } from 'react'
import { createMemoryRouter, RouterProvider } from 'react-router'
import { afterEach, expect, test, vi } from 'vitest'
import { setSession } from '../../lib/api'
import { getToasts } from '../../lib/toast'
import { PostItem } from '../feed/PostItem'
import { useBasket } from './basket'
import { Studio } from './Studio'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  localStorage.clear()
})

const alice = { handle: 'alice', token: 'secret' }
const post = (id: number) => ({
  id,
  handle: 'bob',
  body: 'Public post ' + id,
})

test('basket subscribers stay in sync and a fourth post cannot replace a selection', () => {
  setSession(alice)
  const feed = renderHook(useBasket).result
  const studio = renderHook(useBasket).result
  act(() => {
    for (const id of [9, 2, 7, 4]) feed.current.toggle(post(id))
  })
  expect(studio.current.items).toEqual([post(9), post(2), post(7)])
  expect(getToasts().map((t) => t.text)).toContain(
    'Up to 3 posts can be selected for Studio.',
  )
  act(() => studio.current.remove(2))
  expect(feed.current.has(2)).toBe(false)
  act(() => feed.current.toggle(post(7)))
  expect(studio.current.items).toEqual([post(9)])
  act(() => studio.current.clear())
  expect(feed.current.items).toEqual([])
})

test('only the signed-in account sees its own persisted selections', () => {
  const { result, rerender } = renderHook(useBasket)
  act(() => result.current.toggle(post(1)))
  expect(result.current.items).toEqual([])
  setSession(alice)
  rerender()
  act(() => result.current.toggle(post(3)))
  setSession({ handle: 'carol', token: 'other' })
  rerender()
  expect(result.current.items).toEqual([])
  act(() => result.current.toggle(post(5)))
  setSession(alice)
  rerender()
  expect(result.current.items).toEqual([post(3)])
  expect(
    JSON.parse(localStorage.getItem('pulsefeed.basket.carol')!),
  ).toEqual([post(5)])
})

test('feed selections seed both Studio modes in order and show anchored quotes', async () => {
  setSession(alice)
  const idea = {
    body: 'Two examples in one post',
    reason: 'A comparison',
    sources: [post(9), post(2)],
    evidence_status: 'anchored',
    claims: [
      {
        text: 'Two examples',
        evidence: [
          { source_id: 9, quote: 'post 9' },
          { source_id: 2, quote: 'post 2' },
        ],
      },
    ],
  }
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(Response.json({ drafts: [] }))
    .mockResolvedValueOnce(Response.json(idea))
    .mockResolvedValueOnce(Response.json(idea))
  vi.stubGlobal('fetch', fetch)
  const router = createMemoryRouter([
    {
      path: '/',
      Component: () =>
        createElement(
          Fragment,
          null,
          createElement(PostItem, {
            post: {
              ...post(9),
              liked: false,
              likes: 3,
              created_at: '2026-12-01T00:00:00Z',
            },
          }),
          createElement(Studio),
        ),
    },
  ])
  render(
    createElement(
      QueryClientProvider,
      { client: new QueryClient() },
      createElement(RouterProvider, { router }),
    ),
  )
  await screen.findByText('Your saved drafts will appear here.')
  const button = (name: string) => screen.getByRole('button', { name })
  fireEvent.click(button('Add to Studio'))
  expect(
    button('Remove from Studio').getAttribute('aria-pressed'),
  ).toBe('true')
  expect(button('Like, 3 so far').getAttribute('aria-pressed')).toBe(
    'false',
  )
  expect(
    JSON.parse(localStorage.getItem('pulsefeed.basket.alice')!),
  ).toEqual([post(9)])
  const basket = renderHook(useBasket).result
  act(() => basket.current.toggle(post(2)))
  expect(
    screen.getByText('Selected posts for synthesis (2/3)'),
  ).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Topic'), {
    target: { value: '  Compare  ' },
  })
  expect(fetch).toHaveBeenCalledTimes(1)
  fireEvent.click(button('Ask AI'))
  await screen.findByText('Two examples')
  expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({
    topic: 'Compare',
    source_ids: [9, 2],
  })
  for (const id of [9, 2]) {
    const quote = screen.getByText('post ' + id, { selector: 'mark' })
    expect(quote.closest('blockquote')?.textContent).toContain('#' + id)
  }
  fireEvent.click(screen.getByLabelText('Use Agent search'))
  fireEvent.click(button('Ask AI'))
  await screen.findByText('Use suggestion')
  expect(JSON.parse(fetch.mock.calls[2][1].body)).toEqual({
    topic: 'Compare',
    mode: 'agent',
    source_ids: [9, 2],
  })
  expect(screen.queryByText('Check evidence')).toBeNull()
  fireEvent.click(button('Use suggestion'))
  fireEvent.click(button('Remove post #9'))
  expect(button('Add to Studio').getAttribute('aria-pressed')).toBe(
    'false',
  )
  expect(screen.queryByText('Use suggestion')).toBeNull()
  fireEvent.click(button('Clear selected'))
  expect(basket.current.items).toEqual([])
  expect(screen.getByText(/Sources \(2\)/)).toBeTruthy()
  expect(button('Check evidence')).toBeTruthy()
  expect(screen.getByText(/up to 8 matching public posts/)).toBeTruthy()
  expect(fetch.mock.calls.map(([path]) => path)).toEqual([
    '/api/drafts',
    '/api/ideas',
    '/api/ideas',
  ])
})
