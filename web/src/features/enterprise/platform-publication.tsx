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
import { useMutation, useQuery } from '@tanstack/react-query'
import { ChevronRight } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestamp } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import { getEnterprise, useEnterpriseWrite } from './api'
import { usePlatform } from './platform-form'

type Preview = {
  checksum: string
  expected_version: number
  latest: { expires_at: number; checksum: string }
  delivery: { target: string; status: number; applied_at: number }[]
  draft: {
    groups?: {
      name: string
      code: string
      enabled: boolean
      retail_default?: boolean
      models: string[]
    }[]
    target: string
    channels: { id: number }[] | null
  }[]
}

const path = '/api/option/publication'
const expiryWarningMs = 2 * 60 * 60 * 1000

export function PlatformPublication() {
  const { t } = useTranslation()
  const platform = usePlatform()
  const write = useEnterpriseWrite()
  const [approval, setApproval] = useState<Preview>()
  const preview = useQuery({
    queryKey: [...platform.key, 'publication'],
    queryFn: () => getEnterprise<Preview>(path),
    refetchInterval: (query) =>
      query.state.data?.delivery.some((row) => !row.applied_at) ? 10000 : false,
  })
  const groups =
    approval?.draft.find((s) => s.target === 'retail')?.groups ?? []
  const impact = useQuery({
    queryKey: [...platform.key, 'impact', approval?.checksum],
    enabled: !!approval && groups.length > 0,
    gcTime: 0,
    queryFn: async () => {
      type Impact = {
        eligible: Record<string, number>
        defaults: Record<string, boolean>
        review: number
      }
      const result: Impact = { eligible: {}, defaults: {}, review: 0 }
      // Keep encoded group names within usual reverse proxy URL limits.
      let query = new URLSearchParams()
      async function readBatch() {
        const batch = await getEnterprise<Impact>(
          `/api/user/access/impact?${query.toString()}`
        )
        Object.assign(result.eligible, batch.eligible)
        result.defaults = batch.defaults
        result.review = batch.review
        query = new URLSearchParams()
      }
      for (const group of groups) {
        query.append('code', group.code)
        if (query.size >= 256 || query.toString().length >= 6000) {
          await readBatch()
        }
      }
      if (query.size) await readBatch()
      return result
    },
  })
  const publish = useMutation({
    retry: false,
    mutationFn: (policy: Preview) =>
      write(
        'post',
        path,
        {
          expected_version: policy.expected_version,
          checksum: policy.checksum,
        },
        { action: 'publish_policy', organizationID: 0 }
      ),
    onSuccess: () => {
      setApproval(undefined)
      platform.saved()
    },
    onError: (error) => {
      handleServerError(error)
      setApproval(undefined)
      void preview.refetch()
    },
  })
  const current = preview.data
  if (preview.isPending) {
    return <LoadingState inline message={t('Loading...')} />
  }
  if (!current || preview.isError) {
    return (
      <ErrorState
        title={t('Could not load publication status')}
        className='min-h-0 p-3'
        action={
          <Button
            variant='outline'
            disabled={preview.isFetching}
            onClick={() => void preview.refetch()}
          >
            {t('Refresh configuration')}
          </Button>
        }
      />
    )
  }
  return (
    <>
      <PublicationSummary
        current={current}
        review={() => setApproval(current)}
        refresh={() => void preview.refetch()}
        refreshing={preview.isFetching}
      />
      {approval && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open) setApproval(undefined)
          }}
          title={t('Publish configuration')}
          desc={t(
            'Only the listed channels will be available. This version expires after 24 hours.'
          )}
          confirmText={t('Publish')}
          disabled={groups.length > 0 && !impact.isSuccess}
          handleConfirm={() => publish.mutate(approval)}
          isLoading={publish.isPending}
        >
          {impact.isLoading && (
            <LoadingState inline message={t('Loading...')} />
          )}
          {impact.isError && (
            <ErrorState
              className='min-h-0 p-2'
              onRetry={() => void impact.refetch()}
            />
          )}
          {impact.data && (
            <div className='bg-muted/60 grid max-h-48 min-w-0 gap-2 overflow-auto rounded-xl p-3 text-sm wrap-anywhere'>
              <p>
                {t('Previous empty assignments awaiting review: {{count}}', {
                  count: impact.data.review,
                })}
              </p>
              {groups.map((g) => {
                const before = !!impact.data.defaults[g.code]
                const after = !!(g.enabled && g.retail_default)
                if (!before && !after) return null
                const count = impact.data.eligible[g.code]
                let label = t('Inherited by {{count}} users', { count })
                if (before !== after) {
                  label = after
                    ? t('Grant to {{count}} users', { count })
                    : t('Withdraw from {{count}} users', { count })
                }
                return (
                  <div key={g.code}>
                    <strong>
                      {g.name} · {label}
                    </strong>
                    <p className='break-all'>{g.models?.join(', ') || '—'}</p>
                  </div>
                )
              })}
            </div>
          )}
          <Collapsible className='min-w-0'>
            <CollapsibleTrigger className='group/details flex min-h-11 items-center gap-2 rounded-lg text-sm font-medium'>
              <ChevronRight
                aria-hidden='true'
                className='size-4 group-aria-expanded/details:rotate-90 motion-safe:transition-transform'
              />
              {t('Configuration details')}
            </CollapsibleTrigger>
            <CollapsibleContent>
              <pre
                className='bg-muted max-h-64 min-w-0 overflow-auto rounded-xl p-3 text-xs'
                tabIndex={0}
              >
                {JSON.stringify(approval.draft, null, 2)}
              </pre>
            </CollapsibleContent>
          </Collapsible>
        </ConfirmDialog>
      )}
    </>
  )
}

