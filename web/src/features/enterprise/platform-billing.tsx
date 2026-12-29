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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import type { z } from 'zod'

import { EmptyState } from '@/components/empty-state'
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { Form } from '@/components/ui/form'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs'

import { useEnterpriseWrite } from './api'
import { useOrganizationScope } from './lib/organization'
import {
  organizationsPath,
  adjustmentSchema,
  type Adjustment,
  type Organization,
} from './lib/platform'
import { OrganizationLedger } from './organization-reports'
import {
  AmountField,
  PlatformField,
  usePlatform,
  WriteDialog,
} from './platform-form'
import { Reconciliation } from './reconciliation'

export function Billing(props: { organizations: Organization[] }) {
  const { t } = useTranslation()
  const [id, setID] = useState(props.organizations[0]?.id)
  const org = props.organizations.find((row) => row.id === id)
  if (!props.organizations.length)
    return <EmptyState title={t('No organizations on this page')} />
  return (
    <div className='grid min-w-0 gap-4'>
      <Field className='max-w-md'>
        <FieldLabel htmlFor='billing-organization'>
          {t('Organization')}
        </FieldLabel>
        <NativeSelect
          className='w-full'
          id='billing-organization'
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
      {org && <OrganizationBilling key={org.id} org={org} />}
    </div>
  )
}

function OrganizationBilling(props: { org: Organization }) {
  const { t } = useTranslation()
  const { can } = usePlatform()
  const [action, setAction] = useState<Adjustment>()
  const labels = {
    credit: t('Credit wallet'),
    reverse: t('Reverse credit'),
    refund: t('Refund usage'),
  }
  const path = organizationsPath + '/' + props.org.id
  const reconcile = can('reconcile')
  const reports = can('billing_read')
  return (
    <>
      <div className='flex flex-wrap gap-2'>
        {(['credit', 'reverse', 'refund'] as const).map(
          (kind) =>
            can(kind) && (
              <Button
                key={kind}
                variant={kind === 'credit' ? 'default' : 'outline'}
                onClick={() => setAction(kind)}
              >
                {labels[kind]}
              </Button>
            )
        )}
      </div>
      {action && can(action) && (
        <AdjustmentForm
          org={props.org}
          path={path}
          action={action}
          label={labels[action]}
          close={() => setAction(undefined)}
        />
      )}
      {(reconcile || reports) && (
        <Tabs
          className='min-w-0 gap-4'
          defaultValue={reconcile ? 'reconciliation' : 'ledger'}
        >
          <div className='overflow-x-auto'>
            <TabsList aria-label={t('Billing reports')}>
              {reconcile && (
                <TabsTrigger value='reconciliation'>
                  {t('Reconciliation')}
                </TabsTrigger>
              )}
              {reports && (
                <TabsTrigger value='ledger'>{t('Ledger')}</TabsTrigger>
              )}
              {reports && <TabsTrigger value='usage'>{t('Usage')}</TabsTrigger>}
            </TabsList>
          </div>
          {reconcile && (
            <TabsContent value='reconciliation'>
              <Reconciliation path={path} />
            </TabsContent>
          )}
          {reports && (
            <TabsContent value='ledger'>
              <OrganizationLedger path={path} kind='ledger' admin />
            </TabsContent>
          )}
          {reports && (
            <TabsContent value='usage'>
              <OrganizationLedger path={path} kind='usage' admin />
            </TabsContent>
          )}
        </Tabs>
      )}
    </>
  )
}

function AdjustmentForm(props: {
  org: Organization
  path: string
  action: Adjustment
  label: string
  close: () => void
}) {
  const { t } = useTranslation()
  const { saved } = usePlatform()
  const client = useQueryClient()
  const scope = useOrganizationScope()
  const write = useEnterpriseWrite()
  const action = props.action
  const endpoints = {
    credit: 'credits',
    reverse: 'reversals',
    refund: 'refunds',
  }
  const schema = adjustmentSchema(action)
  const form = useForm({
    resolver: zodResolver(schema),
    defaultValues: {
      amount: '',
      reason: '',
      operation_id: '',
      reference: '',
      charge_id: '',
    },
  })
  const amount = useWatch({ control: form.control, name: 'amount' })
  const submit = useMutation({
    retry: false,
    mutationFn: (v: z.infer<typeof schema>) =>
      write(
        'post',
        props.path + '/' + endpoints[action],
        {
          amount: Number(v.amount),
          operation_id: v.operation_id,
          reason: v.reason,
          ...(action === 'credit' ? {} : { reference: v.reference }),
          ...(action === 'refund' ? { charge_id: v.charge_id } : {}),
        },
        { action, organizationID: props.org.id }
      ),
    onSuccess: () => {
      props.close()
      saved()
      void client.invalidateQueries({ queryKey: scope })
    },
  })
  return (
    <Form {...form}>
      <WriteDialog
        title={props.label}
        description={props.org.name + ' · /' + props.org.path_key + '/'}
        submit={props.label}
        pending={submit.isPending}
        close={props.close}
        destructive={action !== 'credit'}
        onSubmit={form.handleSubmit((v) => submit.mutate(v))}
      >
        <PlatformField
          name='operation_id'
          label={t('Operation ID')}
          hint={t(
            'Use a unique business reference. Reuse it only when retrying this exact operation.'
          )}
        />
        {action !== 'credit' && (
          <PlatformField
            name='reference'
            label={
              action === 'reverse'
                ? t('Original credit ID')
                : t('Original settlement ID')
            }
          />
        )}
        {action === 'refund' && (
          <PlatformField name='charge_id' label={t('Charge ID')} />
        )}
        <AmountField
          name='amount'
          label={t('Amount in quota units')}
          value={amount}
        />
      </WriteDialog>
    </Form>
  )
}
