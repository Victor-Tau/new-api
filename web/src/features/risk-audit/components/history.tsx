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
import type { ColumnDef, OnChangeFn, PaginationState } from '@tanstack/react-table'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import {
  DataTablePagination,
  DataTableView,
  TruncatedCell,
  useDataTable,
} from '@/components/data-table'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { formatTimestamp } from '@/lib/format'

import type { AuditEvent } from '../api'

type BlockActions = {
  total: number
  pagination: PaginationState
  onPaginationChange: OnChangeFn<PaginationState>
  onUnblock: (event: AuditEvent) => void
  pending: boolean
}

export function History(props: { rows: AuditEvent[]; blocks?: BlockActions }) {
  const { t } = useTranslation()
  const blocks = props.blocks
  const actions = {
    missing_session: t('No session to block'),
    audit: t('Audit only'),
    block_session: t('Session blocked'),
  }
  const columns: ColumnDef<AuditEvent>[] = [
    {
      id: 'time',
      header: t('Time'),
      cell: ({ row }) => (
        <div className='space-y-1'>
          <div>{formatTimestamp(row.original.created_at)}</div>
          <div className='text-muted-foreground' data-table-text='secondary'>
            {t('Rule #{{id}}', { id: row.original.rule_id })}
          </div>
        </div>
      ),
    },
    {
      id: 'session',
      header: t('Inbound session ID'),
      cell: ({ row }) => (
        <div className='space-y-1'>
          {row.original.inbound_session_id ? (
            <div className='flex max-w-56 items-center gap-1'>
              <TruncatedCell tabIndex={0}>{row.original.inbound_session_id}</TruncatedCell>
              <CopyButton value={row.original.inbound_session_id} className='size-6' />
            </div>
          ) : '—'}
          <div className='text-muted-foreground' data-table-text='secondary'>
            {t('User #{{id}}', { id: row.original.user_id })}
          </div>
        </div>
      ),
    },
    {
      id: 'error',
      header: t('Upstream error code'),
      cell: ({ row }) => (
        <div className='max-w-64 space-y-1'>
          <TruncatedCell tabIndex={0}>{row.original.error_code}</TruncatedCell>
          <div className='text-muted-foreground' data-table-text='secondary'>
            {row.original.status_code ? `HTTP ${row.original.status_code}` : '—'}
            {' · '}
            {t('Channel #{{id}}', { id: row.original.channel_id })}
          </div>
        </div>
      ),
    },
    {
      id: 'result',
      header: t('Result'),
      cell: ({ row }) => (
        <div className='space-y-1'>
          <Badge variant={row.original.action === 'block_session' ? 'warning' : 'secondary'}>
            {actions[row.original.action]}
          </Badge>
          {row.original.released_at ? (
            <div className='text-muted-foreground' data-table-text='secondary'>
              {t('Unblocked by #{{id}} at {{time}}', {
                id: row.original.released_by,
                time: formatTimestamp(row.original.released_at),
              })}
            </div>
          ) : null}
          {row.original.action === 'block_session' && !row.original.released_at && (
            <div className='text-muted-foreground' data-table-text='secondary'>
              {row.original.expires_at
                ? t('Until {{time}}', { time: formatTimestamp(row.original.expires_at) })
                : t('Permanent')}
            </div>
          )}
        </div>
      ),
    },
    {
      id: 'request',
      header: t('Request ID'),
      cell: ({ row }) => row.original.request_id ? (
        <div className='flex max-w-48 items-center gap-1'>
          <TruncatedCell tabIndex={0}>{row.original.request_id}</TruncatedCell>
          <CopyButton value={row.original.request_id} className='size-6' />
        </div>
      ) : '—',
    },
  ]
  if (blocks) {
    columns.push({
      id: 'unblock',
      header: t('Actions'),
      cell: ({ row }) => (
        <Button
          size='sm'
          variant='outline'
          disabled={blocks.pending}
          onClick={() => blocks.onUnblock(row.original)}
        >
          {t('Unblock')}
        </Button>
      ),
    })
  }

  const { table } = useDataTable({
    data: props.rows,
    columns,
    getRowId: (row) => String(row.id),
    pagination: blocks?.pagination,
    onPaginationChange: blocks?.onPaginationChange,
    manualPagination: !!blocks,
    ensurePageInRange: (pageCount) => {
      if (blocks && blocks.pagination.pageIndex >= Math.max(pageCount, 1)) {
        blocks.onPaginationChange({
          ...blocks.pagination,
          pageIndex: Math.max(0, pageCount - 1),
        })
      }
    },
    columnFilters: [],
    columnVisibilityStorageKey: false,
    columnSizingStorageKey: false,
    totalCount: blocks?.total,
    enableSorting: false,
    autoResetPageIndex: false,
  })

  return (
    <div className='space-y-3'>
      <p className='text-muted-foreground'>
        {blocks
          ? t('Editing, disabling or deleting a rule does not lift existing blocks.')
          : t('The 100 most recent matches are shown.')}
      </p>
      <DataTableView
        table={table}
        emptyTitle={blocks ? t('No active blocks') : t('No matching events yet')}
        emptyDescription=''
      />
      {table.getPageCount() > 1 && <DataTablePagination table={table} compact />}
    </div>
  )
}
