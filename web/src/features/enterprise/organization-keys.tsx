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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { QuotaDetailsPopover } from '@/components/quota-details-popover'
import { Button } from '@/components/ui/button'
import { API_KEY_STATUS } from '@/features/keys/constants'
import type { TokenAutoGroupsConfig } from '@/features/keys/types'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { formatTimestamp } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'

import { useEnterpriseWrite } from './api'
import {
  pageSize,
  useOrganizationAmounts,
  useOrganizationData,
  useOrganizationScope,
} from './lib/organization'
import {
  type OrganizationKey,
  OrganizationKeyDialog,
} from './organization-key-dialog'
import {
  KeyStatus,
  OrganizationData,
  OrganizationPage,
} from './organization-ui'

type KeyPage = { items: OrganizationKey[]; total: number }
const tokenPath = '/api/token/'

function KeyBalance(props: { token: OrganizationKey }) {
  const { t } = useTranslation()
  const { quota } = useOrganizationAmounts()
  const token = props.token
  const remaining = token.unlimited_quota
    ? t('Unlimited')
    : quota(token.available_quota)
  return (
    <QuotaDetailsPopover
      title={t('Key remaining quota')}
      triggerLabel={token.name + ' · ' + remaining}
      details={[
        {
          label: t('Spending limit'),
          value: token.unlimited_quota
            ? t('Unlimited')
            : quota(token.limit_quota),
        },
        { label: t('Used amount'), value: quota(token.used_quota) },
        { label: t('Reserved'), value: quota(token.reserved_quota) },
      ]}
      summary={{ label: t('Remaining'), value: remaining }}
      description={t('Organization funds and your own limit still apply.')}
    >
      {remaining}
    </QuotaDetailsPopover>
  )
}

export function OrganizationKeys(props: { summary?: boolean }) {
  const { t } = useTranslation()
  const userID = useAuthStore((s) => s.auth.user?.id)
  const [page, setPage] = useState(1)
  const query = useOrganizationData<KeyPage>(tokenPath, {
    p: page,
    page_size: pageSize,
  })
  return (
    <OrganizationData query={query}>
      {(data) => {
        const own = (data.items ?? []).filter((item) => item.user_id === userID)
        return (
          <>
            {props.summary ? (
              <StaticDataTable
                data={own}
                getRowKey={(e) => e.id}
                emptyContent={t('No API keys')}
                columns={[
                  { id: 'key', header: t('Key name'), cell: (e) => e.name },
                  {
                    id: 'group',
                    header: t('Model group'),
                    cell: (e) => e.group,
                  },
                  {
                    id: 'remaining',
                    header: t('Key remaining quota'),
                    cell: (e) => <KeyBalance token={e} />,
                  },
                  {
                    id: 'status',
                    header: t('Status'),
                    cell: (e) => <KeyStatus status={e.status} />,
                  },
                ]}
              />
            ) : (
              <ManageKeys keys={own} onCreate={() => setPage(1)} />
            )}
            <OrganizationPage
              page={page}
              total={data.total}
              rows={own.length}
              onChange={setPage}
            />
          </>
        )
      }}
    </OrganizationData>
  )
}

type Revoke = { token: OrganizationKey; action: 'disable' | 'delete' }

