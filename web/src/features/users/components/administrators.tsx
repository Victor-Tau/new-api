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
import { useMutation, useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { PermissionMatrix } from '@/components/permission-matrix'
import { Button } from '@/components/ui/button'
import { Form, FormField } from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import {
  EnterpriseVerification,
  getEnterprise,
  useEnterpriseWrite,
} from '@/features/enterprise/api'
import { pageSize } from '@/features/enterprise/lib/organization'
import { OrganizationPage } from '@/features/enterprise/organization-ui'
import { PlatformField } from '@/features/enterprise/platform-form'
import {
  type AdminPermissionMatrix,
  type PermissionCatalog,
  normalizeAdminPermissions,
} from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { getPermissionCatalog } from '../api'

const path = '/api/admin/administrators'
type Administrator = {
  id: number
  username: string
  version: number
  status: number
  admin_permissions: AdminPermissionMatrix
}

export function Administrators() {
  const viewer = useAuthStore((s) => s.auth.user)
  if (viewer?.role !== ROLE.SUPER_ADMIN) return null
  return <Directory />
}

function Directory() {
  const { t } = useTranslation()
  const verification = useSecureVerification()
  const [page, setPage] = useState(1)
  const [search, setSearch] = useState('')
  const [keyword, setKeyword] = useState('')
  const [status, setStatus] = useState('')
  const [editing, setEditing] = useState<Administrator | 'invite'>()
  const list = useQuery({
    queryKey: ['administrators', page, keyword, status],
    queryFn: () =>
      getEnterprise<{ items: Administrator[]; total: number }>(path, {
        p: page,
        page_size: pageSize,
        keyword,
        status,
      }),
    gcTime: 0,
  })
  const catalog = useQuery({
    queryKey: ['administrator-permissions'],
    queryFn: getPermissionCatalog,
  })
  return (
    <SectionPageLayout stackActionsOnMobile>
      <SectionPageLayout.Title>
        {t('Platform administrators')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Button onClick={() => setEditing('invite')} disabled={!catalog.data}>
          {t('Invite administrator')}
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='space-y-3'>
          <form
            className='flex flex-wrap items-center gap-2'
            onSubmit={(event) => {
              event.preventDefault()
              setKeyword(search.trim())
              setPage(1)
            }}
          >
            <Input
              className='max-w-sm min-w-32 flex-1'
              type='search'
              value={search}
              maxLength={20}
              placeholder={t('Administrator username')}
              aria-label={t('Administrator username')}
              onChange={(event) => setSearch(event.target.value)}
            />
            <Button type='submit' variant='outline'>
              {t('Search')}
            </Button>
            <NativeSelect
              value={status}
              aria-label={t('Status')}
              onChange={(event) => {
                setStatus(event.target.value)
                setPage(1)
              }}
            >
              <NativeSelectOption value=''>
                {t('All statuses')}
              </NativeSelectOption>
              <NativeSelectOption value='1'>{t('Enabled')}</NativeSelectOption>
              <NativeSelectOption value='2'>{t('Disabled')}</NativeSelectOption>
            </NativeSelect>
          </form>
          {(list.isPending || catalog.isPending) && <LoadingState />}
          {(list.isError || catalog.isError) && (
            <ErrorState
              onRetry={() => {
                void list.refetch()
                void catalog.refetch()
              }}
            />
          )}
          {list.data && catalog.data && (
            <>
              <StaticDataTable
                data={list.data.items}
                getRowKey={(item) => item.id}
                emptyContent={<EmptyState title={t('No results found.')} />}
                columns={[
                  {
                    id: 'username',
                    header: t('Username'),
                    cell: (item) => item.username,
                  },
                  {
                    id: 'status',
                    header: t('Status'),
                    cell: (item) =>
                      item.status === 1 ? t('Enabled') : t('Disabled'),
                  },
                  {
                    id: 'actions',
                    header: t('Actions'),
                    className: 'text-end',
                    cell: (item) => (
                      <Button
                        size='sm'
                        variant='outline'
                        onClick={() => setEditing(item)}
                      >
                        {t('Administrator access')}
                      </Button>
                    ),
                  },
                ]}
              />
              <OrganizationPage
                page={page}
                total={list.data.total}
                rows={list.data.items.length}
                onChange={setPage}
              />
            </>
          )}
          <p className='text-muted-foreground text-sm'>
            {t(
              'Administrators can recover access or renew an expired invitation with Forgot password on the platform sign-in page.'
            )}
          </p>
        </div>
        {editing && catalog.data && (
          <EnterpriseVerification value={verification.requestVerification}>
            <AdministratorEditor
              operator={editing === 'invite' ? undefined : editing}
              catalog={catalog.data}
              verificationActive={verification.isActive}
              close={() => setEditing(undefined)}
              onSaved={() => {
                setEditing(undefined)
                void list.refetch()
              }}
            />
          </EnterpriseVerification>
        )}
        <SecureVerificationDialog {...verification.dialogProps} />
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

function AdministratorEditor(props: {
  verificationActive: boolean
  operator?: Administrator
  catalog: PermissionCatalog
  close: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const write = useEnterpriseWrite()
  const existing = props.operator
  const schema = z.object({
    username: existing
      ? z.string()
      : z.string().trim().min(1, t('Required')).max(20),
    email: existing
      ? z.string()
      : z
          .string()
          .trim()
          .email(t('Please enter a valid email address'))
          .max(50),
    status: z.enum(['1', '2']),
    admin_permissions: z.record(z.string(), z.record(z.string(), z.boolean())),
  })
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: {
      username: existing?.username ?? '',
      email: '',
      status: existing?.status === 2 ? '2' : '1',
      admin_permissions: normalizeAdminPermissions(
        existing?.admin_permissions,
        props.catalog
      ),
    },
  })
  const save = useMutation({
    retry: false,
    gcTime: 0,
    mutationFn: (values: z.infer<typeof schema>) =>
      existing
        ? write(
            'patch',
            `${path}/${existing.id}`,
            {
              status: Number(values.status),
              expected_version: existing.version,
              admin_permissions: values.admin_permissions,
            },
            {
              action: 'update_operator',
              organizationID: 0,
              targetID: existing.id,
            }
          )
        : write(
            'post',
            path,
            {
              username: values.username,
              email: values.email,
              admin_permissions: values.admin_permissions,
            },
            { action: 'invite_operator', organizationID: 0 }
          ),
    onSuccess: () => {
      toast.success(t('Changes saved'))
      props.onSaved()
    },
  })
  return (
    <Dialog
      open={!props.verificationActive}
      title={existing?.username ?? t('Invite administrator')}
      description={
        existing
          ? t('Admin Permissions')
          : t(
              'The administrator will receive a link to set a password and must enroll a second factor.'
            )
      }
      onOpenChange={(open) => {
        if (!open && !save.isPending) props.close()
      }}
    >
      <Form {...form}>
        <form
          className='space-y-4'
          onSubmit={form.handleSubmit((values) => save.mutate(values))}
        >
          {existing ? (
            <PlatformField
              name='status'
              label={t('Status')}
              options={[
                ['1', t('Enabled')],
                ['2', t('Disabled')],
              ]}
            />
          ) : (
            <>
              <PlatformField
                name='username'
                label={t('Username')}
                input={{ maxLength: 20, autoComplete: 'off' }}
              />
              <PlatformField
                name='email'
                label={t('Email')}
                input={{ type: 'email', maxLength: 50, autoComplete: 'off' }}
              />
            </>
          )}
          <FormField
            control={form.control}
            name='admin_permissions'
            render={({ field }) => (
              <PermissionMatrix
                resources={props.catalog.resources}
                value={field.value}
                onChange={field.onChange}
                disabled={save.isPending}
              />
            )}
          />
          <Button type='submit' disabled={save.isPending}>
            {t('Save changes')}
          </Button>
        </form>
      </Form>
    </Dialog>
  )
}
