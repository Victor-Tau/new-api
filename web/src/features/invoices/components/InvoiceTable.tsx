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
import type {
  ColumnDef,
  OnChangeFn,
  PaginationState,
} from '@tanstack/react-table'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { DataTablePage, useDataTable } from '@/components/data-table'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestamp } from '@/lib/format'

import { cny } from '../lib/invoice'
import type { Invoice, InvoiceAction } from '../types'

type Actions = {
  admin: boolean
  pending: boolean
  canApply: boolean
  act: (action: InvoiceAction, invoice: Invoice) => void
}

function InvoiceActions(props: Actions & { invoice: Invoice }) {
  const { t } = useTranslation()
  const invoice = props.invoice
  const button = (kind: InvoiceAction, label: string) => (
    <Button
      variant={kind === 'issue' || kind === 'download' ? 'default' : 'outline'}
      size='sm'
      disabled={props.pending || (kind === 'apply' && !props.canApply)}
      onClick={() => props.act(kind, invoice)}
    >
      {label}
    </Button>
  )
  if (props.admin) {
    if (invoice.status === 'pending') {
      return (
        <div className='flex flex-wrap gap-2'>
          {button('issue', t('Mark as issued'))}
          {button('reject', t('Return request'))}
        </div>
      )
    }
    if (invoice.status === 'issued' && !invoice.has_pdf) {
      return button('pdf', t('Attach PDF'))
    }
    return null
  }
  if (invoice.status === 'pending') return button('withdraw', t('Withdraw'))
  if (invoice.status === 'rejected') return button('apply', t('Reapply'))
  if (invoice.status === 'issued' && invoice.has_pdf) {
    return button('download', t('Download PDF'))
  }
  return null
}

export function InvoiceTable(
  props: Actions & {
    rows: Invoice[]
    total: number
    pagination: PaginationState
    setPagination: OnChangeFn<PaginationState>
  }
) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const statuses = {
    pending: t('Pending review'),
    issued: t('Issued'),
    rejected: t('Returned'),
    withdrawn: t('Withdrawn'),
  }
  const variants = {
    pending: 'warning',
    issued: 'default',
    rejected: 'destructive',
    withdrawn: 'secondary',
  } as const
  const types = {
    individual: t('Individual'),
    company: t('Company'),
    organization: t('Organization'),
  }
  const columns: ColumnDef<Invoice>[] = [
    {
      id: 'request',
      header: t('Request'),
      cell: ({ row: { original: invoice } }) => (
        <div className='space-y-1'>
          <p>
            #{invoice.id}{' '}
            {props.admin && ` · ${t('User #{{id}}', { id: invoice.user_id })}`}
          </p>
          <p className='text-muted-foreground whitespace-normal'>
            {formatTimestamp(invoice.created_at)}
          </p>
        </div>
      ),
    },
    {
      id: 'recipient',
      header: t('Invoice title'),
      meta: { mobileTitle: true },
      cell: ({ row: { original: invoice } }) => (
        <div className='max-w-72 space-y-1 break-all whitespace-normal'>
          <p>{invoice.title}</p>
          <p className='text-muted-foreground text-xs'>
            {types[invoice.title_type]}
          </p>
          {invoice.tax_id && (
            <div className='flex items-center gap-1'>
              {invoice.tax_id}
              {props.admin && (
                <CopyButton className='size-6' value={invoice.tax_id} />
              )}
            </div>
          )}
          {invoice.email && (
            <p className='text-muted-foreground'>{invoice.email}</p>
          )}
        </div>
      ),
    },
    {
      id: 'amount',
      header: t('Amount'),
      cell: ({ row }) => (
        <span className='font-medium break-all whitespace-normal tabular-nums'>
          {cny(row.original.amount_cents, locale)}
        </span>
      ),
    },
    {
      id: 'status',
      header: t('Status'),
      meta: { mobileBadge: true },
      cell: ({ row }) => (
        <Badge variant={variants[row.original.status]}>
          {statuses[row.original.status]}
        </Badge>
      ),
    },
    {
      id: 'details',
      header: t('Details'),
      cell: ({ row: { original: invoice } }) => (
        <div className='max-w-72 space-y-1 break-all whitespace-normal'>
          {invoice.reason && (
            <p className='text-destructive'>{invoice.reason}</p>
          )}
          {invoice.invoice_number && (
            <p>
              {t('Invoice number')} · {invoice.invoice_number}
            </p>
          )}
          {invoice.status === 'issued' && !invoice.has_pdf && (
            <p>{t('Awaiting PDF')}</p>
          )}
          {invoice.has_pdf && (
            <p>
              {invoice.confirmed_at
                ? t('Download confirmed')
                : t('PDF available')}
            </p>
          )}
          {!!invoice.reviewed_at && (
            <p className='text-muted-foreground text-xs'>
              {formatTimestamp(invoice.reviewed_at)}
            </p>
          )}
        </div>
      ),
    },
    {
      id: 'actions',
      header: t('Actions'),
      cell: ({ row }) => <InvoiceActions {...props} invoice={row.original} />,
    },
  ]
  const { table } = useDataTable({
    columns,
    data: props.rows,
    getRowId: (row) => String(row.id),
    pagination: props.pagination,
    onPaginationChange: props.setPagination,
    manualPagination: true,
    autoResetPageIndex: false,
    totalCount: props.total,
    columnVisibilityStorageKey: false,
    columnSizingStorageKey: false,
    enableSorting: false,
    ensurePageInRange: (count) => {
      if (props.pagination.pageIndex >= Math.max(count, 1)) {
        props.setPagination({
          ...props.pagination,
          pageIndex: Math.max(0, count - 1),
        })
      }
    },
  })
  return (
    <DataTablePage
      table={table}
      columns={columns}
      toolbarProps={null}
      fixedHeight={false}
      compactPagination
      showPagination={table.getPageCount() > 1}
      emptyTitle={t('No invoice requests')}
      emptyDescription=''
    />
  )
}