function PublicationSummary(props: {
  current: Preview
  review: () => void
  refresh: () => void
  refreshing: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const current = props.current
  const published = current.expected_version > 0
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    // Refresh expiration independently of the receipt polling, which stops once all targets acknowledge.
    const timer = window.setInterval(() => setNow(Date.now()), 30000)
    return () => window.clearInterval(timer)
  }, [])
  const remaining = current.latest.expires_at * 1000 - now
  const changed = current.latest.checksum !== current.checksum
  const failed = current.delivery.some((row) => !row.applied_at && row.status)
  const pending = current.draft.some(
    (snapshot) =>
      !current.delivery.some(
        (row) => snapshot.target === row.target && row.applied_at
      )
  )
  const serviceNames: Record<string, string> = {
    retail: t('Personal site'),
    enterprise: t('Organization sites'),
    relay: t('Model services'),
  }
  return (
    <Collapsible className='bg-muted/40 min-w-0 rounded-2xl border p-3 sm:px-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <CollapsibleTrigger className='group/status focus-visible:ring-ring flex min-h-11 min-w-0 flex-1 items-center gap-2 rounded-xl text-start text-sm focus-visible:ring-2 focus-visible:outline-none max-sm:basis-full'>
          <ChevronRight
            aria-hidden='true'
            className='text-muted-foreground size-4 shrink-0 group-aria-expanded/status:rotate-90 motion-safe:transition-transform'
          />
          <span
            className='flex flex-wrap items-center gap-2'
            aria-live='polite'
          >
            <span className='font-semibold'>
              {t('Published configuration')}
            </span>
            {!published && (
              <Badge variant='outline'>{t('Not published')}</Badge>
            )}
            {published && changed && (
              <Badge variant='outline'>{t('Unpublished changes')}</Badge>
            )}
            {published && remaining <= 0 && (
              <Badge variant='destructive'>{t('Expired')}</Badge>
            )}
            {published && remaining > 0 && remaining <= expiryWarningMs && (
              <Badge variant='warning' className='text-foreground'>
                {t('Expires within 2 hours')}
              </Badge>
            )}
            {failed && <Badge variant='destructive'>{t('Failed')}</Badge>}
            {published && !failed && pending && (
              <Badge variant='outline'>{t('Pending')}</Badge>
            )}
            {published && !changed && !failed && !pending && remaining > 0 && (
              <Badge variant='secondary'>{t('Applied')}</Badge>
            )}
          </span>
        </CollapsibleTrigger>
        <Button
          className='min-h-11 sm:min-h-9'
          variant='outline'
          onClick={props.review}
        >
          {t('Review configuration')}
        </Button>
      </div>
      <CollapsibleContent>
        <div className='mt-3 grid gap-3 border-t pt-3 text-sm'>
          {published && (
            <div className='flex flex-wrap items-center gap-x-4 gap-y-1'>
              <strong>
                {t('Version')} v{current.expected_version}
              </strong>
              <span className='text-muted-foreground'>{t('Expires at')}</span>
              <time
                dateTime={new Date(
                  current.latest.expires_at * 1000
                ).toISOString()}
              >
                {formatTimestamp(current.latest.expires_at)}
              </time>
            </div>
          )}
          <div className='grid min-w-0 gap-2 sm:grid-cols-3'>
            {current.draft.map((snapshot) => {
              const row = current.delivery.find(
                (r) => r.target === snapshot.target
              )
              let status = t('Pending')
              if (row?.applied_at) status = t('Applied')
              else if (row?.status) status = t('Failed')
              return (
                <div
                  key={snapshot.target}
                  className='bg-card grid min-w-0 content-start gap-1 rounded-xl border p-3'
                >
                  <strong>
                    {serviceNames[snapshot.target] ?? snapshot.target}
                  </strong>
                  {published && (
                    <p>
                      {status} {row?.status || ''}{' '}
                      {row?.applied_at ? formatTimestamp(row.applied_at) : ''}
                    </p>
                  )}
                  <p className='text-muted-foreground'>
                    {t('Draft')} ·{' '}
                    {t('Channels {{channels}} · Groups {{groups}}', {
                      channels: formatNumber(
                        snapshot.channels?.length ?? 0,
                        locale
                      ),
                      groups: formatNumber(
                        snapshot.groups?.length ?? 0,
                        locale
                      ),
                    })}
                  </p>
                </div>
              )
            })}
          </div>
          <Button
            variant='outline'
            className='justify-self-start'
            disabled={props.refreshing}
            onClick={props.refresh}
          >
            {t('Refresh configuration')}
          </Button>
        </div>
      </CollapsibleContent>
    </Collapsible>
  )
}
