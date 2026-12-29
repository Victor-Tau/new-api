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
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { MultiSelect } from '@/components/multi-select'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'

import { ActivationDialog } from './activation'
import { getEnterprise, useEnterpriseWrite } from './api'
import type { Versions } from './lib/contract'
import {
  adminSchema,
  modelGroupsPath,
  type ModelGroup,
  grantsSchema,
  organizationsPath,
  reasonField,
  siteSegment,
  splitList,
  type Organization,
} from './lib/platform'
import {
  AmountField,
  PlatformField,
  ReasonField,
  usePlatform,
  WriteDialog,
} from './platform-form'

type Selection =
  | { action: 'create' }
  | {
      action: 'replace_admin' | 'addresses' | 'status' | 'admin_grants'
      org: Organization
    }

export function Organizations(props: { rows: Organization[] }) {
  const { t } = useTranslation()
  const { can } = usePlatform()
  const [selection, setSelection] = useState<Selection>()
  const [token, setToken] = useState('')
  const close = () => setSelection(undefined)

  return (
    <div className='grid min-w-0 gap-4'>
      {can('write') && (
        <Button
          className='justify-self-start'
          onClick={() => setSelection({ action: 'create' })}
        >
          {t('Create organization')}
        </Button>
      )}
      <StaticDataTable
        data={props.rows}
        getRowKey={(row) => row.id}
        emptyContent={<EmptyState title={t('No organizations on this page')} />}
        columns={[
          {
            id: 'name',
            header: t('Organization'),
            cell: (org) => (
              <div className='grid gap-1'>
                <strong>{org.name}</strong>
                <code className='text-muted-foreground'>/{org.path_key}/</code>
              </div>
            ),
          },
          {
            id: 'status',
            header: t('Status'),
            cell: (org) =>
              org.status === 'active' ? (
                <Badge variant='secondary'>{t('Active')}</Badge>
              ) : (
                <Badge variant='warning'>{t('Suspended')}</Badge>
              ),
          },
          {
            id: 'admin',
            header: t('Administrator ID'),
            cell: (org) => org.admin_member_id,
          },
          {
            id: 'actions',
            header: t('Actions'),
            cell: (org) => (
              <div className='flex flex-wrap gap-2'>
                <Button
                  size='sm'
                  variant='outline'
                  onClick={() => setSelection({ org, action: 'addresses' })}
                >
                  {t('Site addresses')}
                </Button>
                {can('write') && (
                  <>
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() =>
                        setSelection({ org, action: 'admin_grants' })
                      }
                    >
                      {t('Administrator access')}
                    </Button>
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() =>
                        setSelection({ org, action: 'replace_admin' })
                      }
                    >
                      {t('Replace administrator')}
                    </Button>
                    <Button
                      size='sm'
                      variant={
                        org.status === 'active' ? 'destructive' : 'outline'
                      }
                      onClick={() => setSelection({ org, action: 'status' })}
                    >
                      {org.status === 'active'
                        ? t('Suspend service')
                        : t('Resume service')}
                    </Button>
                  </>
                )}
              </div>
            ),
          },
        ]}
      />
      {selection?.action === 'addresses' && (
        <Dialog
          open
          title={selection.org.name}
          onOpenChange={(open) => {
            if (!open) close()
          }}
        >
          <Addresses org={selection.org} />
        </Dialog>
      )}
      {can('write') && (
        <>
          {(selection?.action === 'create' ||
            selection?.action === 'replace_admin') && (
            <AdministratorForm
              org={'org' in selection ? selection.org : undefined}
              close={close}
              activate={setToken}
            />
          )}
          {selection?.action === 'status' && (
            <ServiceStatus org={selection.org} close={close} />
          )}
          {selection?.action === 'admin_grants' && (
            <AdministratorAccess org={selection.org} close={close} />
          )}
          {token && (
            <ActivationDialog token={token} onClose={() => setToken('')} />
          )}
        </>
      )}
    </div>
  )
}

