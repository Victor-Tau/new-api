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
import type { z } from 'zod'

import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { MultiSelect } from '@/components/multi-select'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormField,
  FormLabel,
  FormMessage,
  FormDescription,
  FormControl,
  FormItem,
} from '@/components/ui/form'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs'
import { ROLE } from '@/lib/roles'
import { splitPlatform } from '@/lib/site'
import { useAuthStore } from '@/stores/auth-store'

import { getEnterprise, useEnterpriseWrite } from './api'
import { groupSchema, modelGroupsPath, type ModelGroup } from './lib/platform'
import { PermissionMatrix } from './permission-matrix'
import { PlatformField, usePlatform, WriteDialog } from './platform-form'
import { PlatformPublication } from './platform-publication'

export function ModelGroups(props: { rows: ModelGroup[] }) {
  const { t } = useTranslation()
  const root = useAuthStore((s) => s.auth.user?.role === ROLE.SUPER_ADMIN)
  const { manageChannels } = usePlatform()
  const [draft, setDraft] = useState<ModelGroup | 'new'>()
  return (
    <div className='grid min-w-0 gap-4'>
      {root && splitPlatform && <PlatformPublication />}
      {manageChannels && (
        <Button className='justify-self-start' onClick={() => setDraft('new')}>
          {t('Create model group')}
        </Button>
      )}
      <Tabs defaultValue='groups' className='grid min-w-0 gap-4'>
        <TabsList className='rounded-xl'>
          <TabsTrigger value='groups'>{t('Permission groups')}</TabsTrigger>
          <TabsTrigger value='models'>{t('Permission matrix')}</TabsTrigger>
        </TabsList>
        <TabsContent value='groups' className='min-w-0'>
          <StaticDataTable
            data={props.rows}
            getRowKey={(g) => g.id}
            emptyContent={<EmptyState title={t('No model groups')} />}
            columns={[
              { id: 'id', header: t('ID'), cell: (g) => g.id },
              {
                id: 'group',
                header: t('Model group'),
                cell: (g) => (
                  <div className='grid gap-1'>
                    <strong>{g.name}</strong>
                    <code>{g.code}</code>
                    {g.retail_default && (
                      <Badge variant='outline'>{t('Open by default')}</Badge>
                    )}
                    {g.public && (
                      <Badge variant='outline'>{t('Show to visitors')}</Badge>
                    )}
                  </div>
                ),
              },
              {
                id: 'status',
                header: t('Status'),
                cell: (g) => (
                  <Badge variant={g.enabled ? 'secondary' : 'outline'}>
                    {g.enabled ? t('Enabled') : t('Disabled')}
                  </Badge>
                ),
              },
              {
                id: 'vendor',
                header: t('Vendor'),
                cell: (g) =>
                  g.vendor_name ?? (g.vendor_id ? `#${g.vendor_id}` : '—'),
              },
              {
                id: 'models',
                header: t('Models'),
                cellClassName: 'max-w-xs',
                cell: (g) => g.models.join(', ') || '—',
              },
              {
                id: 'channels',
                header: t('Channel IDs'),
                cellClassName: 'max-w-xs',
                cell: (g) => g.channel_ids.join(', ') || '—',
              },
              {
                id: 'edit',
                header: t('Version'),
                cell: (g) => (
                  <div className='flex items-center gap-2'>
                    v{g.version}{' '}
                    {manageChannels && (
                      <Button
                        variant='outline'
                        size='sm'
                        onClick={() => setDraft(g)}
                      >
                        {t('Edit')}
                      </Button>
                    )}
                  </div>
                ),
              },
            ]}
          />
        </TabsContent>
        <TabsContent value='models' className='min-w-0'>
          <PermissionMatrix
            groups={props.rows}
            edit={manageChannels ? setDraft : undefined}
          />
        </TabsContent>
      </Tabs>
      {manageChannels && draft && (
        <GroupEditor
          group={draft === 'new' ? undefined : draft}
          close={() => setDraft(undefined)}
        />
      )}
    </div>
  )
}

