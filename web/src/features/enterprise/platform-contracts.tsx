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

import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { Form } from '@/components/ui/form'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import { getEnterprise, useEnterpriseWrite } from './api'
import {
  contractDraft,
  contractDefaults,
  contractSchema,
  type ContractView,
  type Versions,
  type ContractForm,
} from './lib/contract'
import {
  organizationsPath,
  type Organization,
  type ModelGroup,
} from './lib/platform'
import { OrganizationData } from './organization-ui'
import { PlatformField, ReasonField, usePlatform } from './platform-form'
import { ContractSummary, useCellLabel } from './platform-quote'

type Row = { org: Organization } & Versions

export function PricingMatrix(props: {
  organizations: Organization[]
  groups: ModelGroup[]
}) {
  const { t } = useTranslation()
  const { key } = usePlatform()
  const label = useCellLabel()
  const [cell, setCell] = useState<{ row: Row; index: number }>()
  const query = useQuery({
    queryKey: [
      ...key,
      'contracts',
      props.organizations.map((o) => o.id),
      props.groups.map((g) => [g.id, g.version]),
    ],
    gcTime: 0,
    retry: false,
    queryFn: async ({ signal }) => {
      const rows: Row[] = []
      for (const org of props.organizations) {
        if (signal.aborted) break
        const data = await getEnterprise<Versions>(
          organizationsPath + '/' + org.id + '/contracts'
        )
        rows.push({ org, ...data })
      }
      return rows
    },
  })
  if (!props.groups.length) return <EmptyState title={t('No model groups')} />
  return (
    <OrganizationData query={query}>
      {(rows) => (
        <div className='grid min-w-0 gap-3'>
          <p className='text-muted-foreground'>
            {t(
              'Current contracts are shown. Select a cell to review prices and prepare a new version for that organization.'
            )}
          </p>
          <StaticDataTable
            data={rows}
            getRowKey={(row) => row.org.id}
            emptyContent={t('No organizations on this page')}
            columns={[
              {
                id: 'org',
                header: t('Organization'),
                cell: (row) => (
                  <div className='grid gap-1'>
                    <strong>{row.org.name}</strong>
                    <code>/{row.org.path_key}/</code>
                    <span className='text-muted-foreground'>
                      {row.current.contract.version
                        ? 'v' + row.current.contract.version
                        : t('No active contract')}
                    </span>
                  </div>
                ),
              },
              ...props.groups.map((group, index) => ({
                id: group.code + '-' + group.id,
                header: (
                  <span>
                    {group.name} · #{group.id}
                  </span>
                ),
                cell: (row: Row) => {
                  const text = label(row.current, group)
                  return (
                    <Button
                      variant='outline'
                      onClick={() => setCell({ row, index })}
                      aria-label={[row.org.name, group.name, text].join(' · ')}
                    >
                      {text}
                    </Button>
                  )
                },
              })),
            ]}
          />
          {cell && (
            <ContractEditor
              row={cell.row}
              index={cell.index}
              groups={props.groups}
              close={() => setCell(undefined)}
            />
          )}
        </div>
      )}
    </OrganizationData>
  )
}

function PricingField(props: { path: string; name: string; hint?: string }) {
  const { t } = useTranslation()
  const mode = useWatch({ name: props.path + '.mode' })
  return (
    <div className='grid items-start gap-3 sm:grid-cols-2'>
      <PlatformField
        name={props.path + '.mode'}
        label={props.name}
        hint={props.hint}
        options={[
          ['disabled', t('Disabled')],
          ['inherit', t('Inherit')],
          ['custom', t('Custom ratio')],
        ]}
      />
      {mode === 'custom' && (
        <PlatformField
          name={props.path + '.ratio'}
          label={t('Ratio for {{name}}', { name: props.name })}
          input={{ inputMode: 'decimal' }}
        />
      )}
    </div>
  )
}

function Terms(props: { group: ModelGroup; index: number }) {
  const { t } = useTranslation()
  const path = 'groups.' + props.index
  const mode = useWatch({ name: path + '.mode' })
  if (!props.group.enabled)
    return <Badge variant='warning'>{t('Model group disabled')}</Badge>
  return (
    <>
      <PricingField
        name={t('Group access')}
        path={path}
        hint={t('Base ratio') + ' · ' + props.group.base_ratio + '×'}
      />
      {mode !== 'disabled' && (
        <>
          <PlatformField
            name={path + '.position'}
            label={t('Auto order')}
            input={{ inputMode: 'numeric' }}
          />
          {!!props.group.models.length && (
            <div className='grid gap-3 rounded-lg border p-3'>
              <strong>{t('Model exceptions')}</strong>
              <p className='text-muted-foreground text-sm'>
                {t(
                  'An override replaces the group ratio. An explicit zero makes the model free.'
                )}
              </p>
              {props.group.models.map((model, j) => (
                <PricingField
                  key={model}
                  name={model}
                  path={path + '.exceptions.' + j}
                />
              ))}
            </div>
          )}
        </>
      )}
    </>
  )
}

