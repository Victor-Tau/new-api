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
import { useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Popover,
  PopoverTrigger,
  PopoverContent,
  PopoverTitle,
} from '@/components/ui/popover'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import {
  failedAttempt,
  measured,
  numberedAttempts,
} from '../../lib/relay-attempts'
import {
  fallbackReason,
  protocolName,
  savings,
  transferProtocol,
  transferSize,
  validSize,
} from '../../lib/transfer'
import type { RelayStages, RelayUpload, RelayAttempt } from '../../types'
import {
  DetailRow,
  DetailSection,
  AttemptSummary,
  EarlierAttempts,
} from './log-detail-layout'

export function TransferRows(props: {
  upload: RelayUpload
  protocol?: string
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const upload = props.upload
  const original = upload.original_bytes
  const reused = upload.reused_bytes
  const protocol = upload.protocol || props.protocol
  const size = (bytes?: number) =>
    validSize(bytes) ? `${formatNumber(bytes, locale)} B` : '—'
  const delta =
    validSize(original) &&
    original > 0 &&
    validSize(reused) &&
    reused <= original
      ? `${formatNumber((reused * 100) / original, locale)}%`
      : '—'
  const reason = upload.fallback_reason
  return (
    <>
      {protocol && (
        <DetailRow
          label={t('Transfer protocol')}
          value={
            <>
              {protocolName(protocol, t)}
              {upload.protocol && (
                <code className='text-muted-foreground ml-1'>
                  {upload.protocol}
                </code>
              )}
            </>
          }
        />
      )}
      {upload.encoding && (
        <DetailRow
          label={t('Outbound encoding')}
          value={upload.encoding}
          mono
        />
      )}
      <DetailRow label={t('Original size')} value={size(original)} mono />
      <DetailRow
        label={t('Transfer size')}
        value={size(upload.encoded_bytes)}
        mono
      />
      <DetailRow
        label={t('Compression ratio')}
        value={savings(upload, locale, t)}
        mono
      />
      {validSize(reused) && (
        <>
          <DetailRow label={t('Reused bytes')} value={size(reused)} mono />
          <DetailRow label={t('Delta hit rate')} value={delta} mono />
        </>
      )}
      {measured(upload.encode_ms) && (
        <DetailRow
          label={t('Request encoding time')}
          value={t('{{value}} ms', {
            value: Intl.NumberFormat(locale, {
              maximumFractionDigits: 3,
            }).format(upload.encode_ms),
          })}
          mono
        />
      )}
      {reason && (
        <DetailRow
          label={t('Fallback reason')}
          value={
            <>
              {fallbackReason(reason, t, upload.resource)}{' '}
              <code className='text-muted-foreground'>{reason}</code>
            </>
          }
        />
      )}
    </>
  )
}

export function TransferDetails(props: { stages: RelayStages }) {
  const { t } = useTranslation()
  const rejection = props.stages.rejection
  return (
    <>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Sizes compare the rewritten request with the outbound payload, including reuse. They exclude network overhead and do not confirm delivery.'
        )}
      </p>
      <EarlierAttempts stages={props.stages} />
      {numberedAttempts(props.stages).map(({ attempt, number }) => (
        <DetailSection
          key={number}
          label={t('Transfer details · attempt {{number}}', { number })}
        >
          <AttemptSummary attempt={attempt} />
          {attempt.protocol && (
            <DetailRow
              label={t('Underlying protocol')}
              value={attempt.protocol}
              mono
            />
          )}
          {attempt.ws_compression && (
            <DetailRow
              label={t('WS compression')}
              value={
                attempt.ws_compression === 'none'
                  ? t('Not negotiated')
                  : attempt.ws_compression
              }
              mono
            />
          )}
          {attempt.upload && (
            <TransferRows
              upload={attempt.upload}
              protocol={transferProtocol(attempt)}
            />
          )}
          {attempt.protocol === 'WS' &&
            attempt.upload?.encoding?.includes('-refill') && (
              <p className='text-muted-foreground text-xs'>
                {t('WS payload includes the refill.')}
              </p>
            )}
        </DetailSection>
      ))}
      {rejection && (
        <DetailRow
          label={t('Rejection reason')}
          value={
            <>
              {fallbackReason(rejection, t, 'encoder')} <code>{rejection}</code>
            </>
          }
        />
      )}
    </>
  )
}