function GroupEditor(props: { group?: ModelGroup; close: () => void }) {
  const { t } = useTranslation()
  const { saved, key } = usePlatform()
  const choices = useQuery({
    queryKey: [...key, 'permission-choices'],
    queryFn: () =>
      getEnterprise<{ id: number; name: string; models: string[] }[]>(
        `${modelGroupsPath}/choices`
      ),
    gcTime: 0,
  })
  const channels = useQuery({
    queryKey: [...key, 'permission-channels'],
    queryFn: () =>
      getEnterprise<{ id: number; name: string }[]>(
        `${modelGroupsPath}/channels`
      ),
    gcTime: 0,
  })
  const write = useEnterpriseWrite()
  const current = props.group
  const legacy = current && !current.vendor_id ? current : undefined
  const allowlistHint = legacy
    ? t(
        'Select at least one model to migrate this group. Only existing models from the chosen vendor are preselected.'
      )
    : t('Leave empty to include all models from this vendor.')
  const form = useForm({
    resolver: zodResolver(
      groupSchema.refine((values) => !legacy || values.whitelist.length > 0, {
        path: ['whitelist'],
        message: t('Select at least one target model'),
      })
    ),
    defaultValues: {
      name: current?.name ?? '',
      code: current?.code ?? '',
      vendor_id: current?.vendor_id ? String(current.vendor_id) : '',
      public: current?.public ?? false,
      whitelist: current?.whitelist ?? [],
      blacklist: current?.blacklist ?? [],
      enabled: current?.enabled ?? false,
      retail_default: current?.retail_default ?? false,
      channel_ids: current?.channel_ids.map(String) ?? [],
      reason: '',
    },
  })
  const vendorID = useWatch({ control: form.control, name: 'vendor_id' })
  const selectedVendor = choices.data?.find((v) => String(v.id) === vendorID)
  const options =
    selectedVendor?.models.map((name) => ({ label: name, value: name })) ?? []
  const submit = useMutation({
    retry: false,
    mutationFn: (values: z.infer<typeof groupSchema>) =>
      write(
        current ? 'put' : 'post',
        current ? `${modelGroupsPath}/${current.id}` : modelGroupsPath,
        {
          ...values,
          version: current?.version ?? 0,
          vendor_id: Number(values.vendor_id),
          channel_ids: values.channel_ids.map(Number),
        },
        { action: 'model_group', organizationID: 0, targetID: current?.id ?? 0 }
      ),
    onSuccess: () => {
      props.close()
      saved()
    },
  })
  return (
    <Form {...form}>
      <WriteDialog
        title={current ? t('Edit model group') : t('Create model group')}
        submit={t('Save')}
        close={props.close}
        pending={submit.isPending}
        onSubmit={form.handleSubmit((values) => submit.mutate(values))}
      >
        <div className='grid items-start gap-4 sm:grid-cols-2'>
          <PlatformField
            name='code'
            label={t('Group code')}
            input={{ readOnly: !!current }}
          />
          <PlatformField name='name' label={t('Display name')} />
          <FormField
            control={form.control}
            name='retail_default'
            render={({ field }) => (
              <FormItem className='bg-muted/50 col-span-full flex items-center justify-between gap-4 rounded-xl p-3'>
                <div className='grid gap-1'>
                  <FormLabel>
                    {t('Open to personal users by default')}
                  </FormLabel>
                  <FormDescription>
                    {t(
                      'Applies after publication. Visitor visibility is separate.'
                    )}
                  </FormDescription>
                </div>
                <FormControl>
                  <Switch
                    checked={field.value}
                    onCheckedChange={field.onChange}
                  />
                </FormControl>
              </FormItem>
            )}
          />
          <FormField
            control={form.control}
            name='public'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Show to visitors')}</FormLabel>
                <FormControl>
                  <Switch
                    checked={field.value}
                    onCheckedChange={field.onChange}
                  />
                </FormControl>
              </FormItem>
            )}
          />
          <FormField
            control={form.control}
            name='enabled'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Enabled')}</FormLabel>
                <FormControl>
                  <Switch
                    checked={field.value}
                    onCheckedChange={field.onChange}
                  />
                </FormControl>
              </FormItem>
            )}
          />
        </div>
        {choices.isPending && <LoadingState />}
        {choices.isError && (
          <ErrorState onRetry={() => void choices.refetch()} />
        )}
        <FormField
          control={form.control}
          name='vendor_id'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Vendor')}</FormLabel>
              <FormControl>
                <NativeSelect
                  {...field}
                  disabled={!choices.data}
                  onChange={(e) => {
                    const chosen = choices.data?.find(
                      (v) => String(v.id) === e.target.value
                    )
                    const names = new Set(chosen?.models)
                    field.onChange(e)
                    form.setValue(
                      'whitelist',
                      legacy?.models.filter((model) => names.has(model)) ?? [],
                      { shouldValidate: form.formState.isSubmitted }
                    )
                    form.setValue('blacklist', [])
                  }}
                >
                  <NativeSelectOption value=''>
                    {t('Select a vendor')}
                  </NativeSelectOption>
                  {choices.data?.map((v) => (
                    <NativeSelectOption key={v.id} value={String(v.id)}>
                      {v.name}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
        {(['whitelist', 'blacklist'] as const).map((name) => (
          <FormField
            key={name}
            control={form.control}
            name={name}
            render={({ field }) => (
              <FormItem>
                <FormLabel>
                  {name === 'whitelist'
                    ? t('Model allowlist')
                    : t('Model blocklist')}
                </FormLabel>
                <FormControl>
                  <MultiSelect
                    disabled={!selectedVendor}
                    options={options}
                    selected={field.value}
                    onChange={field.onChange}
                    allowCreate={false}
                  />
                </FormControl>
                <FormDescription>
                  {name === 'whitelist'
                    ? allowlistHint
                    : t(
                        'Excluded models are removed after applying the allowlist.'
                      )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
        ))}
        <FormField
          control={form.control}
          name='channel_ids'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Channels')}</FormLabel>
              <FormControl>
                <MultiSelect
                  disabled={!channels.data}
                  allowCreate={false}
                  options={(channels.data ?? []).map((c) => ({
                    label: `#${c.id} · ${c.name}`,
                    value: String(c.id),
                  }))}
                  selected={field.value}
                  onChange={field.onChange}
                  placeholder={t('Search by channel name or ID')}
                />
              </FormControl>
              <FormDescription>
                {t('An empty list blocks all routes for this group.')}
              </FormDescription>
              {channels.isError && (
                <ErrorState onRetry={() => void channels.refetch()} />
              )}
              <FormMessage />
            </FormItem>
          )}
        />
      </WriteDialog>
    </Form>
  )
}
