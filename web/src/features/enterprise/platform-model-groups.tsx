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
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import type { z } from 'zod'

import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormField,
  FormLabel,
  FormControl,
  FormItem,
} from '@/components/ui/form'
import { Switch } from '@/components/ui/switch'
import { ROLE } from '@/lib/roles'
import { splitPlatform } from '@/lib/site'
import { useAuthStore } from '@/stores/auth-store'

import { useEnterpriseWrite } from './api'
import {
  groupSchema,
  modelGroupsPath,
  splitList,
  type ModelGroup,
} from './lib/platform'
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
            id: 'ratio',
            header: t('Base ratio'),
            cell: (g) => String(g.base_ratio) + '×',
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
  const { saved } = usePlatform()
  const write = useEnterpriseWrite()
  const current = props.group
  const form = useForm({
    resolver: zodResolver(groupSchema),
    defaultValues: {
      name: current?.name ?? '',
      code: current?.code ?? '',
      base_ratio: String(current?.base_ratio ?? 1),
      enabled: current?.enabled ?? false,
      models: current?.models.join('\n') ?? '',
      channel_ids: current?.channel_ids.join(', ') ?? '',
      reason: '',
    },
  })
  const submit = useMutation({
    retry: false,
    mutationFn: (values: z.infer<typeof groupSchema>) =>
      write(
        current ? 'put' : 'post',
        current ? modelGroupsPath + '/' + current.id : modelGroupsPath,
        {
          ...values,
          version: current?.version ?? 0,
          base_ratio: Number(values.base_ratio),
          models: splitList(values.models),
          channel_ids: splitList(values.channel_ids).map(Number),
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
          <PlatformField
            name='base_ratio'
            label={t('Base ratio')}
            input={{ inputMode: 'decimal' }}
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
        <PlatformField
          name='models'
          label={t('Models')}
          multiline
          hint={t('Enter one exact model name per line.')}
        />
        <PlatformField
          name='channel_ids'
          label={t('Channel IDs')}
          hint={t(
            'Separate channel IDs with commas. An empty list blocks all routes.'
          )}
        />
      </WriteDialog>
    </Form>
  )
}