function Addresses(props: {
  org: Pick<Organization, 'login_url' | 'base_url' | 'root_url'>
}) {
  const { t } = useTranslation()
  const links = [
    [t('Login URL'), props.org.login_url, t('Copy login URL')],
    [t('Site root URL'), props.org.root_url, t('Copy site root URL')],
    [t('OpenAI Base URL'), props.org.base_url, t('Copy OpenAI Base URL')],
  ]
  return (
    <dl className='grid gap-2 rounded-lg border p-3'>
      {links.map(([label, url, copy]) => (
        <div key={label} className='grid gap-1'>
          <dt className='text-muted-foreground text-xs'>{label}</dt>
          <dd className='flex items-center justify-between gap-2'>
            <code className='break-all'>{url}</code>
            <CopyButton value={url} aria-label={copy} />
          </dd>
        </div>
      ))}
    </dl>
  )
}

function Limits(props: { type: string; quota: string }) {
  const { t } = useTranslation()
  return (
    <div className='grid items-start gap-4 sm:grid-cols-2'>
      <PlatformField
        name='limit_type'
        label={t('Limit period')}
        options={[
          ['monthly', t('Monthly')],
          ['cumulative', t('Cumulative')],
          ['unlimited', t('Unlimited')],
        ]}
      />
      {props.type !== 'unlimited' && (
        <AmountField
          name='limit_quota'
          label={t('Administrator limit in quota units')}
          value={props.quota}
        />
      )}
    </div>
  )
}

function AdministratorForm(props: {
  org?: Organization
  close: () => void
  activate: (code: string) => void
}) {
  const { t } = useTranslation()
  const { saved } = usePlatform()
  const write = useEnterpriseWrite()
  const schema = adminSchema(!props.org)
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: {
      username: '',
      display_name: '',
      email: '',
      name: '',
      path_key: '',
      limit_quota: '0',
      limit_type: 'monthly',
      reason: '',
    },
  })
  const [path, type, quota] = useWatch({
    control: form.control,
    name: ['path_key', 'limit_type', 'limit_quota'],
  })
  const key = siteSegment(path)
  const root = window.location.origin + '/' + encodeURIComponent(key) + '/'
  const title = props.org
    ? t('Replace administrator')
    : t('Create organization')
  const submit = useMutation({
    retry: false,
    gcTime: 0,
    mutationFn: async (values: z.infer<typeof schema>) => {
      const admin = {
        username: values.username,
        email: values.email,
        display_name: values.display_name,
        limit_type: values.limit_type,
        limit_quota:
          values.limit_type === 'unlimited' ? 0 : Number(values.limit_quota),
      }
      const command = { admin, reason: values.reason }
      const result = props.org
        ? await write<Organization & { activation_token: string }>(
            'patch',
            organizationsPath + '/' + props.org.id,
            { ...command, action: 'replace_admin' },
            { action: 'replace_admin', organizationID: props.org.id }
          )
        : await write<Organization & { activation_token: string }>(
            'post',
            organizationsPath,
            {
              ...command,
              action: 'create',
              name: values.name,
              path_key: siteSegment(values.path_key),
            },
            { action: 'create', organizationID: 0 }
          )
      // Keep the one-time code outside the query and mutation caches.
      props.activate(result.activation_token)
    },
    onSuccess: () => {
      props.close()
      saved()
    },
  })
  return (
    <Form {...form}>
      <WriteDialog
        title={title}
        submit={title}
        pending={submit.isPending}
        close={props.close}
        destructive={!!props.org}
        description={
          props.org
            ? t(
                'Replacing the administrator of {{name}} immediately disables the previous account.',
                { name: props.org.name }
              )
            : undefined
        }
        onSubmit={form.handleSubmit((values) => submit.mutate(values))}
      >
        {!props.org && (
          <>
            <PlatformField name='name' label={t('Organization name')} />
            <PlatformField
              name='path_key'
              label={t('Site path')}
              input={{ autoCapitalize: 'none', spellCheck: false }}
              hint={t(
                'Use 1–32 Chinese characters, letters, digits or internal hyphens. The site path cannot be changed.'
              )}
            />
            {key && (
              <Addresses
                org={{
                  login_url: root + 'sign-in',
                  root_url: root,
                  base_url: root + 'v1',
                }}
              />
            )}
          </>
        )}
        <PlatformField name='username' label={t('Administrator username')} />
        <div className='grid gap-4 sm:grid-cols-2'>
          <PlatformField
            name='display_name'
            label={t('Display name (optional)')}
          />
          <PlatformField
            name='email'
            label={t('Email (optional)')}
            input={{ type: 'email' }}
          />
        </div>
        <Limits type={type} quota={quota} />
      </WriteDialog>
    </Form>
  )
}

