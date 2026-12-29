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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { changeInvoice, getBalance, getInvoices } from './api'
import { BalanceCard } from './components/BalanceCard'
import { InvoiceTable } from './components/InvoiceTable'
import { RequestDialog } from './components/RequestDialog'
import { ReviewDialog } from './components/ReviewDialog'
import { useInvoiceCounts } from './hooks/use-invoice-counts'
import { cny } from './lib/invoice'
import type { Invoice, Review } from './types'

type Action =
  | { kind: 'apply'; invoice?: Invoice }
  | { kind: 'withdraw' | Review; invoice: Invoice }

export function Invoices() {
  const userId = useAuthStore((s) => s.auth.user?.id)
  return userId ? (
    <InvoicePage key={userId} userId={userId} admin={false} />
  ) : null
}

export function InvoiceManagement() {
  const userId = useAuthStore((s) => s.auth.user?.id)
  return userId ? <InvoicePage key={userId} userId={userId} admin /> : null
}

function InvoicePage(props: { admin: boolean; userId: number }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const client = useQueryClient()
  const counts = useInvoiceCounts()
  const [action, setAction] = useState<Action>()
  const [status, setStatus] = useState(props.admin ? 'pending' : '')
  const [pagination, setPagination] = useState({ pageIndex: 0, pageSize: 20 })
  const key = ['invoices', props.userId]
  const balance = useQuery({
    queryKey: [...key, 'balance'],
    queryFn: getBalance,
    enabled: !props.admin,
    gcTime: 0,
    meta: { errorToast: false },
  })
  const records = useQuery({
    queryKey: [...key, 'records', props.admin, pagination, status],
    queryFn: () =>
      getInvoices(
        props.admin,
        pagination.pageIndex + 1,
        pagination.pageSize,
        status
      ),
    gcTime: 0,
    meta: { errorToast: false },
  })
  const refresh = () => client.invalidateQueries({ queryKey: key })
  const close = () => setAction(undefined)
  function filter(value: string) {
    setStatus(value)
    setPagination((p) => ({ ...p, pageIndex: 0 }))
  }
  const changes = useMutation({
    mutationFn: changeInvoice,
    retry: false,
    gcTime: 0,
    onSuccess: (_, change) => {
      close()
      if (change.kind === 'apply') filter('pending')
      const messages = {
        apply: t('Invoice request submitted.'),
        withdraw: t('Invoice request withdrawn.'),
        issue: t('Invoice marked as issued.'),
        reject: t('Invoice request returned.'),
        pdf: t('Invoice PDF attached.'),
        download: t('Download started.'),
      }
      toast.success(messages[change.kind])
    },
    // A stale application or a concurrent review must also refresh the displayed allowance.
    onSettled: refresh,
  })
  const busy = changes.isPending
  const dialog = { pending: busy, submit: changes.mutate, close }
  const canApply =
    balance.isSuccess &&
    balance.data.available_cents >= balance.data.minimum_cents
  const refreshing = records.isFetching || balance.isFetching

  return (
    <>
      <SectionPageLayout>
        <SectionPageLayout.Title>
          {props.admin ? t('Invoice management') : t('Invoices')}
        </SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <Button
            size='icon'
            variant='outline'
            aria-label={t('Refresh')}
            onClick={() => void refresh()}
            disabled={refreshing || busy}
          >
            <RefreshCw
              aria-hidden='true'
              className={refreshing ? 'motion-safe:animate-spin' : ''}
            />
          </Button>
          {!props.admin && (
            <Button
              disabled={!canApply || busy}
              onClick={() => setAction({ kind: 'apply' })}
            >
              <Plus aria-hidden='true' />
              {t('Request invoice')}
            </Button>
          )}
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <div className='flex flex-col gap-4'>
            <p className='text-muted-foreground text-sm'>
              {t('Standard electronic VAT invoices are issued by default.')}
            </p>
            {!props.admin && balance.isPending && <LoadingState />}
            {!props.admin && balance.isSuccess && (
              <BalanceCard balance={balance.data} />
            )}
            {!props.admin && balance.isError && (
              <ErrorState
                description={getServerErrorMessage(balance.error)}
                onRetry={() => void balance.refetch()}
              />
            )}
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <h3 className='font-medium'>{t('Invoice requests')}</h3>
              <NativeSelect
                aria-label={t('Request status')}
                value={status}
                onChange={(e) => filter(e.target.value)}
              >
                <NativeSelectOption value=''>
                  {t('All statuses')}
                </NativeSelectOption>
                <NativeSelectOption value='pending'>
                  {props.admin
                    ? t('Pending review ({{total}})', {
                        total: formatNumber(counts.pending, locale),
                      })
                    : t('Pending review')}
                </NativeSelectOption>
                {!props.admin && (
                  <NativeSelectOption value='unconfirmed'>
                    {t('Ready to download ({{total}})', {
                      total: formatNumber(counts.unconfirmed, locale),
                    })}
                  </NativeSelectOption>
                )}
                <NativeSelectOption value='issued'>
                  {t('Issued')}
                </NativeSelectOption>
                <NativeSelectOption value='rejected'>
                  {t('Returned')}
                </NativeSelectOption>
                <NativeSelectOption value='withdrawn'>
                  {t('Withdrawn')}
                </NativeSelectOption>
              </NativeSelect>
            </div>
            {records.isPending && <LoadingState />}
            {records.isError && (
              <ErrorState
                description={getServerErrorMessage(records.error)}
                onRetry={() => void records.refetch()}
              />
            )}
            {records.isSuccess && (
              <InvoiceTable
                rows={records.data.items ?? []}
                total={records.data.total}
                pagination={pagination}
                setPagination={setPagination}
                pending={busy}
                canApply={canApply}
                admin={props.admin}
                act={(kind, invoice) => {
                  if (kind === 'download') changes.mutate({ kind, invoice })
                  else setAction({ kind, invoice })
                }}
              />
            )}
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>
      {action?.kind === 'apply' && balance.data && (
        <RequestDialog
          {...dialog}
          userId={props.userId}
          balance={balance.data}
          previous={action.invoice}
        />
      )}
      {action?.kind === 'withdraw' && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open && !busy) close()
          }}
          title={t('Withdraw this invoice request?')}
          desc={
            <p className='break-all'>
              {action.invoice.title} ·{' '}
              {cny(action.invoice.amount_cents, locale)}
            </p>
          }
          isLoading={busy}
          confirmText={t('Withdraw')}
          destructive
          handleConfirm={() =>
            changes.mutate({ kind: 'withdraw', invoice: action.invoice })
          }
        />
      )}
      {action && action.kind !== 'apply' && action.kind !== 'withdraw' && (
        <ReviewDialog
          {...dialog}
          action={action.kind}
          invoice={action.invoice}
        />
      )}
    </>
  )
}
