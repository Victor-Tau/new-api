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

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout/components/section-page-layout'
import { LoadingState } from '@/components/loading-state'
import { Field, FieldLabel } from '@/components/ui/field'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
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
import {
  getPlatformSections,
  type PlatformSection,
} from './lib/platform-navigation'
import { MemberList } from './member-list'
import { OrganizationPage } from './organization-ui'
import { OrganizationBilling } from './platform-billing'
import { PricingMatrix } from './platform-contracts'
import { usePlatform } from './platform-form'
import { ModelGroups } from './platform-model-groups'
import { Organizations } from './platform-organizations'

export function PlatformConsole(props: { section: PlatformSection }) {
  const { t } = useTranslation()
  const user = useAuthStore((s) => s.auth.user)
  if (!user) return null
  const section = getPlatformSections(t, user).find(
    (item) => item.id === props.section
  )
  if (!section) {
    return (
      <ErrorState
        title={t('You do not have permission to perform this action.')}
      />
    )
  }
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{section.title}</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        <PlatformContent
          key={`${user.id}:${section.id}`}
          section={section.id}
        />
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

function PlatformContent({ section }: { section: PlatformSection }) {
  const { t } = useTranslation()
  const platform = usePlatform()
  const [page, setPage] = useState(1)
  const needSites = section !== 'model-groups'
  const needGroups = section === 'model-groups' || section === 'pricing'
  const sites = useQuery({
    queryKey: [...platform.key, 'sites', page],
    queryFn: () =>
      getEnterprise<Organization[]>(organizationsPath, {
        p: page,
        page_size: pageSize,
      }),
    enabled: needSites,
    gcTime: 0,
  })
  const groups = useQuery({
    queryKey: [...platform.key, 'groups'],
    queryFn: () => getEnterprise<ModelGroup[]>(modelGroupsPath),
    enabled: needGroups,
    gcTime: 0,
  })
  if ((needSites && sites.isError) || (needGroups && groups.isError)) {
    return (
      <ErrorState
        description={getServerErrorMessage(sites.error ?? groups.error)}
        onRetry={() => {
          if (needSites) void sites.refetch()
          if (needGroups) void groups.refetch()
        }}
      />
    )
  }
  if ((needSites && sites.isPending) || (needGroups && groups.isPending)) {
    return <LoadingState />
  }
  const pagination = needSites &&
    sites.data &&
    (page > 1 || sites.data.length === pageSize) && (
      <OrganizationPage
        label={t('Organization list')}
        page={page}
        rows={sites.data.length}
        onChange={setPage}
      />
    )
  if (
    (section === 'billing' || section === 'organization-users') &&
    sites.data
  ) {
    return (
      <div className='grid min-w-0 gap-4'>
        {pagination}
        <SelectedOrganization
          key={page}
          organizations={sites.data}
          section={section}
        />
      </div>
    )
  }
  return (
    <div className='flex min-w-0 flex-col gap-4'>
      {section === 'organizations' && sites.data && (
        <Organizations rows={sites.data} />
      )}
      {section === 'model-groups' && groups.data && (
        <ModelGroups rows={groups.data} />
      )}
      {section === 'pricing' && sites.data && groups.data && (
        <PricingMatrix organizations={sites.data} groups={groups.data} />
      )}
      {pagination}
    </div>
  )
}

function SelectedOrganization(props: {
  organizations: Organization[]
  section: 'billing' | 'organization-users'
}) {
  const { t } = useTranslation()
  const [id, setID] = useState(props.organizations[0]?.id)
  const org = props.organizations.find((row) => row.id === id)
  if (!props.organizations.length) {
    return <EmptyState title={t('No organizations on this page')} />
  }
  return (
    <>
      <Field className='max-w-md'>
        <FieldLabel htmlFor='platform-organization'>
          {t('Organization')}
        </FieldLabel>
        <NativeSelect
          className='w-full'
          id='platform-organization'
          value={org?.id ?? ''}
          onChange={(e) => setID(Number(e.target.value))}
        >
          {!org && (
            <NativeSelectOption value=''>
              {t('Select organization')}
            </NativeSelectOption>
          )}
          {props.organizations.map((row) => (
            <NativeSelectOption key={row.id} value={row.id}>
              {row.name} · /{row.path_key}/
            </NativeSelectOption>
          ))}
        </NativeSelect>
      </Field>
      {org && props.section === 'billing' && (
        <OrganizationBilling key={org.id} org={org} />
      )}
      {org && props.section === 'organization-users' && (
        <MemberList key={org.id} platform organizationID={org.id} />
      )}
    </>
  )
}
