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
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getEnterprise } from './api'
import { pageSize } from './lib/organization'
import {
  organizationsPath,
  modelGroupsPath,
  type Organization,
  type ModelGroup,
} from './lib/platform'
import { OrganizationPage } from './organization-ui'
import { Billing } from './platform-billing'
import { PricingMatrix } from './platform-contracts'
import { usePlatform } from './platform-form'
import { ModelGroups } from './platform-model-groups'
import { Organizations } from './platform-organizations'

export function PlatformConsole() {
  const user = useAuthStore((s) => s.auth.user)
  return user ? <PlatformTabs key={user.id} /> : null
}

function PlatformTabs() {
  const { t } = useTranslation()
  const platform = usePlatform()
  const read = platform.can('read')
  const pricing = read && platform.channels && platform.can('contract_read')
  const billing =
    read &&
    ['credit', 'reverse', 'refund', 'reconcile', 'billing_read'].some(
      platform.can
    )
  const [page, setPage] = useState(1)
  const [tab, setTab] = useState(read ? 'organizations' : 'groups')
  const sites = useQuery({
    queryKey: [...platform.key, 'sites', page],
    queryFn: () =>
      getEnterprise<Organization[]>(organizationsPath, {
        p: page,
        page_size: pageSize,
      }),
    enabled: read && tab !== 'groups',
    gcTime: 0,
  })
  const groups = useQuery({
    queryKey: [...platform.key, 'groups'],
    queryFn: () => getEnterprise<ModelGroup[]>(modelGroupsPath),
    enabled: platform.channels && (tab === 'groups' || tab === 'pricing'),
    gcTime: 0,
  })
  const needSites = read && tab !== 'groups'
  const needGroups =
    platform.channels && (tab === 'groups' || tab === 'pricing')
  const failed = (needSites && sites.isError) || (needGroups && groups.isError)
  const pending =
    (needSites && sites.isPending) || (needGroups && groups.isPending)

  if (!read && !platform.channels)
    return (
      <ErrorState
        title={t('You do not have permission to perform this action.')}
      />
    )
  return (
    <Tabs
      value={tab}
      onValueChange={(next) => setTab(String(next))}
      className='min-w-0 gap-4'
    >
      <div className='min-w-0 overflow-x-auto border-b'>
        <TabsList variant='line' aria-label={t('Platform administration')}>
          {read && (
            <TabsTrigger value='organizations'>
              {t('Organizations')}
            </TabsTrigger>
          )}
          {platform.channels && (
            <TabsTrigger value='groups'>{t('Model groups')}</TabsTrigger>
          )}
          {pricing && (
            <TabsTrigger value='pricing'>{t('Pricing matrix')}</TabsTrigger>
          )}
          {billing && <TabsTrigger value='billing'>{t('Billing')}</TabsTrigger>}
        </TabsList>
      </div>
      {failed && (
        <ErrorState
          description={getServerErrorMessage(sites.error ?? groups.error)}
          onRetry={() => {
            if (needSites) void sites.refetch()
            if (needGroups) void groups.refetch()
          }}
        />
      )}
      {pending && !failed && <LoadingState />}
      {!pending && !failed && (
        <>
          {read && sites.data && (
            <TabsContent value='organizations'>
              <Organizations rows={sites.data} />
            </TabsContent>
          )}
          {platform.channels && groups.data && (
            <TabsContent value='groups'>
              <ModelGroups rows={groups.data} />
            </TabsContent>
          )}
          {pricing && sites.data && groups.data && (
            <TabsContent value='pricing'>
              <PricingMatrix organizations={sites.data} groups={groups.data} />
            </TabsContent>
          )}
          {billing && sites.data && (
            <TabsContent value='billing'>
              <Billing key={page} organizations={sites.data} />
            </TabsContent>
          )}
          {needSites &&
            sites.data &&
            (page > 1 || sites.data.length === pageSize) && (
              <OrganizationPage
                page={page}
                rows={sites.data.length}
                onChange={setPage}
              />
            )}
        </>
      )}
    </Tabs>
  )
}
