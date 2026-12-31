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
  AlertCircleIcon,
  CheckmarkCircle02Icon,
  CircleArrowUp01Icon,
  LinkSquare01Icon,
  RefreshCwIcon,
} from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { cn } from '@/lib/utils'

import { isUpdateRunning, type UpdateInfo } from './api'
import type { useSystemUpdate } from './use-system-update'

export function UpdateSummary(props: {
  update: ReturnType<typeof useSystemUpdate>
  info?: UpdateInfo
  loading: boolean
  statusError: boolean
  releaseUrl?: string
}) {
  const { t } = useTranslation()
  const update = props.update
  const info = props.info
  const release = update.release
  const state = info?.state
  const phase = state?.phase
  const restarting = phase === 'restarting' || phase === 'starting'
  const working = isUpdateRunning(phase)
  const loading = update.checking || props.loading
  const error = update.snapshot?.error
  const failed =
    phase === 'failed' || phase === 'rolled_back' || phase === 'recovery_failed'
  const buildDetails = [info?.commit?.slice(0, 8), info?.built_at]
    .filter(Boolean)
    .join(' · ')
  let build = '—'
  let deployment = '—'
  if (info) {
    build =
      info.enabled || info.built_at
        ? t('Release build')
        : t('Development build')
    deployment = info.managed || info.coordinated ? 'Docker' : t('Unmanaged')
  }
  const summary = [
    {
      label: t('Current version'),
      value: update.currentVersion || t('Unknown version'),
    },
    {
      label: t('Latest version'),
      value: release?.tag_name || '—',
      url: props.releaseUrl,
      loading: update.checking,
    },
    {
      label: t('Build'),
      value: build,
      title: buildDetails,
      loading: props.loading,
    },
    {
      label: t('Deployment'),
      value: deployment,
      loading: props.loading,
    },
  ]
  let label = t('Not checked')
  if (props.statusError && working) label = t('Reconnecting…')
  else if (phase === 'recovered') label = t('Previous version restored')
  else if (phase === 'recovery_failed') label = t('Recovery failed')
  else if (phase === 'recovering') label = t('Restoring previous version')
  else if (restarting) label = t('Restarting')
  else if (working) label = t('Updating')
  else if (loading) label = t('Checking updates...')
  else if (props.statusError || error || failed) label = t('Error')
  else if (phase === 'ready') {
    label = t('Pending restart · {{version}}', { version: state?.pending })
  } else if (update.isIgnored) label = t('This version is ignored')
  else if (update.hasUpdate) label = t('Updates available')
  else if (update.comparison !== null) label = t('No updates available')
  else if (!release && update.snapshot?.lastCheckedAt) {
    label = t('No releases found.')
  } else if (release) label = t('Version unconfirmed')

  const busy = working || loading
  const warning = !busy && (error || props.statusError || failed)
  const confirmed =
    !busy && !warning && (phase === 'ready' || update.comparison !== null)
  let icon = update.hasUpdate ? CircleArrowUp01Icon : CheckmarkCircle02Icon
  if (busy) icon = RefreshCwIcon
  if (warning) icon = AlertCircleIcon

  return (
    <>
      <header className='flex flex-wrap items-center justify-between gap-3'>
        <div>
          <p className='text-muted-foreground text-xs leading-none font-semibold'>
            New API
          </p>
          <h3 className='mt-2 text-lg leading-none font-bold'>
            {info?.coordinated
              ? t('Coordinated system update')
              : t('Application package update')}
          </h3>
        </div>
        <StatusBadge
          role='status'
          copyable={false}
          title={label}
          className={cn(
            'bg-muted h-7 gap-1.5 px-2.5 text-xs font-semibold',
            busy && 'bg-info/10 text-info',
            warning && 'bg-destructive/10 text-destructive',
            confirmed && 'bg-success/10 text-success'
          )}
        >
          <HugeiconsIcon
            icon={icon}
            aria-hidden='true'
            className={cn(
              'size-3.5 shrink-0',
              busy && 'motion-safe:animate-spin'
            )}
          />
          <span className='truncate'>{label}</span>
        </StatusBadge>
      </header>
      <dl className='grid gap-2.5 sm:grid-cols-2 min-[45rem]:grid-cols-4'>
        {summary.map((item) => (
          <div
            key={item.label}
            className='bg-background min-w-0 rounded-lg px-3 py-2.5'
          >
            <dt className='text-muted-foreground flex items-center justify-between gap-1 text-xs leading-none font-semibold'>
              <span className='shrink-0'>{item.label}</span>
              {item.url && !item.loading && (
                <Button
                  variant='link'
                  size='xs'
                  className='@container h-auto flex-1 justify-end p-0 leading-none has-data-[icon=inline-end]:pr-0'
                  title={t('Release page')}
                  role='link'
                  render={
                    <a
                      href={item.url}
                      target='_blank'
                      rel='noopener noreferrer'
                    />
                  }
                >
                  <span className='sr-only @min-[5rem]:not-sr-only'>
                    {t('Release page')}
                  </span>
                  <HugeiconsIcon
                    icon={LinkSquare01Icon}
                    data-icon='inline-end'
                    aria-hidden='true'
                  />
                </Button>
              )}
            </dt>
            <dd
              title={item.title || item.value}
              className='mt-2 truncate font-mono text-sm leading-none font-bold'
            >
              {item.loading ? (
                <Skeleton className='h-3.5 w-20 max-w-full' />
              ) : (
                item.value
              )}
            </dd>
          </div>
        ))}
      </dl>
    </>
  )
}
