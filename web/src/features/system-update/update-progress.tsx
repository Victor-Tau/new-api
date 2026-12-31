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
import { TerminalIcon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Progress } from '@/components/ui/progress'
import { ScrollArea } from '@/components/ui/scroll-area'
import { formatTimeStr } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { UpdateState } from './api'

export function UpdateProgress(props: {
  state: UpdateState
  disconnected: boolean
  coordinated?: boolean
}) {
  const { t } = useTranslation()
  const state = props.state
  const messages = {
    idle: '',
    downloading: props.coordinated
      ? t(
          'Downloading the image and customer web apps and verifying the signed release…'
        )
      : t('Downloading and verifying the update…'),
    ready:
      state.phase === 'ready' && state.pending
        ? t('Ready to restart into {{version}}', { version: state.pending })
        : t('File integrity verified'),
    restarting: props.coordinated
      ? t('Starting the maintenance window…')
      : t('Restarting the service…'),
    starting: t('Checking service health…'),
    backing_up: t(
      'Backing up databases, configuration, runtime state and customer web apps…'
    ),
    switching: t(
      'Switching all four services and customer web apps to the new version…'
    ),
    syncing_gateways: t(
      'Updating installed private gateways and verifying their versions…'
    ),
    checking: t(
      'Checking that all four services and both customer web apps are ready…'
    ),
    recovering: t('Restoring the previous deployment…'),
    recovered: t('Update failed. The previous version is running again.'),
    recovery_failed: t(
      'Automatic recovery failed. Keep maintenance mode on and restore the backup manually.'
    ),
    succeeded: t('Update completed'),
    failed: props.coordinated
      ? t(
          'The update stopped before switching versions. Check the update manager logs before retrying.'
        )
      : t('Update failed. Check the Docker logs before retrying.'),
    rolled_back: t('Startup failed. The previous version was restored.'),
  }
  const history = state.events ?? []
  const events =
    history.at(-1)?.phase === state.phase
      ? history
      : [...history, { phase: state.phase, at: 0 }]
  return (
    <section className='bg-muted/60 grid min-w-0 grid-cols-1 gap-2.5 overflow-hidden rounded-xl px-4 py-3.5'>
      <header className='flex items-center justify-between gap-3'>
        <h3 className='flex items-center gap-2 font-bold'>
          <HugeiconsIcon
            icon={TerminalIcon}
            className='text-success size-4'
            aria-hidden='true'
          />
          {t('Update progress')}
        </h3>
        <StatusBadge
          copyable={false}
          showDot
          variant={props.disconnected ? 'neutral' : 'success'}
          className='bg-muted h-6 gap-1.5 px-2 text-xs'
        >
          {props.disconnected ? t('Disconnected') : t('Live')}
        </StatusBadge>
      </header>
      {state.phase === 'downloading' && (
        <Progress
          aria-label={t('Download update')}
          value={state.progress ?? null}
        />
      )}
      <ScrollArea
        role='log'
        aria-label={t('Update progress')}
        className='-mx-1 max-h-[260px] [&_[data-slot=scroll-area-viewport]]:max-h-[260px]'
      >
        <ol className='grid gap-2'>
          {[...events].reverse().map((event) => {
            const failed =
              event.phase === 'failed' ||
              event.phase === 'rolled_back' ||
              event.phase === 'recovery_failed'
            const success =
              event.phase === 'ready' ||
              event.phase === 'succeeded' ||
              event.phase === 'recovered'
            return (
              <li
                key={`${event.at}-${event.phase}`}
                className='bg-background grid grid-cols-[68px_14px_minmax(0,1fr)] gap-2 rounded-lg px-3 py-2 font-mono text-xs leading-relaxed'
              >
                <span className='text-muted-foreground tabular-nums'>
                  {event.at
                    ? formatTimeStr(new Date(event.at * 1000))
                    : '--:--:--'}
                </span>
                <span
                  aria-hidden='true'
                  className={cn(
                    'bg-info mt-1.5 size-2 rounded-full',
                    failed && 'bg-destructive',
                    success && 'bg-success'
                  )}
                />
                <span
                  className={cn(
                    'wrap-anywhere',
                    failed && 'text-destructive',
                    success && 'text-success'
                  )}
                >
                  {messages[event.phase]}
                </span>
              </li>
            )
          })}
        </ol>
      </ScrollArea>
    </section>
  )
}
