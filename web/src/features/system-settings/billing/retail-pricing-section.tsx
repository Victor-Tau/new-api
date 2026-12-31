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
import { useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { Accordion } from '@/components/ui/accordion'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { useMatrix } from '@/features/enterprise/lib/use-matrix'

import { SettingsAccordion } from '../components/settings-accordion'
import {
  SettingsPageActionsPortal,
  SettingsPageFormActions,
} from '../components/settings-page-context'
import { useUpdateOption } from '../hooks/use-update-option'
import { RetailBatchOverrides, RetailComparison } from './retail-comparison'
import { NewRetailGroup, RetailGroupSummary } from './retail-group-header'
import {
  moveRate,
  parsePolicy,
  type Policy,
  type Rate,
  studentDiscountGroups,
  validRate,
} from './retail-policy'
import { RetailRates } from './retail-rates'

export function RetailPricingSection(props: {
  raw: string
  discounts?: boolean
  emailRules?: string
}) {
  const { t } = useTranslation()
  const policy = parsePolicy(props.raw)
  if (!policy) return <p role='alert'>{t('Failed to load settings')}</p>
  if (props.discounts) {
    return <RuleEditor policy={policy} emailRules={props.emailRules} />
  }
  return <PriceGroups policy={policy} />
}

function PriceGroups(props: { policy: Policy }) {
  const matrix = useMatrix()
  return <RuleEditor policy={props.policy} matrix={matrix} />
}

function RuleEditor(props: {
  policy: Policy
  matrix?: ReturnType<typeof useMatrix>
  emailRules?: string
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const mutation = useUpdateOption()
  const discounts = !props.matrix
  const list = discounts ? 'discounts' : 'prices'
  const used = discounts
    ? props.policy.used_discounts
    : props.policy.used_prices
  const students = studentDiscountGroups(props.emailRules)

  const [draft, setDraft] = useState<{ base: Policy; rates: Rate[] }>()
  const [adding, setAdding] = useState(false)
  const [open, setOpen] = useState<string[]>([])
  const [visited, setVisited] = useState(new Set<string>())
  const [focus, setFocus] = useState<{ name: string }>()
  const target = useRef<HTMLDivElement>(null)
  const addButton = useRef<HTMLButtonElement>(null)
  const base = draft?.base ?? props.policy
  const rates = draft?.rates ?? base[list]
  const stale =
    !!draft && !mutation.isPending && base.version !== props.policy.version
  const full = discounts && rates.length >= 48

  useLayoutEffect(() => {
    const field =
      target.current?.querySelector<HTMLInputElement>(
        'input[aria-invalid=true]'
      ) ?? target.current?.querySelector<HTMLInputElement>('input')
    field?.focus()
    field?.scrollIntoView?.({ block: 'center' })
  }, [focus])

  function update(next: Rate[]) {
    setDraft(
      JSON.stringify(next) === JSON.stringify(base[list])
        ? undefined
        : { base, rates: next }
    )
  }

  function expand(names: string[]) {
    setOpen(names)
    setVisited((current) => new Set([...current, ...names]))
  }

  function edit(name: string) {
    if (!open.includes(name)) expand([...open, name])
    setFocus({ name })
  }

  function reset() {
    setDraft(undefined)
    setAdding(false)
    setOpen([])
    setVisited(new Set())
    setFocus(undefined)
    mutation.reset()
  }

  function save() {
    const invalid = rates.find((r) => !validRate(r, discounts))
    if (invalid) {
      edit(invalid.name)
      return
    }
    mutation.mutate(
      {
        key: 'RetailPricing',
        value: JSON.stringify({ version: base.version, [list]: rates }),
      },
      {
        onSuccess: () => {
          setDraft(undefined)
        },
        onError: () => {
          void client.invalidateQueries({ queryKey: ['system-options'] })
        },
      }
    )
  }

  return (
    <fieldset className='grid min-w-0 gap-4' disabled={mutation.isPending}>
      <SettingsPageActionsPortal>
        <Button
          type='button'
          size='sm'
          variant='outline'
          ref={addButton}
          disabled={mutation.isPending || full}
          onClick={() => setAdding(true)}
        >
          {discounts ? t('Add discount group') : t('Add price group')}
        </Button>
      </SettingsPageActionsPortal>
      <SettingsPageFormActions
        onSave={save}
        onReset={reset}
        isSaving={mutation.isPending}
        isSaveDisabled={!draft || adding || stale}
      />
      <p className='text-muted-foreground text-sm'>
        {discounts
          ? t(
              'Apply discounts from top to bottom. VIP0 to VIP5 follow the current tier. Link student discounts in VIP Management.'
            )
          : t(
              'All keys share one retail price group. New customers use default. Model overrides take priority over vendor overrides and the global rate.'
            )}
      </p>
      {stale && (
        <Alert variant='destructive'>
          <AlertDescription>
            {t(
              'The pricing settings changed. Reset to load the latest rules before editing again.'
            )}
          </AlertDescription>
        </Alert>
      )}
      {full && (
        <p className='text-muted-foreground text-sm'>
          {t('The limit is 48 discount groups.')}
        </p>
      )}
      {adding && !full && (
        <NewRetailGroup
          rates={rates}
          discounts={discounts}
          onCancel={() => {
            setAdding(false)
            addButton.current?.focus()
          }}
          onCreate={(name) => {
            update([...rates, { name, global: 1 }])
            setAdding(false)
            edit(name)
          }}
        />
      )}
      {rates.length === 0 && !adding && (
        <EmptyState title={t('No groups yet. Add a group to get started.')} />
      )}
      <Accordion
        multiple
        value={open}
        onValueChange={expand}
        className='min-w-0 gap-3'
      >
        {rates.map((rate, index) => {
          const name = rate.name
          const inUse = used.includes(name)
          const student = students.includes(name)
          const locked = inUse || (discounts ? student : name === 'default')
          const change = (next: Rate) =>
            update(rates.map((r) => (r === rate ? next : r)))
          const remove = () => {
            update(rates.filter((r) => r !== rate))
            setOpen(open.filter((n) => n !== name))
            addButton.current?.focus()
          }
          return (
            <SettingsAccordion
              key={name}
              value={name}
              title={name}
              className='bg-card text-card-foreground ring-foreground/10 min-w-0 rounded-xl px-4 py-1 ring-1 not-last:border-0'
              keepMounted={visited.has(name)}
              summary={
                <RetailGroupSummary
                  rate={rate}
                  order={discounts ? index + 1 : undefined}
                  student={student}
                  used={inUse}
                />
              }
            >
              <div
                ref={focus?.name === name ? target : undefined}
                className='grid min-w-0 gap-4'
              >
                <RetailRates
                  rate={rate}
                  discounts={discounts}
                  onChange={change}
                  onRemove={locked ? undefined : remove}
                  onMoveUp={
                    index > 0
                      ? () => update(moveRate(rates, index, -1))
                      : undefined
                  }
                  onMoveDown={
                    index < rates.length - 1
                      ? () => update(moveRate(rates, index, 1))
                      : undefined
                  }
                />
                {props.matrix?.data && (
                  <RetailBatchOverrides
                    rows={props.matrix.data}
                    rate={rate}
                    onChange={change}
                  />
                )}
              </div>
            </SettingsAccordion>
          )
        })}
      </Accordion>
      {props.matrix && <RetailComparison rates={rates} matrix={props.matrix} />}
    </fieldset>
  )
}
