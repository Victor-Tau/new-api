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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { IconBadge, type IconBadgeTone } from '@/components/ui/icon-badge'
import { Label } from '@/components/ui/label'
import { cn } from '@/lib/utils'

import type { RelayStages, RelayAttempt } from '../../types'

export function DetailRow(props: {
  label: ReactNode
  value: ReactNode
  mono?: boolean
  muted?: boolean
}) {
  return (
    <div
      data-slot='log-detail-row'
      className='grid min-w-0 grid-cols-[5.25rem_minmax(0,1fr)] gap-2 text-sm sm:grid-cols-[7rem_minmax(0,1fr)] sm:gap-3'
    >
      <span className='text-muted-foreground min-w-0 text-xs'>
        {props.label}
      </span>
      <span
        className={cn(
          'max-w-full min-w-0 text-xs break-all sm:wrap-break-word',
          props.mono && 'font-mono',
          props.muted && 'text-muted-foreground'
        )}
      >
        {props.value}
      </span>
    </div>
  )
}

export function IdentifierRow(props: { label: string; value?: string }) {
  const { t } = useTranslation()
  if (!props.value) return null
  return (
    <DetailRow
      label={props.label}
      value={
        <span className='flex min-w-0 items-start gap-1'>
          <span className='min-w-0 break-all'>{props.value}</span>
          <CopyButton
            value={props.value}
            aria-label={t('Copy {{field}}', { field: props.label })}
            className='size-6'
          />
        </span>
      }
      mono
    />
  )
}

export function DetailSection(props: {
  icon?: ReactNode
  iconTone?: IconBadgeTone
  label: string
  variant?: 'default' | 'danger'
  children: ReactNode
}) {
  const isDanger = props.variant === 'danger'
  const iconTone = isDanger ? 'destructive' : props.iconTone
  return (
    <div className='min-w-0 space-y-1.5'>
      <Label
        className={cn(
          'flex items-center gap-1.5 text-xs font-semibold',
          isDanger && 'text-red-500'
        )}
      >
        {props.icon && (
          <IconBadge tone={iconTone} size='xs'>
            {props.icon}
          </IconBadge>
        )}
        {props.label}
      </Label>
      <div
        className={cn(
          'min-w-0 space-y-1 overflow-hidden rounded-md border p-2.5 max-sm:p-2',
          isDanger
            ? 'border-red-200 bg-red-50 dark:border-red-900 dark:bg-red-950/20'
            : 'bg-muted/30'
        )}
      >
        {props.children}
      </div>
    </div>
  )
}

export function EarlierAttempts(props: { stages?: RelayStages }) {
  const { t } = useTranslation()
  if (
    !props.stages ||
    props.stages.attempt_count <= (props.stages.attempts?.length ?? 0)
  ) {
    return null
  }
  return (
    <p className='text-muted-foreground text-xs'>
      {t('Earlier attempts omitted')}
    </p>
  )
}

export function AttemptSummary(props: { attempt: RelayAttempt }) {
  const { t } = useTranslation()
  const attempt = props.attempt
  return (
    <>
      <DetailRow label={t('Channel')} value={attempt.channel_id} mono />
      {attempt.status != null && (
        <DetailRow
          label={
            attempt.protocol === 'WS'
              ? t('WS handshake status')
              : t('Status Code')
          }
          value={attempt.status}
          mono
        />
      )}
    </>
  )
}
