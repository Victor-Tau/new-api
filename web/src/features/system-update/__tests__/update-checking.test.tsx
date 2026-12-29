/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import {
  focusManager,
  onlineManager,
  QueryClientProvider,
  type QueryClient,
} from '@tanstack/react-query'
import {
  act,
  cleanup,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { toast } from 'sonner'
import {
  afterEach,
  beforeAll,
  beforeEach,
  describe,
  expect,
  test,
  vi,
} from 'vitest'

import { UpdateCheckerSection } from '@/features/system-settings/maintenance/update-checker-section'
import { api } from '@/lib/api'
import { createAppQueryClient } from '@/lib/query-client'
import { ROLE } from '@/lib/roles'
import { siteKey } from '@/lib/site'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

import { useSystemUpdatePreferencesStore, useSystemUpdateStore } from '../store'
import { SystemUpdateAction } from '../system-update-action'
import { SYSTEM_UPDATE_INTERVAL, useSystemUpdate } from '../use-system-update'

const release = {
  tag_name: 'v1.0.36',
  draft: false,
  prerelease: false,
  published_at: '2026-09-08T13:01:00Z',
  body: 'Release notes for administrators.',
}
const fetchMock = vi.fn<typeof fetch>()
let client: QueryClient

function Wrapper(props: { children: ReactNode }) {
  return (
    <QueryClientProvider client={client}>{props.children}</QueryClientProvider>
  )
}

function respondWithRelease(tag = release.tag_name): void {
  fetchMock.mockImplementation(
    async () =>
      new Response(JSON.stringify([{ ...release, tag_name: tag }]), {
        headers: { 'Content-Type': 'application/json' },
      })
  )
}

beforeAll(() => {
  if (!HTMLElement.prototype.getAnimations) {
    Object.defineProperty(HTMLElement.prototype, 'getAnimations', {
      configurable: true,
      value: () => [],
    })
    return () => {
      Reflect.deleteProperty(HTMLElement.prototype, 'getAnimations')
    }
  }
})

beforeEach(() => {
  localStorage.clear()
  useSystemUpdateStore.setState({ snapshot: null })
  useSystemUpdatePreferencesStore.setState({ ignoredVersionsByUserId: {} })
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'admin', role: ROLE.ADMIN })
  focusManager.setFocused(true)
  onlineManager.setOnline(true)
  fetchMock.mockReset()
  vi.stubGlobal('fetch', fetchMock)
  respondWithRelease()
  client = createAppQueryClient()
  client.setQueryData(STATUS_QUERY_KEY, { version: 'v1.0.35' })
  vi.spyOn(api, 'get').mockImplementation(async (url, options) => {
    if (url === '/api/status') {
      return { data: { success: true, data: { version: 'v1.0.35' } } }
    }
    if (url === '/api/system-update/status') {
      return {
        data: {
          success: true,
          data: {
            version: 'v1.0.35',
            managed: true,
            enabled: true,
            state: { phase: 'idle' },
          },
        },
      }
    }
    const response = await fetchMock(url, {
      signal: options?.signal as AbortSignal,
    })
    if (!response.ok) throw { isAxiosError: true, response }
    const data: unknown = await response.json().catch(() => null)
    return { data: { success: true, data } }
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  useSystemUpdateStore.setState({ snapshot: null })
  useSystemUpdatePreferencesStore.setState({ ignoredVersionsByUserId: {} })
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  focusManager.setFocused(undefined)
  onlineManager.setOnline(true)
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('administrator update entry', () => {
  test.each([null, ROLE.USER])(
    'hides the entry and makes no release request for role %s',
    (role) => {
      useAuthStore
        .getState()
        .auth.setUser(role === null ? null : { id: 2, username: 'user', role })
      render(
        <>
          <SystemUpdateAction />
          <SystemUpdateAction presentation='version' />
        </>,
        { wrapper: Wrapper }
      )
      expect(screen.queryByRole('button')).not.toBeInTheDocument()
      expect(fetchMock).not.toHaveBeenCalled()
    }
  )

  test.each([ROLE.ADMIN, ROLE.SUPER_ADMIN])(
    'automatically shows the update indicator for administrator role %s without opening a dialog',
    async (role) => {
      useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role })
      render(<SystemUpdateAction />, { wrapper: Wrapper })
      const button = await screen.findByRole('button', {
        name: 'New version available: v1.0.36',
      })
      expect(button).toHaveAttribute('aria-haspopup', 'dialog')
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      expect(fetchMock).toHaveBeenCalledTimes(1)
      expect(fetchMock.mock.calls[0][0]).toBe('/api/system-update/releases')
      expect(fetchMock.mock.calls[0][0]).not.toBe(
        'https://api.github.com/repos/QuantumNous/new-api/releases?per_page=100'
      )
    }
  )

  test('shares results with maintenance, opens release details by keyboard and returns focus on Escape', async () => {
    const user = userEvent.setup()
    render(
      <>
        <SystemUpdateAction presentation='version' />
        <UpdateCheckerSection
          currentVersion='v1.0.35'
          startTime={1_700_000_000}
        />
      </>,
      { wrapper: Wrapper }
    )
    const buttons = await screen.findAllByRole('button', {
      name: /New version available: v1\.0\.36/,
    })
    expect(buttons).toHaveLength(2)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(within(buttons[0]).getByText('v1.0.35')).toHaveClass('truncate')
    expect(within(buttons[0]).getByText('Update available')).toHaveClass(
      'hidden',
      '@min-[22rem]/system-brand:inline-flex'
    )
    expect(within(buttons[1]).getByText('Update available')).not.toHaveClass(
      'hidden'
    )

    expect(within(buttons[1]).getByText('v1.0.35')).toBeVisible()
    buttons[0].focus()
    await user.keyboard('{Enter}')
    const dialog = await screen.findByRole('dialog', { name: 'System updates' })
    expect(await within(dialog).findByText(release.body)).toBeInTheDocument()
    expect(dialog).toHaveClass('sm:max-w-3xl')
    expect(
      within(dialog).getByText('Current version').closest('dl')
    ).toHaveClass('sm:grid-cols-2', 'min-[45rem]:grid-cols-4')
    expect(within(dialog).getByText('Docker')).toBeVisible()
    expect(within(dialog).getByText('Release build')).toBeVisible()
    expect(
      within(dialog).getByRole('region', { name: 'Release notes' })
    ).toHaveClass('max-h-40')
    expect(within(dialog).getByText('v1.0.35')).toHaveClass('truncate')
    expect(within(dialog).getByLabelText('Published at')).toBeInTheDocument()
    expect(
      within(dialog).queryByText(
        'Checks hourly while you are online, including pre-releases.'
      )
    ).not.toBeInTheDocument()
    expect(
      within(dialog).queryByText('Last successful check')
    ).not.toBeInTheDocument()
    expect(
      within(dialog).getByRole('link', { name: 'Release page' })
    ).toHaveAttribute(
      'href',
      // https://github.com/QuantumNous/new-api/releases/tag/v1.0.0-rc.36 belongs to the upstream project.
      'https://github.com/Victor-Tau/new-api/releases/tag/v1.0.36'
    )
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(buttons[0]).toHaveFocus()
  })

  test('does not suggest a downgrade and updates every entry after a manual recheck', async () => {
    const user = userEvent.setup()
    client.setQueryData(STATUS_QUERY_KEY, { version: 'v1.0.37' })
    render(
      <>
        <SystemUpdateAction />
        <SystemUpdateAction compact={false} />
      </>,
      { wrapper: Wrapper }
    )
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
    await user.click(
      screen.getAllByRole('button', { name: 'Check for updates' })[0]
    )
    expect(await screen.findByText('No updates available')).toBeInTheDocument()
    respondWithRelease('v1.0.38')
    await user.click(
      within(screen.getByRole('dialog')).getByRole('button', {
        name: 'Check for updates',
      })
    )
    expect(
      await within(screen.getByRole('dialog')).findByText('Updates available')
    ).toBeInTheDocument()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(
      screen.getAllByRole('button', {
        name: 'New version available: v1.0.38',
      })
    ).toHaveLength(2)

    act(() => client.setQueryData(STATUS_QUERY_KEY, { version: 'v1.0.38' }))
    expect(
      await screen.findAllByRole('button', { name: 'Check for updates' })
    ).toHaveLength(2)
  })

  test.each(['', 'v0.0.0'])(
    'shows an unknown current version for %s and allows ignoring the fetched release',
    async (version) => {
      const user = userEvent.setup()
      client.setQueryData(STATUS_QUERY_KEY, { version })
      render(<SystemUpdateAction presentation='version' />, {
        wrapper: Wrapper,
      })
      const trigger = screen.getByRole('button', {
        name: 'System updates, current version: Unknown version',
      })
      await user.click(trigger)
      const dialog = screen.getByRole('dialog')
      expect(within(dialog).getByText('Unknown version')).toBeInTheDocument()
      expect(
        await within(dialog).findByRole('link', { name: 'Release page' })
      ).toBeInTheDocument()
      expect(
        within(dialog).queryByText('Unable to compare versions')
      ).not.toBeInTheDocument()
      expect(
        within(dialog).queryByText('No updates available')
      ).not.toBeInTheDocument()
      await user.click(
        within(dialog).getByRole('button', { name: 'Ignore this version' })
      )
      expect(
        within(dialog).getByText('This version is ignored')
      ).toBeInTheDocument()
      expect(trigger).not.toHaveAttribute(
        'title',
        expect.stringContaining('New version available')
      )
    }
  )

  test('ignores and restores reminders in every entry while keeping release details open', async () => {
    const user = userEvent.setup()
    render(
      <>
        <SystemUpdateAction presentation='version' />
        <SystemUpdateAction compact={false} />
      </>,
      { wrapper: Wrapper }
    )
    const triggers = await screen.findAllByRole('button', {
      name: /New version available: v1\.0\.36/,
    })
    await user.click(triggers[0])
    const dialog = screen.getByRole('dialog')
    within(dialog).getByRole('button', { name: 'Ignore this version' }).focus()
    await user.keyboard('{Enter}')
    expect(dialog).toBeInTheDocument()
    expect(
      within(dialog).getByText('This version is ignored')
    ).toBeInTheDocument()
    for (const trigger of triggers) {
      expect(
        within(trigger).queryByText('Update available')
      ).not.toBeInTheDocument()
      expect(
        within(trigger).getByRole('status', { hidden: true })
      ).toBeEmptyDOMElement()
      expect(trigger).not.toHaveAttribute(
        'title',
        expect.stringContaining('New version available')
      )
    }
    expect(
      within(dialog).getByRole('link', { name: 'Release page' })
    ).toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(triggers[0]).toHaveFocus()
    await user.keyboard('{Enter}')
    await user.click(
      screen.getByRole('button', { name: 'Restore notifications' })
    )
    expect(
      screen.queryByText('This version is ignored')
    ).not.toBeInTheDocument()
    for (const trigger of triggers) {
      expect(within(trigger).getByText('Update available')).toBeInTheDocument()
      expect(
        within(trigger).getByRole('status', { hidden: true })
      ).toHaveTextContent('New version available: v1.0.36')
    }
  })

  test('keeps the previous release on automatic failure and reports a failed manual check once', async () => {
    const user = userEvent.setup()
    const oldCheck = Date.now() - SYSTEM_UPDATE_INTERVAL - 1
    useSystemUpdateStore.getState().setSnapshot({
      release,
      lastCheckedAt: oldCheck,
      lastAttemptAt: oldCheck,
      error: null,
    })
    fetchMock.mockImplementation(async () => new Response('', { status: 429 }))
    const toastError = vi.spyOn(toast, 'error')
    render(<SystemUpdateAction />, { wrapper: Wrapper })
    await waitFor(() =>
      expect(useSystemUpdateStore.getState().snapshot?.error).toBe('rate-limit')
    )
    expect(toastError).not.toHaveBeenCalled()
    await user.click(
      screen.getByRole('button', {
        name: 'New version available: v1.0.36',
      })
    )
    expect(
      screen.getByText('Showing the last successfully checked release.')
    ).toBeInTheDocument()
    expect(useSystemUpdateStore.getState().snapshot?.lastCheckedAt).toBe(
      oldCheck
    )
    await user.click(
      within(screen.getByRole('dialog')).getByRole('button', {
        name: 'Check for updates',
      })
    )
    await waitFor(() => expect(toastError).toHaveBeenCalledTimes(1))
    expect(
      screen.getByText('GitHub rate limit reached. Try again later.')
    ).toBeInTheDocument()
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })
})

describe('version label presentation', () => {
  test('keeps the current version visible while checking and after finding no newer version', async () => {
    let finishRequest: ((response: Response) => void) | undefined
    fetchMock.mockImplementation(
      () =>
        new Promise((resolve) => {
          finishRequest = resolve
        })
    )
    client.setQueryData(STATUS_QUERY_KEY, { version: release.tag_name })
    render(<SystemUpdateAction presentation='version' />, { wrapper: Wrapper })
    const trigger = screen.getByRole('button', {
      name: 'System updates, current version: v1.0.36',
    })
    expect(trigger).toHaveAttribute('aria-busy', 'true')
    expect(within(trigger).getByText(release.tag_name)).toBeInTheDocument()
    expect(
      within(trigger).queryByText('Check for updates')
    ).not.toBeInTheDocument()
    await act(async () => {
      finishRequest?.(new Response(JSON.stringify([release])))
    })
    await waitFor(() => expect(trigger).toHaveAttribute('aria-busy', 'false'))
    expect(within(trigger).getByText(release.tag_name)).toBeInTheDocument()
    expect(
      within(trigger).queryByText('Update available')
    ).not.toBeInTheDocument()
  })

  test('shows an unknown-version label when the server has not supplied a version', async () => {
    client.setQueryData(STATUS_QUERY_KEY, { version: '' })
    render(<SystemUpdateAction presentation='version' />, { wrapper: Wrapper })
    const trigger = screen.getByRole('button', {
      name: 'System updates, current version: Unknown version',
    })
    expect(within(trigger).getByText('Unknown version')).toBeInTheDocument()
    await waitFor(() => expect(trigger).toHaveAttribute('aria-busy', 'false'))
    expect(
      within(trigger).queryByText('Update available')
    ).not.toBeInTheDocument()
  })

  test('retains the version after a failed check and exposes the error in its tooltip and details', async () => {
    const user = userEvent.setup()
    fetchMock.mockResolvedValue(new Response('', { status: 429 }))
    render(<SystemUpdateAction presentation='version' />, { wrapper: Wrapper })
    const trigger = await screen.findByRole('button', {
      name: /System updates, current version: v1\.0\.35.*Failed to check for updates/s,
    })
    expect(within(trigger).getByText('v1.0.35')).toBeInTheDocument()
    expect(trigger).toHaveAttribute(
      'title',
      expect.stringContaining('Failed to check for updates')
    )
    await user.click(trigger)
    expect(
      screen.getByText('GitHub rate limit reached. Try again later.')
    ).toBeInTheDocument()
  })

  test('keeps a long version accessible in the tooltip while constraining its visible label', async () => {
    const version = 'v1.0.0+long-build-metadata-for-a-custom-deployment'
    client.setQueryData(STATUS_QUERY_KEY, { version })
    render(<SystemUpdateAction presentation='version' />, { wrapper: Wrapper })
    const trigger = screen.getByRole('button', {
      name: `System updates, current version: ${version}`,
    })
    expect(trigger).toHaveAttribute('title', expect.stringContaining(version))
    expect(within(trigger).getByText(version)).toHaveClass(
      'truncate',
      'max-w-32',
      'hidden',
      '@min-[10rem]/system-brand:inline'
    )
    await waitFor(() => expect(trigger).toHaveAttribute('aria-busy', 'false'))
  })
})

describe('version notification preferences', () => {
  test('keeps the ignored release after reload even when the update cache is cleared', async () => {
    const first = renderHook(useSystemUpdate, { wrapper: Wrapper })
    await waitFor(() => expect(first.result.current.shouldNotify).toBe(true))
    act(() => first.result.current.setIgnored(true))
    expect(first.result.current.hasUpdate).toBe(true)
    expect(first.result.current.shouldNotify).toBe(false)
    const saved = localStorage.getItem(siteKey('system-update-preferences:v1'))
    expect(saved).not.toBeNull()
    first.unmount()
    client.clear()
    useSystemUpdateStore.setState({ snapshot: null })
    useSystemUpdateStore.persist.clearStorage()
    useSystemUpdatePreferencesStore.setState({ ignoredVersionsByUserId: {} })
    localStorage.setItem(siteKey('system-update-preferences:v1'), String(saved))
    await useSystemUpdatePreferencesStore.persist.rehydrate()
    client = createAppQueryClient()
    client.setQueryData(STATUS_QUERY_KEY, { version: 'v1.0.35' })
    const second = renderHook(useSystemUpdate, { wrapper: Wrapper })
    await waitFor(() => expect(second.result.current.hasUpdate).toBe(true))
    expect(second.result.current.isIgnored).toBe(true)
    expect(second.result.current.shouldNotify).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  test('keeps preferences across logout and isolates ignore and restore actions by administrator', async () => {
    const hook = renderHook(useSystemUpdate, { wrapper: Wrapper })
    await waitFor(() => expect(hook.result.current.shouldNotify).toBe(true))
    act(() => hook.result.current.setIgnored(true))
    act(() => useAuthStore.getState().auth.reset())
    expect(hook.result.current.shouldNotify).toBe(false)
    act(() =>
      useAuthStore
        .getState()
        .auth.setUser({ id: 2, username: 'other-admin', role: ROLE.ADMIN })
    )
    expect(hook.result.current.shouldNotify).toBe(true)
    act(() => hook.result.current.setIgnored(true))
    act(() =>
      useAuthStore
        .getState()
        .auth.setUser({ id: 1, username: 'admin', role: ROLE.ADMIN })
    )
    expect(hook.result.current.isIgnored).toBe(true)
    act(() => hook.result.current.setIgnored(false))
    expect(hook.result.current.shouldNotify).toBe(true)
    act(() =>
      useAuthStore
        .getState()
        .auth.setUser({ id: 2, username: 'other-admin', role: ROLE.ADMIN })
    )
    expect(hook.result.current.isIgnored).toBe(true)
    expect(hook.result.current.shouldNotify).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  test('retains ignored tags after manual checks and failures while notifying for a different release', async () => {
    const hook = renderHook(useSystemUpdate, { wrapper: Wrapper })
    await waitFor(() => expect(hook.result.current.shouldNotify).toBe(true))
    act(() => hook.result.current.setIgnored(true))
    await act(async () => hook.result.current.checkNow())
    expect(hook.result.current.isIgnored).toBe(true)
    expect(hook.result.current.shouldNotify).toBe(false)
    fetchMock.mockImplementation(async () => new Response('', { status: 429 }))
    await act(async () => hook.result.current.checkNow())
    await waitFor(() =>
      expect(hook.result.current.snapshot?.error).toBe('rate-limit')
    )
    expect(hook.result.current.release?.tag_name).toBe(release.tag_name)
    expect(hook.result.current.isIgnored).toBe(true)
    expect(hook.result.current.shouldNotify).toBe(false)
    respondWithRelease('v1.0.37')
    await act(async () => hook.result.current.checkNow())
    await waitFor(() =>
      expect(hook.result.current.release?.tag_name).toBe('v1.0.37')
    )
    expect(hook.result.current.shouldNotify).toBe(true)
    expect(hook.result.current.isIgnored).toBe(false)
    respondWithRelease()
    await act(async () => hook.result.current.checkNow())
    await waitFor(() =>
      expect(hook.result.current.release?.tag_name).toBe(release.tag_name)
    )
    expect(hook.result.current.isIgnored).toBe(true)
    expect(hook.result.current.shouldNotify).toBe(false)
  })

  test('updates every entry when another tab ignores a version or clears preferences', async () => {
    const first = renderHook(useSystemUpdate, { wrapper: Wrapper })
    const second = renderHook(useSystemUpdate, { wrapper: Wrapper })
    await waitFor(() => expect(first.result.current.shouldNotify).toBe(true))
    const saved = JSON.stringify({
      state: { ignoredVersionsByUserId: { 1: [release.tag_name] } },
      version: 0,
    })
    act(() => {
      localStorage.setItem(siteKey('system-update-preferences:v1'), saved)
      window.dispatchEvent(
        new StorageEvent('storage', {
          key: siteKey('system-update-preferences:v1'),
          newValue: saved,
        })
      )
    })
    expect(first.result.current.shouldNotify).toBe(false)
    expect(second.result.current.shouldNotify).toBe(false)
    act(() => {
      localStorage.removeItem(siteKey('system-update-preferences:v1'))
      window.dispatchEvent(
        new StorageEvent('storage', {
          key: siteKey('system-update-preferences:v1'),
          newValue: null,
        })
      )
    })
    expect(first.result.current.shouldNotify).toBe(true)
    expect(second.result.current.shouldNotify).toBe(true)
    act(() => first.result.current.setIgnored(true))
    act(() => {
      localStorage.clear()
      window.dispatchEvent(new StorageEvent('storage', { key: null }))
    })
    expect(first.result.current.shouldNotify).toBe(true)
    expect(second.result.current.shouldNotify).toBe(true)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  test.each(['corrupt', 'invalid', 'blocked'])(
    'keeps ignore and restore usable when preference storage is %s',
    async (state) => {
      if (state === 'blocked') {
        vi.spyOn(localStorage, 'getItem').mockImplementation(() => {
          throw new Error('storage blocked')
        })
        vi.spyOn(localStorage, 'setItem').mockImplementation(() => {
          throw new Error('storage blocked')
        })
      } else {
        localStorage.setItem(
          siteKey('system-update-preferences:v1'),
          state === 'corrupt'
            ? '{bad json'
            : JSON.stringify({
                state: { ignoredVersionsByUserId: { 1: release.tag_name } },
                version: 0,
              })
        )
      }
      const hook = renderHook(useSystemUpdate, { wrapper: Wrapper })
      await waitFor(() => expect(hook.result.current.shouldNotify).toBe(true))
      act(() => hook.result.current.setIgnored(true))
      expect(hook.result.current.shouldNotify).toBe(false)
      act(() => hook.result.current.setIgnored(false))
      expect(hook.result.current.shouldNotify).toBe(true)
    }
  )
})

describe('update cache and scheduling', () => {
  test('refreshes the server version during a later automatic check and clears an installed update', async () => {
    vi.useFakeTimers()
    fetchMock.mockImplementation(
      async () => new Response(JSON.stringify([release]))
    )
    const hook = renderHook(useSystemUpdate, { wrapper: Wrapper })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(hook.result.current.hasUpdate).toBe(true)
    vi.mocked(api.get).mockResolvedValueOnce({
      data: { success: true, data: { version: release.tag_name } },
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL + 1)
    })
    expect(hook.result.current.currentVersion).toBe(release.tag_name)
    expect(hook.result.current.hasUpdate).toBe(false)
  })

  test('restores a successful result from storage without requesting it again on reload', async () => {
    fetchMock.mockImplementation(
      async () =>
        new Response(
          JSON.stringify([
            {
              ...release,
              docker_only: true,
              minimum_version: 'v1.0.35',
              rollback_safe: false,
            },
          ])
        )
    )
    const first = renderHook(useSystemUpdate, { wrapper: Wrapper })
    await waitFor(() => expect(first.result.current.hasUpdate).toBe(true))
    first.unmount()
    client.clear()
    const saved = localStorage.getItem(siteKey('system-update:v2'))
    expect(saved).not.toBeNull()
    useSystemUpdateStore.setState({ snapshot: null })
    localStorage.setItem(siteKey('system-update:v2'), String(saved))
    await useSystemUpdateStore.persist.rehydrate()
    client = createAppQueryClient()
    client.setQueryData(STATUS_QUERY_KEY, { version: 'v1.0.35' })
    const second = renderHook(useSystemUpdate, { wrapper: Wrapper })
    expect(second.result.current.hasUpdate).toBe(true)
    expect(second.result.current.release?.rollback_safe).toBe(false)
    expect(second.result.current.release?.minimum_version).toBe('v1.0.35')
    expect(second.result.current.belowMinimum).toBe(false)
    expect(second.result.current.legacyDockerOnly).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  test('rechecks a cached Docker restriction from an older server', async () => {
    const now = Date.now()
    useSystemUpdateStore.getState().setSnapshot({
      release: { ...release, docker_only: true },
      lastCheckedAt: now,
      lastAttemptAt: now,
      error: null,
    })
    await useSystemUpdateStore.persist.rehydrate()
    const hook = renderHook(useSystemUpdate, { wrapper: Wrapper })
    await waitFor(() => expect(hook.result.current.hasUpdate).toBe(true))
    expect(hook.result.current.legacyDockerOnly).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  test.each(['corrupt', 'blocked', 'future'])(
    'keeps checking when persisted storage is %s',
    async (state) => {
      if (state === 'corrupt') {
        localStorage.setItem(siteKey('system-update:v2'), '{bad json')
        await useSystemUpdateStore.persist.rehydrate()
      } else if (state === 'future') {
        localStorage.setItem(
          siteKey('system-update:v2'),
          JSON.stringify({
            state: {
              snapshot: {
                release,
                lastCheckedAt: 0,
                lastAttemptAt: Date.now() + 86_400_000,
                error: null,
              },
            },
            version: 0,
          })
        )
        await useSystemUpdateStore.persist.rehydrate()
      } else {
        vi.spyOn(localStorage, 'getItem').mockImplementation(() => {
          throw new Error('storage blocked')
        })
        vi.spyOn(localStorage, 'setItem').mockImplementation(() => {
          throw new Error('storage blocked')
        })
      }
      const hook = renderHook(useSystemUpdate, { wrapper: Wrapper })
      await waitFor(() => expect(hook.result.current.hasUpdate).toBe(true))
      expect(fetchMock).toHaveBeenCalledTimes(1)
    }
  )

  test('waits one hour across multiple consumers and stops polling after logout', async () => {
    vi.useFakeTimers()
    fetchMock.mockImplementation(
      async () => new Response(JSON.stringify([release]))
    )
    const first = renderHook(useSystemUpdate, { wrapper: Wrapper })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(first.result.current.hasUpdate).toBe(true)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL / 2)
    })
    renderHook(useSystemUpdate, { wrapper: Wrapper })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL / 2)
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL / 2)
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
    act(() => useAuthStore.getState().auth.reset())
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL)
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  test('waits while hidden or offline and checks stale results after visibility or connectivity returns', async () => {
    vi.useFakeTimers()
    fetchMock.mockImplementation(
      async () => new Response(JSON.stringify([release]))
    )
    focusManager.setFocused(false)
    renderHook(useSystemUpdate, { wrapper: Wrapper })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(fetchMock).not.toHaveBeenCalled()

    await act(async () => {
      focusManager.setFocused(true)
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    act(() => focusManager.setFocused(false))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL)
    })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    await act(async () => {
      focusManager.setFocused(true)
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)

    act(() => onlineManager.setOnline(false))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(SYSTEM_UPDATE_INTERVAL)
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
    await act(async () => {
      onlineManager.setOnline(true)
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  test('aborts an in-flight request when the administrator logs out', async () => {
    let requestSignal: AbortSignal | null | undefined
    fetchMock.mockImplementation((_url, init) => {
      requestSignal = init?.signal
      return new Promise((_resolve, reject) => {
        requestSignal?.addEventListener('abort', () =>
          reject(new DOMException('Aborted', 'AbortError'))
        )
      })
    })
    const view = render(<SystemUpdateAction />, { wrapper: Wrapper })
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
    act(() => useAuthStore.getState().auth.reset())
    expect(view.queryByRole('button')).not.toBeInTheDocument()
    await waitFor(() => expect(requestSignal?.aborted).toBe(true))
    expect(useSystemUpdateStore.getState().snapshot).toBeNull()
  })

  test('times out after ten seconds without an immediate retry on focus or remount', async () => {
    vi.useFakeTimers()
    fetchMock.mockImplementation(
      (_url, init) =>
        new Promise((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () =>
            reject(new DOMException('Aborted', 'AbortError'))
          )
        })
    )
    const hook = renderHook(useSystemUpdate, { wrapper: Wrapper })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_001)
    })
    expect(hook.result.current.snapshot?.error).toBe('timeout')
    expect(hook.result.current.checking).toBe(false)
    hook.unmount()
    renderHook(useSystemUpdate, { wrapper: Wrapper })
    await act(async () => {
      focusManager.setFocused(false)
      await vi.advanceTimersByTimeAsync(1)
      focusManager.setFocused(true)
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  test.each([
    [403, '[]', 'rate-limit'],
    [500, '[]', 'network'],
    [200, '{}', 'payload'],
    [200, '[{"tag_name":42}]', 'payload'],
    [200, 'not JSON', 'payload'],
  ])('records HTTP %s with body %s as %s', async (status, body, error) => {
    fetchMock.mockResolvedValue(new Response(body, { status }))
    const hook = renderHook(useSystemUpdate, { wrapper: Wrapper })
    await waitFor(() => expect(hook.result.current.snapshot?.error).toBe(error))
    expect(hook.result.current.hasUpdate).toBe(false)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })
})
test('root can download a release without rollback support and confirm the restart', async () => {
  const user = userEvent.setup()
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let phase = 'idle'
  const pending = release.tag_name
  vi.mocked(api.get).mockImplementation(async (url) => {
    let data: unknown = { version: 'v1.0.35' }
    if (url === '/api/verify/methods') {
      data = {
        scope: 'system.update',
        methods: [{ method: '2fa', available: true }],
        oauth_providers: [],
        password_encryption_enabled: false,
      }
    }
    if (url === '/api/system-update/releases') {
      data = [{ ...release, rollback_safe: false, docker_only: true }]
    }
    if (url === '/api/system-update/status') {
      data = {
        managed: true,
        enabled: true,
        version: 'v1.0.35',
        state: { phase, pending, previous: 'v1.0.34', rollback_blocked: true },
      }
    }
    return { data: { success: true, data } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verify') {
      return {
        data: {
          success: true,
          data: {
            scope: 'system.update',
            method: '2fa',
            expires_at: Math.floor(Date.now() / 1000) + 60,
            proof_token: 'proof',
          },
        },
      }
    }
    phase = 'ready'
    return { data: { success: true, data: { phase, pending } } }
  })
  render(<SystemUpdateAction presentation='version' />, { wrapper: Wrapper })
  await user.click(
    await screen.findByRole('button', {
      name: /System updates, current version/,
    })
  )
  const rollback = await screen.findByRole('button', {
    name: 'Roll back to v1.0.34',
  })
  expect(rollback).toBeDisabled()
  expect(rollback).toHaveAccessibleDescription(
    'This version does not support rolling back to the previous version.'
  )
  expect(
    await screen.findByText(/Back up the database before installing v1\.0\.36/)
  ).toBeVisible()
  await user.click(
    await screen.findByRole('button', { name: 'Download update' })
  )
  await user.type(
    await screen.findByLabelText('Authenticator code or backup code'),
    '123456'
  )
  await user.click(screen.getByRole('button', { name: 'Verify' }))
  await user.click(
    await screen.findByRole('button', { name: 'Restart service' })
  )
  expect(post).toHaveBeenCalledWith(
    '/api/system-update/',
    { action: 'download', channel: 'stable', target: pending },
    { headers: { 'X-Security-Proof': 'proof' } }
  )
  const confirm = await screen.findByRole('alertdialog')
  await user.click(within(confirm).getByRole('button', { name: 'Cancel' }))
  expect(post).toHaveBeenCalledTimes(2)
})
test('honors a Docker-only response from a legacy server', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  fetchMock.mockImplementation(
    async () =>
      new Response(JSON.stringify([{ ...release, docker_only: true }]))
  )
  render(<SystemUpdateAction presentation='version' />, { wrapper: Wrapper })
  await userEvent.click(
    await screen.findByRole('button', {
      name: /System updates, current version/,
    })
  )
  await screen.findByText(
    'This version requires a Docker image upgrade. See the release notes.'
  )
  expect(screen.getByRole('button', { name: 'Download update' })).toBeDisabled()
  await screen.findByText(release.body)
})
test('a minimum version blocks only the incompatible install and explains how to proceed', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  fetchMock.mockImplementation(
    async () =>
      new Response(
        JSON.stringify([
          {
            ...release,
            tag_name: 'v1.0.38',
            minimum_version: 'v1.0.37',
            docker_only: true,
            rollback_safe: false,
          },
        ])
      )
  )
  render(<SystemUpdateAction presentation='version' />, { wrapper: Wrapper })
  await userEvent.click(
    await screen.findByRole('button', { name: /New version available/ })
  )
  await screen.findByText(
    'Update to v1.0.37 or later before installing this release online.'
  )
  expect(
    await screen.findByRole('button', { name: 'Download update' })
  ).toBeDisabled()
  expect(screen.queryByText(/requires a Docker image upgrade/)).toBeNull()
  expect(
    screen.queryByText(/Back up the database before installing/)
  ).toBeNull()
})

test('a rollback restriction received during confirmation leaves the pending restart available', async () => {
  const user = userEvent.setup()
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  fetchMock.mockImplementation(
    async () =>
      new Response(JSON.stringify([{ ...release, rollback_safe: false }]))
  )
  render(<SystemUpdateAction presentation='version' />, { wrapper: Wrapper })
  await user.click(
    await screen.findByRole('button', { name: /New version available/ })
  )
  await screen.findByText('Docker')
  const refresh = (blocked: boolean) => {
    act(() =>
      client.setQueryData(['system-update-status'], {
        managed: true,
        enabled: true,
        version: 'v1.0.35',
        state: {
          phase: 'ready',
          previous: 'v1.0.34',
          pending: release.tag_name,
          rollback_blocked: blocked,
        },
      })
    )
  }
  refresh(false)
  await user.click(
    await screen.findByRole('button', { name: 'Roll back to v1.0.34' })
  )
  const confirm = within(await screen.findByRole('alertdialog'))
  refresh(true)
  await waitFor(() =>
    expect(
      confirm.getByRole('button', { name: 'Restart service' })
    ).toBeDisabled()
  )
  expect(
    confirm.getByText(
      'This version does not support rolling back to the previous version.'
    )
  ).toBeVisible()
  await user.click(confirm.getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  await user.click(
    await screen.findByRole('button', { name: 'Restart service' })
  )
  const restart = within(await screen.findByRole('alertdialog'))
  expect(restart.getByRole('button', { name: 'Restart service' })).toBeEnabled()
})
test('an administrator sees only the official release and cannot select a channel or install', async () => {
  const user = userEvent.setup()
  render(<SystemUpdateAction presentation='version' />, { wrapper: Wrapper })
  await user.click(
    await screen.findByRole('button', {
      name: /System updates, current version/,
    })
  )
  await screen.findByText('Only the root administrator can install updates.')
  expect(
    screen.queryByRole('button', { name: 'Download update' })
  ).not.toBeInTheDocument()
  const dialog = within(screen.getByRole('dialog'))
  expect(dialog.queryByText('Update channel')).not.toBeInTheDocument()
  expect(
    dialog.queryByRole('button', { name: /^(Stable|RC|Beta|Alpha)$/ })
  ).not.toBeInTheDocument()
  await user.click(dialog.getByRole('button', { name: 'Check for updates' }))
  expect(fetchMock).toHaveBeenCalledTimes(2)
  for (const [url, config] of vi.mocked(api.get).mock.calls) {
    if (url === '/api/system-update/releases') {
      expect(config?.params).toBeUndefined()
    }
  }
})

test('discards a cached prerelease and checks for an official release on mount', async () => {
  const now = Date.now()
  localStorage.setItem(
    siteKey('system-update:v2'),
    JSON.stringify({
      state: {
        snapshot: {
          release: { ...release, tag_name: 'v1.1.0-rc.1', prerelease: true },
          lastCheckedAt: now,
          lastAttemptAt: now,
          error: null,
        },
      },
      version: 0,
    })
  )
  await useSystemUpdateStore.persist.rehydrate()
  const hook = renderHook(useSystemUpdate, { wrapper: Wrapper })
  await waitFor(() =>
    expect(hook.result.current.release?.tag_name).toBe(release.tag_name)
  )
  expect(fetchMock).toHaveBeenCalledTimes(1)
})

test('shows live progress and prevents another download until the pending version is ready', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  render(<SystemUpdateAction presentation='version' />, { wrapper: Wrapper })
  await userEvent.click(
    await screen.findByRole('button', { name: /New version available/ })
  )
  await screen.findByText('Docker')
  act(() =>
    client.setQueryData(['system-update-status'], {
      managed: true,
      enabled: true,
      version: 'v1.0.35',
      state: {
        phase: 'downloading',
        progress: 43,
        events: [{ phase: 'downloading', at: 1700000000 }],
      },
    })
  )
  const progress = await screen.findByRole('progressbar')
  expect(progress).toHaveAttribute('aria-valuenow', '43')
  expect(screen.getByRole('log')).toHaveTextContent(
    'Downloading and verifying the update'
  )
  expect(screen.getByRole('button', { name: 'Updating' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Restart service' })).toBeDisabled()
})

test('hides cached release details from a different major after a Docker upgrade', async () => {
  const now = Date.now()
  useSystemUpdateStore.getState().setSnapshot({
    release: { ...release, tag_name: 'v2.0.0' },
    lastCheckedAt: now,
    lastAttemptAt: now,
    error: null,
  })
  const hook = renderHook(useSystemUpdate, { wrapper: Wrapper })
  expect(hook.result.current.release).toBeNull()
  expect(hook.result.current.shouldNotify).toBe(false)
  await act(async () => hook.result.current.checkNow())
  await waitFor(() =>
    expect(hook.result.current.release?.tag_name).toBe(release.tag_name)
  )
})

test('shows no stale release notes or download action for an empty release catalog', async () => {
  fetchMock.mockImplementation(async () => new Response('[]'))
  render(<SystemUpdateAction presentation='version' />, { wrapper: Wrapper })
  await userEvent.click(
    screen.getByRole('button', { name: /System updates, current version/ })
  )
  expect(await screen.findByText('No releases found.')).toBeVisible()
  const dialog = within(screen.getByRole('dialog'))
  expect(
    dialog.queryByRole('region', { name: 'Release notes' })
  ).not.toBeInTheDocument()
  expect(
    dialog.queryByRole('button', { name: 'Download update' })
  ).not.toBeInTheDocument()
  expect(
    dialog.getByRole('button', { name: 'Check for updates' })
  ).toBeEnabled()
})

test('shows the restored version after a failed startup without offering another restart', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  render(<SystemUpdateAction presentation='version' />, { wrapper: Wrapper })
  await userEvent.click(
    await screen.findByRole('button', { name: /New version available/ })
  )
  await screen.findByText('Docker')
  act(() =>
    client.setQueryData(['system-update-status'], {
      managed: true,
      enabled: true,
      version: 'v1.0.35',
      state: {
        active: 'v1.0.35',
        phase: 'rolled_back',
        events: [
          { phase: 'ready', at: 1700000000 },
          { phase: 'restarting', at: 1700000001 },
          { phase: 'rolled_back', at: 1700000002 },
        ],
      },
    })
  )
  const log = await screen.findByRole('log')
  expect(log).toHaveTextContent(
    'Startup failed. The previous version was restored.'
  )
  expect(log).not.toHaveTextContent('Ready to restart')
  expect(screen.getByRole('button', { name: 'Restart service' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Download update' })).toBeEnabled()
})
