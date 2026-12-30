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
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { StatusBadge } from '@/components/status-badge'

import {
  type Member,
  organizationBase,
  pageSize,
  useOrganizationAmounts,
  useOrganizationData,
} from './lib/organization'
import { organizationsPath } from './lib/platform'
import { OrganizationData, OrganizationPage } from './organization-ui'

type MemberListProps =
  | { platform: true; organizationID: number }
  | { platform: false; actions: (member: Member) => ReactNode }

type MemberRow = Member & { user_id?: number }

export function MemberList(props: MemberListProps) {
  const { t } = useTranslation()
  const { quota } = useOrganizationAmounts()
  const [page, setPage] = useState(1)
  const path = props.platform
    ? `${organizationsPath}/${props.organizationID}/members`
    : `${organizationBase}/members`
  const members = useOrganizationData<MemberRow[]>(path, {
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
  const columns: StaticDataTableColumn<MemberRow>[] = [
    { id: 'id', header: t('Member ID'), cell: (m) => m.id },
    {
      id: 'name',
      header: t('Member'),
      cell: (m) => (
        <div className='flex flex-col gap-1'>
          <strong>{m.display_name}</strong>
          <span className='text-muted-foreground'>{m.username}</span>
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
          : `${periods[m.limit_type]} · ${quota(m.limit_quota)}`,
    },
    {
      id: 'groups',
      header: t('Model group IDs'),
      cell: (m) => m.group_ids.join(', ') || '—',
      cellClassName: 'max-w-48',
    },
  ]
  if (props.platform) {
    columns.unshift(
      { id: 'user', header: t('User ID'), cell: (m) => m.user_id },
      {
        id: 'role',
        header: t('Role'),
        cell: (m) => (m.admin ? t('Administrator') : t('Member')),
      }
    )
  } else {
    columns.push({ id: 'actions', header: t('Actions'), cell: props.actions })
  }
  return (
    <OrganizationData query={members}>
      {(rows) => (
        <>
          {rows.length === 0 ? (
            <EmptyState title={t('No members on this page')} />
          ) : (
            <StaticDataTable
              data={rows}
              getRowKey={(member) => member.id}
              columns={columns}
            />
          )}
          {(!props.platform || page > 1 || rows.length === pageSize) && (
            <OrganizationPage
              label={props.platform ? t('Organization members') : undefined}
              page={page}
              rows={rows.length}
              onChange={setPage}
            />
          )}
        </>
      )}
    </OrganizationData>
  )
}
