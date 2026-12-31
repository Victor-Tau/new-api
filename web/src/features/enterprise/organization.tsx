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
import { RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { StatusBadge } from '@/components/status-badge'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { siteURL } from '@/lib/site'

import {
  type LimitType,
  organizationBase,
  useOrganizationAmounts,
  useOrganizationData,
  useOrganizationScope,
} from './lib/organization'
import { OrganizationKeys } from './organization-keys'
import { OrganizationMembers } from './organization-members'
import { OrganizationPrices } from './organization-prices'
import { OrganizationLedger } from './organization-reports'
import { OrganizationData, OrganizationMetric } from './organization-ui'
import { Reconciliation } from './reconciliation'

type Overview = {
  name: string
  status: string
  admin: boolean
  member_id: number
  period: string
  limit_type: LimitType
  limit_quota: number
  used: number
  reserved: number
  remaining: number | null
  available?: number
  wallet?: { organization_id: number; balance: number; reserved: number }
}

function Balances(props: { data: Overview }) {
  const { t } = useTranslation()
  const { quota } = useOrganizationAmounts()
  const overview = props.data
  const manager = overview.admin && overview.wallet
  const periods = {
    monthly: overview.period,
    cumulative: t('Cumulative'),
    unlimited: t('Unlimited'),
  }
  return (
    <div className='flex min-w-0 flex-col gap-5'>
      <div className='grid gap-4 sm:grid-cols-2 xl:grid-cols-4'>
        {manager && (
          <OrganizationMetric
            label={t('Available organization balance')}
            amount={quota(overview.available)}
          >
            {t('Balance')} {quota(manager.balance)} · {t('Reserved')}{' '}
            {quota(manager.reserved)}
          </OrganizationMetric>
        )}
        <OrganizationMetric
          label={t('My remaining limit')}
          amount={
            overview.remaining === null
              ? t('Unlimited')
              : quota(overview.remaining)
          }
        >
          {periods[overview.limit_type]}
          {overview.limit_type !== 'unlimited' &&
            ` · ${quota(overview.limit_quota)}`}
        </OrganizationMetric>
        <OrganizationMetric
          label={t('My net usage')}
          amount={quota(overview.used)}
        />
        <OrganizationMetric
          label={t('My reservations')}
          amount={quota(overview.reserved)}
        />
      </div>
      {overview.status === 'active' && (
        <>
          <div className='flex min-w-0 flex-wrap items-center gap-3 rounded-lg border p-3'>
            <strong>{t('OpenAI Base URL')}</strong>
            <code className='min-w-0 flex-1 break-all'>{siteURL('/v1')}</code>
            <CopyButton
              value={siteURL('/v1')}
              aria-label={t('Copy OpenAI Base URL')}
            />
          </div>
          <h3 className='font-semibold'>{t('My API keys')}</h3>
          <OrganizationKeys summary />
        </>
      )}
    </div>
  )
}

function OrganizationTabs(props: { data: Overview; refresh: () => void }) {
  const { t } = useTranslation()
  const data = props.data
  const active = data.status === 'active'
  const admin = data.admin === true
  const canManage = active && admin && !!data.wallet?.organization_id
  return (
    <section className='flex min-w-0 flex-col gap-4'>
      <header className='flex flex-wrap items-center gap-3'>
        <h2 className='min-w-0 text-lg leading-snug font-semibold tracking-tight wrap-anywhere sm:text-xl'>
          {data.name}
        </h2>
        <StatusBadge
          copyable={false}
          variant={active ? 'success' : 'warning'}
          label={active ? t('Active') : t('Suspended')}
        />
        <Button
          className='ms-auto min-h-11 sm:min-h-9'
          variant='outline'
          size='sm'
          onClick={props.refresh}
        >
          <RefreshCw aria-hidden='true' data-icon='inline-start' />
          {t('Refresh')}
        </Button>
      </header>
      {!active && (
        <Alert>
          <AlertDescription>
            {t(
              'Service is suspended. Billing records remain available in read-only mode.'
            )}
          </AlertDescription>
        </Alert>
      )}
      <Tabs defaultValue='overview' className='min-w-0 gap-5'>
        <TabsList
          className='w-full max-w-full flex-wrap justify-start gap-1 rounded-xl group-data-horizontal/tabs:h-auto sm:w-fit [&_[role=tab]]:min-h-11 [&_[role=tab]]:px-3 sm:[&_[role=tab]]:min-h-9'
          aria-label={t('Organization console')}
        >
          <TabsTrigger value='overview'>{t('Overview')}</TabsTrigger>
          {canManage && (
            <TabsTrigger value='members'>{t('Members')}</TabsTrigger>
          )}
          {active && (
            <TabsTrigger value='models'>{t('Model List')}</TabsTrigger>
          )}
          {active && <TabsTrigger value='keys'>{t('My API keys')}</TabsTrigger>}
          <TabsTrigger value='usage'>{t('Usage')}</TabsTrigger>
          <TabsTrigger value='ledger'>{t('Ledger')}</TabsTrigger>
          {admin && (
            <TabsTrigger value='reconciliation'>
              {t('Reconciliation')}
            </TabsTrigger>
          )}
        </TabsList>
        <TabsContent value='overview'>
          <Balances data={data} />
        </TabsContent>
        {canManage && data.wallet && (
          <TabsContent value='members'>
            <OrganizationMembers organizationID={data.wallet.organization_id} />
          </TabsContent>
        )}
        {active && (
          <TabsContent value='models'>
            <OrganizationPrices />
          </TabsContent>
        )}
        {active && (
          <TabsContent value='keys' className='flex min-w-0 flex-col gap-4'>
            <OrganizationKeys />
          </TabsContent>
        )}
        <TabsContent value='usage'>
          <OrganizationLedger
            path={organizationBase}
            kind='usage'
            admin={admin}
          />
        </TabsContent>
        <TabsContent value='ledger'>
          <OrganizationLedger
            path={organizationBase}
            kind='ledger'
            admin={admin}
          />
        </TabsContent>
        {admin && (
          <TabsContent value='reconciliation'>
            <Reconciliation path={organizationBase} />
          </TabsContent>
        )}
      </Tabs>
    </section>
  )
}

export function OrganizationConsole() {
  const client = useQueryClient()
  const scope = useOrganizationScope()
  const overview = useOrganizationData<Overview>(`${organizationBase}/overview`)
  return (
    <OrganizationData query={overview}>
      {(data) => (
        <OrganizationTabs
          key={`${data.member_id}/${data.status}/${data.admin}`}
          data={data}
          refresh={() => void client.invalidateQueries({ queryKey: scope })}
        />
      )}
    </OrganizationData>
  )
}
