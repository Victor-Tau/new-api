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
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import type { z } from 'zod'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { MultiSelect } from '@/components/multi-select'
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
import {
  SettingsControlGroup,
  SettingsSwitchItem,
  SettingsSwitchContent,
} from '@/features/system-settings/components/settings-form-layout'
import { ROLE } from '@/lib/roles'
import { splitPlatform } from '@/lib/site'
import { useAuthStore } from '@/stores/auth-store'

import { getEnterprise, useEnterpriseWrite } from './api'
import { groupSchema, modelGroupsPath, type ModelGroup } from './lib/platform'
import { ModelGroupCard } from './model-group-card'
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
      <Tabs defaultValue='groups' className='grid min-w-0 gap-4'>
        <div className='flex flex-wrap items-center justify-between gap-3'>
          <h3 className='font-semibold'>{t('Group drafts')}</h3>
          {manageChannels && (
            <Button
              className='min-h-11 sm:min-h-9'
              onClick={() => setDraft('new')}
            >
              <Plus aria-hidden='true' />
              {t('Create model group')}
            </Button>
          )}
        </div>
        <TabsList
          aria-label={t('Group drafts')}
          className='w-full max-w-full rounded-xl group-data-horizontal/tabs:h-auto sm:w-fit'
        >
          <TabsTrigger
            value='groups'
            className='min-h-11 whitespace-normal sm:min-h-9 sm:flex-none sm:px-4 sm:whitespace-nowrap'
          >
            {t('Permission groups')}
          </TabsTrigger>
          <TabsTrigger
            value='models'
            className='min-h-11 whitespace-normal sm:min-h-9 sm:flex-none sm:px-4 sm:whitespace-nowrap'
          >
            {t('Permission matrix')}
          </TabsTrigger>
        </TabsList>
        <TabsContent value='groups' keepMounted className='min-w-0'>
          {props.rows.length === 0 && (
            <EmptyState title={t('No model groups')} />
          )}
          <div className='grid min-w-0 gap-3'>
            {props.rows.map((group) => (
              <ModelGroupCard
                key={group.id}
                group={group}
                edit={manageChannels ? setDraft : undefined}
              />
            ))}
          </div>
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
      channel_ids: current?.channel_ids?.map(String) ?? [],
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
        description={t(
          'Save a draft, then review and publish the global configuration to apply it.'
        )}
        submit={t('Save draft')}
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
        </div>
        <SettingsControlGroup className='space-y-0 divide-y py-0'>
          {(
            [
              ['enabled', t('Enabled')],
              ['retail_default', t('Open to personal users by default')],
              ['public', t('Show to visitors')],
            ] as const
          ).map(([name, label]) => (
            <FormField
              key={name}
              control={form.control}
              name={name}
              render={({ field }) => (
                <SettingsSwitchItem className='min-h-11'>
                  <SettingsSwitchContent>
                    <FormLabel>{label}</FormLabel>
                    {name === 'retail_default' && (
                      <FormDescription>
                        {t(
                          'Applies after publication. Visitor visibility is separate.'
                        )}
                      </FormDescription>
                    )}
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </SettingsSwitchItem>
              )}
            />
          ))}
        </SettingsControlGroup>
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