function TransferSummary(props: { attempt: RelayAttempt; failed?: boolean }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const attempt = props.attempt
  const protocol = transferProtocol(attempt)
  const upload = attempt.upload
  const reason = upload?.fallback_reason
  const explanation = reason && fallbackReason(reason, t, upload?.resource)
  const failed =
    props.failed ||
    failedAttempt(attempt) ||
    (attempt.status != null && attempt.status >= 400)
  const direct =
    protocol?.startsWith('direct-') &&
    (attempt.status === 101 ||
      (attempt.status != null && attempt.status >= 200 && attempt.status < 300))
  let outcome = explanation
  if (failed) {
    outcome = [t('Failed'), attempt.status, explanation]
      .filter(Boolean)
      .join(' · ')
  } else if (direct && explanation) {
    outcome = t('Sent directly · {{reason}}', { reason: explanation })
  }
  return (
    <>
      <span className='font-medium'>
        {[protocol && protocolName(protocol, t), upload?.encoding]
          .filter(Boolean)
          .join(' · ')}
      </span>
      {upload &&
        (validSize(upload.original_bytes) ||
          validSize(upload.encoded_bytes)) && (
          <span className='text-muted-foreground tabular-nums'>
            {transferSize(upload.original_bytes, locale)} →{' '}
            {transferSize(upload.encoded_bytes, locale)} ·{' '}
            {savings(upload, locale, t, true)}
          </span>
        )}
      {outcome && (
        <span className={failed ? 'text-destructive' : 'text-muted-foreground'}>
          {outcome}
        </span>
      )}
    </>
  )
}

export function TransferMetricsCell(props: {
  stages?: RelayStages
  failed?: boolean
}) {
  const { t } = useTranslation()
  const panelRef = useRef<HTMLDivElement>(null)
  const stages = props.stages
  const last = stages?.attempts?.at(-1)
  const rejection = stages?.rejection
  if (
    !stages ||
    (!rejection && !last?.upload && !last?.protocol && last?.status == null)
  ) {
    return <span className='text-muted-foreground'>—</span>
  }
  return (
    <Popover>
      <PopoverTrigger
        onClick={(event) => event.stopPropagation()}
        render={
          <Button
            variant='ghost'
            className='h-auto min-h-8 max-w-full min-w-0 flex-col items-start gap-0.5 px-0.5 py-0.5 text-left text-xs leading-tight font-normal wrap-anywhere whitespace-normal'
          />
        }
      >
        <span className='sr-only'>{t('Transfer details')}</span>
        {stages.attempt_count > 1 && (
          <span className='text-muted-foreground'>
            {t('Attempt {{number}} of {{count}}', {
              number: stages.attempt_count,
              count: stages.attempt_count,
            })}
          </span>
        )}
        {rejection ? (
          <span className='text-destructive'>
            {fallbackReason(rejection, t, 'encoder')}
          </span>
        ) : (
          last && <TransferSummary attempt={last} failed={props.failed} />
        )}
      </PopoverTrigger>
      <PopoverContent
        onClick={(event) => event.stopPropagation()}
        ref={panelRef}
        initialFocus={panelRef}
        align='end'
        className='max-h-[min(80dvh,var(--available-height))] w-96 max-w-[calc(100vw-2rem)] overflow-y-auto overscroll-contain p-3 tabular-nums [&>div]:shrink-0'
      >
        <PopoverTitle>{t('Transfer details')}</PopoverTitle>
        <TransferDetails stages={stages} />
      </PopoverContent>
    </Popover>
  )
}