function AdministratorAccess(props: { org: Organization; close: () => void }) {
  const { t } = useTranslation()
  const platform = usePlatform()
  const { saved } = platform
  const write = useEnterpriseWrite()
  const org = props.org
  const contracted = useQuery({
    queryKey: [...platform.key, 'admin-groups', org.id],
    enabled: platform.can('contract_read') && platform.channels,
    gcTime: 0,
    retry: false,
    queryFn: async () => {
      const versions = await getEnterprise<Versions>(
        organizationsPath + '/' + org.id + '/contracts'
      )
      const allowed = new Set(
        versions.current.groups
          .filter((row) => row.enabled)
          .map((row) => row.model_group_id)
      )
      const groups = await getEnterprise<ModelGroup[]>(modelGroupsPath)
      return groups
        .filter((g) => g.enabled && allowed.has(g.id))
        .map((g) => ({ value: String(g.id), label: g.name + ' · #' + g.id }))
    },
  })
  const options = contracted.data
  const form = useForm({
    resolver: zodResolver(grantsSchema),
    defaultValues: {
      limit_type: org.admin_limit_type,
      limit_quota: String(org.admin_limit_quota),
      group_ids: org.admin_group_ids.join(', '),
      reason: '',
    },
  })
  const [type, quota] = useWatch({
    control: form.control,
    name: ['limit_type', 'limit_quota'],
  })
  const submit = useMutation({
    retry: false,
    mutationFn: (values: z.infer<typeof grantsSchema>) =>
      write(
        'patch',
        organizationsPath + '/' + org.id,
        {
          action: 'admin_grants',
          admin_member_id: org.admin_member_id,
          limit_type: values.limit_type,
          limit_quota:
            values.limit_type === 'unlimited' ? 0 : Number(values.limit_quota),
          group_ids: splitList(values.group_ids).map(Number),
          reason: values.reason,
        },
        {
          action: 'admin_grants',
          organizationID: org.id,
          targetID: org.admin_member_id,
        }
      ),
    onSuccess: () => {
      props.close()
      saved()
    },
  })
  return (
    <Form {...form}>
      <WriteDialog
        title={t('Administrator access')}
        description={org.name + ' · #' + org.admin_member_id}
        pending={submit.isPending}
        submit={t('Save')}
        close={props.close}
        onSubmit={form.handleSubmit((values) => submit.mutate(values))}
      >
        {options ? (
          <FormField
            control={form.control}
            name='group_ids'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Model groups')}</FormLabel>
                <FormControl>
                  <MultiSelect
                    options={options}
                    selected={splitList(field.value)}
                    onChange={(values) => field.onChange(values.join(','))}
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        ) : (
          <PlatformField
            name='group_ids'
            label={t('Model group IDs')}
            hint={t(
              'Separate IDs from the active contract with commas. Leave blank to revoke all groups.'
            )}
          />
        )}
        <Limits type={type} quota={quota} />
      </WriteDialog>
    </Form>
  )
}

function ServiceStatus(props: { org: Organization; close: () => void }) {
  const { t } = useTranslation()
  const { saved } = usePlatform()
  const write = useEnterpriseWrite()
  const paused = props.org.status === 'suspended'
  const action = paused ? 'resume' : 'suspend'
  const title = paused ? t('Resume service') : t('Suspend service')
  const form = useForm({
    resolver: zodResolver(z.object({ reason: reasonField })),
    defaultValues: { reason: '' },
  })
  const submit = useMutation({
    retry: false,
    mutationFn: (reason: string) =>
      write(
        'patch',
        organizationsPath + '/' + props.org.id,
        { action, reason },
        { action, organizationID: props.org.id }
      ),
    onSuccess: () => {
      props.close()
      saved()
    },
  })
  return (
    <Form {...form}>
      <ConfirmDialog
        open
        title={title}
        confirmText={title}
        destructive={!paused}
        isLoading={submit.isPending}
        onOpenChange={(open) => {
          if (!open && !submit.isPending) props.close()
        }}
        desc={
          paused
            ? t('Restore service for {{name}}?', { name: props.org.name })
            : t(
                'Block new requests from {{name}}? Reconciliation stays available.',
                { name: props.org.name }
              )
        }
        handleConfirm={() =>
          void form.handleSubmit((values) => submit.mutate(values.reason))()
        }
      >
        <ReasonField />
      </ConfirmDialog>
    </Form>
  )
}
