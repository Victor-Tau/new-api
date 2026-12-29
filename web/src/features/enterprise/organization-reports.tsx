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
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { DateTimePicker } from '@/components/datetime-picker'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { Button } from '@/components/ui/button'
import { Field, FieldError, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { formatNumber, formatTimestamp } from '@/lib/format'

import { exportEnterprise } from './api'
import {
  pageSize,
  reportParams,
  reportSchema,
  type ReportFields,
  useOrganizationAmounts,
  useOrganizationData,
} from './lib/organization'
import {
  OrganizationData,
  OrganizationMetric,
  OrganizationPage,
} from './organization-ui'

type ReportProps = { path: string; kind: 'usage' | 'ledger'; admin: boolean }
type Entry = {
  id: number
  created_at: number
  member_id: number
  token_id: number
  model_group_id: number
  period: string
  model: string
  status: string
  charge_id: string
  task_id?: string
  request_id: string
  kind?: string
  operation_id?: string
  reference?: string
  balance_delta: number
  reserved_delta: number
  balance?: number
  wallet_reserved?: number
  amount: number
  contract_version?: number
  price_revision?: string
  ratio?: number
  ratio_source?: string
  billing_mode?: string
  usage?: Record<string, unknown>
  charged: number
  reserved: number
  refunded: number
  net: number
}
type Report = {
  total: number
  charged: number
  refunded: number
  reserved: number
  review: number
  items: Entry[]
}

function useReportLabels() {
  const { t } = useTranslation()
  const statuses: Record<string, string> = {
    reserved: t('Reserved'),
    settled: t('Settled'),
    review: t('Pending review'),
    released: t('Released'),
    refunded: t('Refunded'),
  }
  const operations: Record<string, string> = {
    reserve: t('Reservation'),
    increase: t('Additional reservation'),
    segment: t('Partial settlement'),
    settle: t('Settlement'),
    release: t('Release'),
    review: t('Pending review'),
    refund: t('Refund'),
    credit: t('Credit'),
    reverse: t('Reversal'),
  }
  return { statuses, operations }
}

function Filters(props: {
  admin: boolean
  onApply: (params: Record<string, unknown>) => void
}) {
  const { t } = useTranslation()
  const { statuses } = useReportLabels()
  const form = useForm<ReportFields>({
    resolver: zodResolver(reportSchema(t)),
    defaultValues: {
      member_id: '',
      token_id: '',
      model_group_id: '',
      model: '',
      period: '',
      status: '',
    },
  })
  const fields = {
    period: t('Billing period'),
    member_id: t('Member ID'),
    token_id: t('Key ID'),
    model_group_id: t('Model group ID'),
    model: t('Model'),
  }
  return (
    <form
      className='grid gap-3 sm:grid-cols-2 lg:grid-cols-3'
      onSubmit={form.handleSubmit((values) =>
        props.onApply(reportParams(values, props.admin))
      )}
    >
      {(Object.keys(fields) as (keyof typeof fields)[]).map((name) => {
        if (name === 'member_id' && !props.admin) return null
        const error = form.formState.errors[name]
        return (
          <Field key={name} data-invalid={!!error}>
            <FieldLabel htmlFor={'report-' + name}>{fields[name]}</FieldLabel>
            <Input
              id={'report-' + name}
              {...form.register(name)}
              aria-invalid={!!error}
              placeholder={
                name === 'period'
                  ? t('YYYY-MM, cumulative or unlimited')
                  : undefined
              }
            />
            <FieldError>{error?.message}</FieldError>
          </Field>
        )
      })}
      <Field>
        <FieldLabel htmlFor='report-status'>{t('Status')}</FieldLabel>
        <NativeSelect
          className='w-full'
          id='report-status'
          {...form.register('status')}
        >
          <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
          {Object.entries(statuses).map(([value, label]) => (
            <NativeSelectOption key={value} value={value}>
              {label}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      </Field>
      {(['start', 'end'] as const).map((name) => (
        <Controller
          key={name}
          control={form.control}
          name={name}
          render={({ field, fieldState }) => (
            <Field
              aria-label={
                name === 'start' ? t('Start time') : t('End time (exclusive)')
              }
            >
              <span>
                {name === 'start' ? t('Start time') : t('End time (exclusive)')}
              </span>
              <DateTimePicker value={field.value} onChange={field.onChange} />
              <FieldError>{fieldState.error?.message}</FieldError>
            </Field>
          )}
        />
      ))}
      <div className='flex items-end gap-2'>
        <Button type='submit'>{t('Apply filters')}</Button>
        <Button
          type='button'
          variant='outline'
          onClick={() => {
            form.reset()
            props.onApply({})
          }}
        >
          {t('Reset')}
        </Button>
      </div>
    </form>
  )
}

function Details(props: {
  entry: Entry
  ledger: boolean
  admin: boolean
  onClose: () => void
}) {
  const { t } = useTranslation()
  const { quota } = useOrganizationAmounts()
  const e = props.entry
  const modes: Record<string, string> = {
    ratio: t('Token pricing'),
    per_call: t('Per request'),
    tiered_expr: t('Billing expression'),
  }
  const sources: Record<string, string> = {
    group: t('Model group'),
    contract: t('Contract'),
    model: t('Model override'),
  }
  const fields: [string, string | number | undefined][] = [
    [t('Request ID'), e.request_id],
    [t('Charge ID'), e.charge_id],
    [t('Task ID'), e.task_id],
    [t('Billing period'), e.period],
    [t('Member ID'), e.member_id],
    [t('Key ID'), e.token_id],
    [t('Model group ID'), e.model_group_id],
    [t('Model'), e.model],
  ]
  if (props.ledger) {
    fields.push(
      [t('Operation ID'), e.operation_id],
      [t('Reference'), e.reference],
      [t('Amount'), quota(e.amount)],
      [t('Balance change'), quota(e.balance_delta)],
      [t('Reservation change'), quota(e.reserved_delta)]
    )
    if (props.admin)
      fields.push(
        [t('Balance'), quota(e.balance)],
        [t('Reserved'), quota(e.wallet_reserved)]
      )
  } else {
    fields.push(
      [t('Contract version'), e.contract_version],
      [t('Price revision'), e.price_revision],
      [t('Billing mode'), modes[e.billing_mode ?? '']],
      [t('Ratio source'), sources[e.ratio_source ?? '']],
      [t('Effective ratio'), e.ratio === undefined ? '—' : e.ratio + '×'],
      [t('Reserved'), quota(e.reserved)],
      [t('Settled'), quota(e.charged)],
      [t('Refunded'), quota(e.refunded)],
      [t('Net charge'), quota(e.net)]
    )
  }
  return (
    <Dialog
      open
      title={t('Transaction details')}
      description={formatTimestamp(e.created_at)}
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
    >
      <dl className='grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm'>
        {fields.map(
          ([label, value]) =>
            value !== undefined &&
            value !== '' && (
              <div className='contents' key={label}>
                <dt className='text-muted-foreground'>{label}</dt>
                <dd className='text-right break-all tabular-nums'>{value}</dd>
              </div>
            )
        )}
      </dl>
      {e.usage && (
        <div className='mt-4 flex flex-col gap-2'>
          <h3>{t('Usage')}</h3>
          <pre className='bg-muted rounded-lg p-3 text-xs break-all whitespace-pre-wrap'>
            {JSON.stringify(e.usage, null, 2)}
          </pre>
        </div>
      )}
    </Dialog>
  )
}

export function OrganizationLedger(props: ReportProps) {
  return (
    <ReportView
      key={props.path + '/' + props.kind + '/' + props.admin}
      {...props}
    />
  )
}

function ReportView(props: ReportProps) {
  const { t } = useTranslation()
  const { quota, locale } = useOrganizationAmounts()
  const { statuses, operations } = useReportLabels()
  const [page, setPage] = useState(1)
  const [filters, setFilters] = useState<Record<string, unknown>>({})
  const [entry, setEntry] = useState<Entry>()
  const path = props.path + '/' + props.kind
  const ledger = props.kind === 'ledger'
  const query = useOrganizationData<Report>(path, {
    ...filters,
    p: page,
    page_size: pageSize,
  })
  const download = useMutation({
    mutationFn: () => exportEnterprise(path + '/export', filters),
    retry: false,
  })
  const columns: StaticDataTableColumn<Entry>[] = [
    {
      id: 'time',
      header: t('Time'),
      cell: (e) => formatTimestamp(e.created_at),
    },
    ...(props.admin
      ? [
          {
            id: 'member',
            header: t('Member ID'),
            cell: (e: Entry) => e.member_id || '—',
          },
        ]
      : []),
    { id: 'key', header: t('Key ID'), cell: (e) => e.token_id || '—' },
    {
      id: 'model',
      header: t('Model'),
      cell: (e) => e.model || '—',
      cellClassName: 'max-w-48',
    },
    {
      id: 'group',
      header: t('Model group ID'),
      cell: (e) => e.model_group_id || '—',
    },
    {
      id: 'status',
      header: t('Status'),
      cell: (e) => statuses[e.status] || e.status || '—',
    },
  ]
  if (ledger) {
    columns.push(
      {
        id: 'kind',
        header: t('Operation'),
        cell: (e) => operations[e.kind ?? ''] || e.kind,
      },
      {
        id: 'balance',
        header: t('Balance change'),
        cell: (e) => quota(e.balance_delta),
      },
      {
        id: 'reserved',
        header: t('Reservation change'),
        cell: (e) => quota(e.reserved_delta),
      }
    )
  } else {
    columns.push(
      {
        id: 'ratio',
        header: t('Effective ratio'),
        cell: (e) => (e.ratio === undefined ? '—' : e.ratio + '×'),
      },
      { id: 'net', header: t('Net charge'), cell: (e) => quota(e.net) }
    )
  }
  columns.push({
    id: 'details',
    header: t('Actions'),
    cell: (e) => (
      <Button variant='outline' size='sm' onClick={() => setEntry(e)}>
        {t('Details')}
      </Button>
    ),
  })
  return (
    <div className='flex flex-col gap-5'>
      <Filters
        admin={props.admin}
        onApply={(params) => {
          setFilters(params)
          setPage(1)
        }}
      />
      <OrganizationData query={query}>
        {(data) => (
          <>
            {!ledger && (
              <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-4'>
                <OrganizationMetric
                  label={t('Reserved')}
                  amount={quota(data.reserved)}
                />
                <OrganizationMetric
                  label={t('Settled')}
                  amount={quota(data.charged)}
                />
                <OrganizationMetric
                  label={t('Refunded')}
                  amount={quota(data.refunded)}
                />
                <OrganizationMetric
                  label={t('Pending review')}
                  amount={quota(data.review)}
                />
              </div>
            )}
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <span>
                {t('Total:')} {formatNumber(data.total, locale)}
              </span>
              <Button
                variant='outline'
                disabled={download.isPending || data.total === 0}
                onClick={() => download.mutate()}
              >
                {t('Export filtered CSV')}
              </Button>
            </div>
            {data.items.length ? (
              <StaticDataTable
                data={data.items}
                columns={columns}
                getRowKey={(e) => e.id}
              />
            ) : (
              <EmptyState title={t('No matching transactions')} />
            )}
            <OrganizationPage
              page={page}
              total={data.total}
              rows={data.items.length}
              onChange={setPage}
            />
            {entry && (
              <Details
                entry={entry}
                ledger={ledger}
                admin={props.admin}
                onClose={() => setEntry(undefined)}
              />
            )}
          </>
        )}
      </OrganizationData>
    </div>
  )
}
