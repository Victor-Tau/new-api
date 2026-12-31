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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { handleServerError } from '@/lib/handle-server-error'

import { getEnterprise, useEnterpriseWrite } from './api'
import { usePlatform } from './platform-form'

type Preview = {
  checksum: string
  expected_version: number
  latest: { expires_at: number }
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
  if (!current || preview.isError) {
    return (
      <Button
        variant='outline'
        disabled={preview.isFetching}
        onClick={() => void preview.refetch()}
      >
        {t('Refresh configuration')}
      </Button>
    )
  }
  return (
    <section className='grid min-w-0 gap-2 rounded-lg border p-4'>
      <h3 className='font-medium'>
        {t('Published configuration')} · v{current.expected_version}
      </h3>
      {current.latest.expires_at > 0 && (
        <p className='text-sm'>
          {t('Expires at')}{' '}
          {new Date(current.latest.expires_at * 1000).toISOString()}
        </p>
      )}
      {current.delivery.map((row) => (
        <p key={row.target} className='text-sm'>
          {row.target} · {row.applied_at ? t('Applied') : t('Pending')}{' '}
          {row.status || ''}
        </p>
      ))}
      <Button
        className='justify-self-start'
        onClick={() => setApproval(current)}
      >
        {t('Review configuration')}
      </Button>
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
          {impact.isError && (
            <Button variant='outline' onClick={() => void impact.refetch()}>
              {t('Retry')}
            </Button>
          )}
          {impact.data && (
            <div className='bg-muted/60 grid max-h-48 gap-2 overflow-auto rounded-xl p-3 text-sm'>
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
          <pre className='max-h-64 min-w-0 overflow-auto text-xs' tabIndex={0}>
            {JSON.stringify(approval.draft, null, 2)}
          </pre>
        </ConfirmDialog>
      )}
    </section>
  )
}
