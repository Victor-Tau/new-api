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
import { useId } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { FieldGroup, FieldLabel } from '@/components/ui/field'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Switch } from '@/components/ui/switch'

import type { Change, Rule } from '../api'
import { ruleFormSchema, rulePayload, ruleValues } from '../lib/rule'

export function RuleEditor(props: {
  draft: Rule | 'new' | 'example'
  pending: boolean
  close: () => void
  submit: (change: Change) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const existing = typeof props.draft === 'object' ? props.draft : undefined
  const defaults = ruleValues(existing)
  if (props.draft === 'example') {
    defaults.error_code = 'cyber-policy'
    defaults.action = 'block_session'
  }
  const form = useForm({
    resolver: zodResolver(ruleFormSchema),
    defaultValues: defaults,
  })
  const block =
    useWatch({ control: form.control, name: 'action' }) === 'block_session'

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !props.pending) props.close()
      }}
      title={existing ? t('Edit rule') : t('Add rule')}
      description={t(
        'Match an upstream error code exactly, ignoring case. Leave the channel and HTTP status blank to match all.'
      )}
      contentClassName='sm:max-w-lg'
      footer={
        <>
          <Button
            variant='outline'
            disabled={props.pending}
            onClick={props.close}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' form={id} disabled={props.pending}>
            {props.pending ? t('Saving...') : t('Save')}
          </Button>
        </>
      }
    >
      <Form {...form}>
        <form
          id={id}
          onSubmit={form.handleSubmit((values) => {
            if (!props.pending) {
              props.submit({
                kind: 'save',
                id: existing?.id,
                rule: rulePayload(values),
              })
            }
          })}
        >
          <fieldset disabled={props.pending}>
            <FieldGroup className='gap-4'>
              <FormField
                control={form.control}
                name='error_code'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Upstream error code')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        placeholder='cyber-policy'
                        className='font-mono'
                        aria-required
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <div className='grid grid-cols-2 items-start gap-3'>
                {(['channel_id', 'status_code'] as const).map((name) => (
                  <FormField
                    key={name}
                    control={form.control}
                    name={name}
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>
                          {name === 'channel_id'
                            ? t('Channel ID')
                            : t('HTTP status')}
                        </FormLabel>
                        <FormControl>
                          <Input
                            {...field}
                            inputMode='numeric'
                            placeholder={
                              name === 'channel_id'
                                ? t('All channels')
                                : '400–599'
                            }
                          />
                        </FormControl>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                ))}
              </div>
              <FormField
                control={form.control}
                name='action'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Action')}</FormLabel>
                    <FormControl>
                      <RadioGroup
                        aria-label={t('Action')}
                        className='flex flex-wrap gap-x-6 gap-y-2'
                        value={field.value}
                        onValueChange={field.onChange}
                        disabled={props.pending}
                      >
                        <FieldLabel>
                          <RadioGroupItem value='audit' />
                          {t('Audit only')}
                        </FieldLabel>
                        <FieldLabel>
                          <RadioGroupItem value='block_session' />
                          {t('Block session')}
                        </FieldLabel>
                      </RadioGroup>
                    </FormControl>
                    <FormDescription>
                      {block
                        ? t(
                            'Reject later requests with the same user and inbound session ID. Without a valid session ID, only record the event.'
                          )
                        : t('Record the event and allow subsequent requests.')}
                    </FormDescription>
                  </FormItem>
                )}
              />
              {block && (
                <FormField
                  control={form.control}
                  name='duration_minutes'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Block duration (minutes)')}</FormLabel>
                      <FormControl>
                        <Input {...field} inputMode='numeric' aria-required />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'Use 0 for a permanent block. The maximum timed block is one year.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
              <FormField
                control={form.control}
                name='user_message'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Message to user')}</FormLabel>
                    <FormControl>
                      <Input {...field} />
                    </FormControl>
                    <FormDescription>
                      {block
                        ? t(
                            'Shown for this error and later requests from the blocked session. Leave blank for the default messages.'
                          )
                        : t(
                            'Shown if this error is returned to the user. Leave blank to keep the original message.'
                          )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='enabled'
                render={({ field }) => (
                  <FormItem className='flex items-center justify-between border-t pt-4'>
                    <FormLabel>{t('Enabled')}</FormLabel>
                    <FormControl>
                      <Switch
                        aria-label={t('Enabled')}
                        checked={field.value}
                        onCheckedChange={field.onChange}
                        disabled={props.pending}
                      />
                    </FormControl>
                  </FormItem>
                )}
              />
            </FieldGroup>
          </fieldset>
        </form>
      </Form>
    </Dialog>
  )
}
