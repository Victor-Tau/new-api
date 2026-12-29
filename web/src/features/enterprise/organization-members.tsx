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
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { API_KEY_STATUS } from '@/features/keys/constants'

import { ActivationDialog } from './activation'
import {
  type Member,
  type MemberTarget,
  organizationBase,
  pageSize,
  useOrganizationAmounts,
  useOrganizationData,
  useOrganizationScope,
} from './lib/organization'
import { MemberDialog } from './organization-member-dialog'
import {
  KeyStatus,
  OrganizationData,
  OrganizationPage,
} from './organization-ui'

type MaskedKey = {
  id: number
  name: string
  key: string
  used_quota: number
  reserved_quota: number
  status: number
}

// This projection and endpoint have no API for obtaining a member's secret.
function MemberKeys(props: {
  member: Member
  onClose: () => void
  onDisable: (keyID: number) => void
}) {
  const { t } = useTranslation()
  const { quota } = useOrganizationAmounts()
  const keys = useOrganizationData<MaskedKey[]>(
    organizationBase + '/members/' + props.member.id + '/keys'
  )
  return (
    <Dialog
      open
      title={t('Member keys')}
      description={props.member.username}
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      contentClassName='sm:max-w-3xl'
    >
      <OrganizationData query={keys}>
        {(rows) => (
          <StaticDataTable
            data={rows}
            getRowKey={(key) => key.id}
            emptyContent={t('No API keys')}
            columns={[
              { id: 'name', header: t('Name'), cell: (key) => key.name },
              {
                id: 'key',
                header: t('API key'),
                cell: (key) => (
                  <code>
                    {key.key.includes('*') ? 'sk-' + key.key : '••••••'}
                  </code>
                ),
              },
              {
                id: 'status',
                header: t('Status'),
                cell: (key) => <KeyStatus status={key.status} />,
              },
              {
                id: 'used',
                header: t('Used amount'),
                cell: (key) => quota(key.used_quota),
              },
              {
                id: 'reserved',
                header: t('Reserved'),
                cell: (key) => quota(key.reserved_quota),
              },
              {
                id: 'disable',
                header: t('Actions'),
                cell: (key) => (
                  <Button
                    size='sm'
                    variant='destructive'
                    disabled={key.status !== API_KEY_STATUS.ENABLED}
                    onClick={() => props.onDisable(key.id)}
                  >
                    {t('Disable key')}
                  </Button>
                ),
              },
            ]}
          />
        )}
      </OrganizationData>
    </Dialog>
  )
}

export function OrganizationMembers(props: { organizationID: number }) {
  const { t } = useTranslation()
  const { quota } = useOrganizationAmounts()
  const scope = useOrganizationScope()
  const client = useQueryClient()
  const [page, setPage] = useState(1)
  const [target, setTarget] = useState<MemberTarget>()
  const [keys, setKeys] = useState<Member>()
  const [activation, setActivation] = useState<string>()
  const members = useOrganizationData<Member[]>(organizationBase + '/members', {
    p: page,
    page_size: pageSize,
  })
  const statuses = {
    pending: t('Pending activation'),
    active: t('Active'),
    disabled: t('Disabled'),
  }
  const periods = {
    monthly: t('Monthly'),
    cumulative: t('Cumulative'),
    unlimited: t('Unlimited'),
  }
  function saved(token?: string) {
    setTarget(undefined)
    setActivation(token)
    void client.invalidateQueries({
      queryKey: [...scope, organizationBase + '/members'],
    })
    if (!token) toast.success(t('Changes saved'))
  }
  function actions(member: Member) {
    if (member.admin)
      return <StatusBadge copyable={false} label={t('Administrator')} />
    const disabled = member.status === 'disabled'
    return (
      <div className='flex flex-wrap gap-1'>
        <Button
          size='sm'
          variant='outline'
          onClick={() => setTarget({ member, action: 'update_member' })}
        >
          {t('Edit')}
        </Button>
        {member.status === 'pending' && (
          <Button
            size='sm'
            variant='outline'
            onClick={() => setTarget({ member, action: 'resend_activation' })}
          >
            {t('New activation code')}
          </Button>
        )}
        {member.status === 'active' && (
          <Button size='sm' variant='outline' onClick={() => setKeys(member)}>
            {t('Member keys')}
          </Button>
        )}
        <Button
          size='sm'
          variant={disabled ? 'outline' : 'destructive'}
          onClick={() =>
            setTarget({
              member,
              action: disabled ? 'restore_member' : 'disable_member',
            })
          }
        >
          {disabled ? t('Restore member') : t('Disable member')}
        </Button>
      </div>
    )
  }
  return (
    <div className='flex flex-col gap-4'>
      <div className='flex justify-end'>
        <Button onClick={() => setTarget({ action: 'create_member' })}>
          {t('Add member')}
        </Button>
      </div>
      <OrganizationData query={members}>
        {(rows) => (
          <>
            {rows.length === 0 ? (
              <EmptyState title={t('No members on this page')} />
            ) : (
              <StaticDataTable
                data={rows}
                getRowKey={(member) => member.id}
                columns={[
                  { id: 'id', header: t('Member ID'), cell: (m) => m.id },
                  {
                    id: 'name',
                    header: t('Member'),
                    cell: (m) => (
                      <div className='flex flex-col gap-1'>
                        <strong>{m.display_name}</strong>
                        <span className='text-muted-foreground'>
                          {m.username}
                        </span>
                      </div>
                    ),
                  },
                  {
                    id: 'status',
                    header: t('Status'),
                    cell: (m) => (
                      <StatusBadge
                        variant={m.status === 'active' ? 'success' : 'neutral'}
                        label={statuses[m.status]}
                        copyable={false}
                      />
                    ),
                  },
                  {
                    id: 'limit',
                    header: t('Spending limit'),
                    cell: (m) =>
                      m.limit_type === 'unlimited'
                        ? t('Unlimited')
                        : periods[m.limit_type] + ' · ' + quota(m.limit_quota),
                  },
                  {
                    id: 'groups',
                    header: t('Model group IDs'),
                    cell: (m) => m.group_ids.join(', ') || '—',
                    cellClassName: 'max-w-48',
                  },
                  { id: 'actions', header: t('Actions'), cell: actions },
                ]}
              />
            )}
            <OrganizationPage
              page={page}
              rows={rows.length}
              onChange={setPage}
            />
          </>
        )}
      </OrganizationData>
      {target && (
        <MemberDialog
          organizationID={props.organizationID}
          target={target}
          onClose={() => setTarget(undefined)}
          onSaved={saved}
        />
      )}
      {keys && (
        <MemberKeys
          member={keys}
          onClose={() => setKeys(undefined)}
          onDisable={(keyID) => {
            setTarget({ action: 'disable_key', member: keys, keyID })
            setKeys(undefined)
          }}
        />
      )}
      {activation && (
        <ActivationDialog
          token={activation}
          onClose={() => setActivation(undefined)}
        />
      )}
    </div>
  )
}