function ManageKeys(props: { keys: OrganizationKey[]; onCreate: () => void }) {
  const { t } = useTranslation()
  const { quota } = useOrganizationAmounts()
  const scope = useOrganizationScope()
  const client = useQueryClient()
  const write = useEnterpriseWrite()
  const { copyToClipboard } = useCopyToClipboard()
  const [editor, setEditor] = useState<OrganizationKey | 'new'>()
  const [target, setTarget] = useState<Revoke>()
  const groups = useOrganizationData<TokenAutoGroupsConfig>(
    tokenPath + 'auto-groups'
  )
  const enabled = !!groups.data?.groups.length && !groups.isError
  const refresh = () =>
    void client.invalidateQueries({ queryKey: [...scope, tokenPath] })
  const remove = useMutation({
    mutationFn: ({ token, action }: Revoke) =>
      action === 'delete'
        ? write('delete', tokenPath + token.id, {})
        : write('put', tokenPath + '?status_only=true', {
            id: token.id,
            status: API_KEY_STATUS.DISABLED,
          }),
    onSuccess: () => {
      setTarget(undefined)
      refresh()
      toast.success(t('Changes saved'))
    },
    retry: false,
  })
  const copy = useMutation({
    mutationFn: async (token: OrganizationKey) => {
      const result = await write<{ key: string }>(
        'post',
        tokenPath + token.id + '/key',
        {}
      )
      // Neither the query cache nor a later login may receive this value.
      if (
        result?.key &&
        useAuthStore.getState().auth.user?.id === token.user_id
      )
        await copyToClipboard('sk-' + result.key)
    },
    retry: false,
    gcTime: 0,
  })
  return (
    <>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <span className='text-muted-foreground'>
          {t('Organization funds and your own limit still apply.')}
        </span>
        <Button disabled={!enabled} onClick={() => setEditor('new')}>
          {t('Create API key')}
        </Button>
      </div>
      {!groups.isPending && !enabled && (
        <p role='status'>{t('No authorized model groups are available.')}</p>
      )}
      {!props.keys.length ? (
        <EmptyState title={t('No API keys')} />
      ) : (
        <StaticDataTable
          data={props.keys}
          getRowKey={(key) => key.id}
          columns={[
            { id: 'id', header: t('Key ID'), cell: (k) => k.id },
            {
              id: 'name',
              header: t('Key name'),
              cell: (k) => (
                <div className='flex flex-col gap-1'>
                  <strong>{k.name}</strong>
                  <code>{k.key.includes('*') ? 'sk-' + k.key : '••••••'}</code>
                </div>
              ),
            },
            {
              id: 'group',
              header: t('Model group'),
              cell: (k) => k.auto_groups?.join(' → ') || k.group,
            },
            {
              id: 'status',
              header: t('Status'),
              cell: (k) => <KeyStatus status={k.status} />,
            },
            {
              id: 'remaining',
              header: t('Key remaining quota'),
              cell: (k) => <KeyBalance token={k} />,
            },
            {
              id: 'reserved',
              header: t('Reserved'),
              cell: (k) => quota(k.reserved_quota),
            },
            {
              id: 'expires',
              header: t('Expiration'),
              cell: (k) =>
                k.expired_time === -1
                  ? t('Never')
                  : formatTimestamp(k.expired_time),
            },
            {
              id: 'actions',
              header: t('Actions'),
              cell: (k) => (
                <div className='flex flex-wrap gap-1'>
                  {k.status === API_KEY_STATUS.ENABLED && (
                    <>
                      <Button
                        variant='outline'
                        size='sm'
                        disabled={copy.isPending}
                        onClick={() => copy.mutate(k)}
                      >
                        {t('Copy API key')}
                      </Button>
                      <Button
                        variant='outline'
                        size='sm'
                        disabled={!enabled}
                        onClick={() => setEditor(k)}
                      >
                        {t('Edit')}
                      </Button>
                      <Button
                        variant='outline'
                        size='sm'
                        onClick={() =>
                          setTarget({ token: k, action: 'disable' })
                        }
                      >
                        {t('Disable key')}
                      </Button>
                    </>
                  )}
                  <Button
                    variant='destructive'
                    size='sm'
                    onClick={() => setTarget({ token: k, action: 'delete' })}
                  >
                    {t('Delete')}
                  </Button>
                </div>
              ),
            },
          ]}
        />
      )}
      {editor && groups.data && (
        <OrganizationKeyDialog
          token={editor === 'new' ? undefined : editor}
          groups={groups.data}
          onClose={() => setEditor(undefined)}
          onSaved={() => {
            if (editor === 'new') props.onCreate()
            setEditor(undefined)
            refresh()
            toast.success(t('Changes saved'))
          }}
        />
      )}
      {target && (
        <ConfirmDialog
          open
          destructive
          title={
            target.action === 'delete' ? t('Delete API key') : t('Disable key')
          }
          desc={t('Key #{{id}} will stop working permanently.', {
            id: target.token.id,
          })}
          onOpenChange={(open) => {
            if (!open && !remove.isPending) setTarget(undefined)
          }}
          isLoading={remove.isPending}
          handleConfirm={() => remove.mutate(target)}
        />
      )}
    </>
  )
}