type Draft = ReturnType<typeof contractDraft>
function ContractEditor(props: {
  row: Row
  groups: ModelGroup[]
  index: number
  close: () => void
}) {
  const { t } = useTranslation()
  const { saved, can } = usePlatform()
  const write = useEnterpriseWrite()
  const [index, setIndex] = useState(props.index)
  const [approval, setApproval] = useState<{
    body: Draft
    view: ContractView
  }>()
  const row = props.row
  const form = useForm<ContractForm>({
    resolver: zodResolver(contractSchema),
    defaultValues: contractDefaults(props.groups, row.latest),
  })
  const path = organizationsPath + '/' + row.org.id + '/contracts/'
  const preview = useMutation({
    mutationFn: (body: Draft) =>
      write<ContractView>('post', path + 'preview', body),
    retry: false,
    onSuccess: (view, body) => setApproval({ body, view }),
  })
  const publish = useMutation({
    mutationFn: (body: Draft & { preview_hash: string }) =>
      write('post', path + 'publish', body, {
        organizationID: row.org.id,
        action: 'publish_contract',
      }),
    retry: false,
    onSuccess: () => {
      props.close()
      saved()
    },
    onSettled: (_, error) => {
      if (error) setApproval(undefined)
    },
  })
  const pending = preview.isPending || publish.isPending
  const validate = (send: boolean) =>
    form.handleSubmit(
      (values) => {
        if (pending) return
        const body = contractDraft(values, row.latest.contract.version)
        if (
          send &&
          can('contract_publish') &&
          approval?.view.preview_hash &&
          JSON.stringify(approval.body) === JSON.stringify(body)
        ) {
          publish.mutate({ ...body, preview_hash: approval.view.preview_hash })
          return
        }
        setApproval(undefined)
        preview.mutate(body)
      },
      (errors) => {
        setApproval(undefined)
        const first = errors.groups?.findIndex?.(Boolean)
        if (first !== undefined && first >= 0) setIndex(first)
      }
    )
  return (
    <Dialog
      open
      title={row.org.name + ' · /' + row.org.path_key + '/'}
      contentClassName='sm:max-w-4xl'
      description={t('New contract based on version {{version}}', {
        version: row.latest.contract.version,
      })}
      onOpenChange={(open) => {
        if (!open && !pending) props.close()
      }}
    >
      <Form {...form}>
        <form
          noValidate
          onSubmit={validate(false)}
          onChange={() => setApproval(undefined)}
        >
          <fieldset disabled={pending} className='grid min-w-0 gap-4'>
            <div className='grid items-start gap-4 sm:grid-cols-3'>
              <PlatformField
                name='mode'
                label={t('Pricing mode')}
                options={[
                  ['floating', t('Floating price')],
                  ['locked', t('Locked price')],
                ]}
              />
              <PlatformField
                name='effective_at'
                label={t('Effective from')}
                input={{ type: 'datetime-local', step: 1 }}
              />
              <PlatformField
                name='expires_at'
                label={t('Expires at')}
                input={{ type: 'datetime-local', step: 1 }}
              />
            </div>
            <p className='text-muted-foreground text-sm'>
              {t(
                'Times use your local time zone. The end time is exclusive and contracts cannot overlap.'
              )}
            </p>
            <Field>
              <FieldLabel htmlFor='draft-group'>{t('Model group')}</FieldLabel>
              <NativeSelect
                className='w-full'
                id='draft-group'
                value={index}
                onChange={(event) => setIndex(Number(event.target.value))}
              >
                {props.groups.map((g, i) => (
                  <NativeSelectOption key={g.id} value={i}>
                    {g.name} · #{g.id}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </Field>
            <Terms key={index} group={props.groups[index]} index={index} />
            <ReasonField />
            {!approval && row.current.contract.version > 0 && (
              <details>
                <summary className='cursor-pointer text-sm'>
                  {t('Current prices')}
                </summary>
                <ContractSummary groups={props.groups} view={row.current} />
              </details>
            )}
            {approval && (
              <ContractSummary
                groups={props.groups}
                view={approval.view}
                preview
              />
            )}
            <div className='flex flex-wrap justify-end gap-2'>
              <Button variant='outline' type='button' onClick={props.close}>
                {t('Cancel')}
              </Button>
              <Button type='submit' variant='secondary' disabled={pending}>
                {t('Preview changes')}
              </Button>
              {approval?.view.preview_hash && can('contract_publish') && (
                <Button
                  type='button'
                  disabled={pending}
                  onClick={() => void validate(true)()}
                >
                  {t('Publish contract')}
                </Button>
              )}
            </div>
          </fieldset>
        </form>
      </Form>
    </Dialog>
  )
}
