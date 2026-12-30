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
import type { UseQueryResult } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { DataTablePagination, useDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import {
  Field,
  FieldLabel,
  FieldDescription,
  FieldError,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { API_KEY_STATUSES } from '@/features/keys/constants'

import { pageSize, useOrganizationAmounts } from './lib/organization'

export function OrganizationData<T>(props: {
  query: UseQueryResult<T>
  children: (data: T) => ReactNode
}) {
  if (props.query.isPending) return <LoadingState />
  if (props.query.isError) {
    return (
      <div role='alert'>
        <ErrorState onRetry={() => void props.query.refetch()} />
      </div>
    )
  }
  return <>{props.children(props.query.data)}</>
}

export function OrganizationPage(props: {
  label?: string
  page: number
  total?: number
  rows: number
  onChange: (page: number) => void
}) {
  const { t } = useTranslation()
  const pagination = { pageIndex: props.page - 1, pageSize }
  const { table } = useDataTable({
    columns: [],
    data: [],
    pagination,
    manualPagination: true,
    totalCount: props.total,
    onPaginationChange: (next) =>
      props.onChange(
        (typeof next === 'function' ? next(pagination) : next).pageIndex + 1
      ),
  })
  if (props.page === 1 && (props.total ?? Infinity) <= pageSize) return null
  if (props.total !== undefined) {
    return <DataTablePagination table={table} compact />
  }
  // The members endpoint returns just one page, with no total count.
  return (
    <nav
      className='flex flex-wrap items-center justify-end gap-3'
      aria-label={props.label ?? t('Page')}
    >
      {props.label && (
        <span className='text-muted-foreground text-sm'>{props.label}</span>
      )}
      <Button
        variant='outline'
        disabled={props.page <= 1}
        onClick={() => props.onChange(props.page - 1)}
      >
        {t('Previous')}
      </Button>
      <span aria-live='polite'>{props.page}</span>
      <Button
        variant='outline'
        disabled={props.rows < pageSize}
        onClick={() => props.onChange(props.page + 1)}
      >
        {t('Next')}
      </Button>
    </nav>
  )
}

export function OrganizationMetric(props: {
  label: string
  amount: string
  children?: ReactNode
}) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className='text-muted-foreground text-sm'>
          {props.label}
        </CardTitle>
      </CardHeader>
      <CardContent className='flex min-w-0 flex-col gap-2'>
        <span className='text-2xl font-semibold break-all tabular-nums'>
          {props.amount}
        </span>
        {props.children && (
          <div className='text-muted-foreground text-sm'>{props.children}</div>
        )}
      </CardContent>
    </Card>
  )
}

export function KeyStatus(props: { status: number }) {
  const { t } = useTranslation()
  const config = API_KEY_STATUSES[props.status]
  return (
    <StatusBadge
      label={config ? t(config.label) : t('Unknown')}
      variant={config?.variant}
      copyable={false}
    />
  )
}

export function QuotaField(props: {
  value: string
  onChange: (value: string) => void
  error?: string
}) {
  const { t } = useTranslation()
  const { quota } = useOrganizationAmounts()
  return (
    <Field data-invalid={!!props.error}>
      <FieldLabel htmlFor='organization-limit'>
        {t('Spending limit in quota units')}
      </FieldLabel>
      <Input
        id='organization-limit'
        inputMode='numeric'
        value={props.value}
        onChange={(e) => props.onChange(e.target.value)}
        aria-invalid={!!props.error}
        aria-describedby='organization-limit-value'
      />
      <FieldDescription id='organization-limit-value'>
        {/^\d+$/.test(props.value) && Number.isSafeInteger(Number(props.value))
          ? quota(Number(props.value))
          : '—'}
      </FieldDescription>
      <FieldError>{props.error}</FieldError>
    </Field>
  )
}
