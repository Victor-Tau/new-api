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
import { ChevronDown, KeyRound } from 'lucide-react'
import { useId, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import type { GatewayCommand, Inventory } from '../api'
import { SetupWizard } from './setup-wizard'

export function ServerRequirements(props: { expanded: boolean }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(props.expanded)
  return (
    <Collapsible
      className='rounded-xl border'
      open={open}
      onOpenChange={setOpen}
    >
      <CollapsibleTrigger
        render={
          <Button
            variant='ghost'
            className='group h-auto w-full justify-start px-4 py-3'
          />
        }
      >
        <KeyRound aria-hidden='true' />
        {t('Passwordless SSH requirements')}
        <ChevronDown
          aria-hidden='true'
          className='ms-auto group-data-panel-open:rotate-180'
        />
      </CollapsibleTrigger>
      <CollapsibleContent>
        <ol className='text-muted-foreground list-decimal space-y-2 px-5 ps-9 pb-4 text-sm break-words'>
          <li>
            {t(
              'Mount /etc/new-api/cpr-ssh/ read-only on this server with config, known_hosts and the SSH key files.'
            )}
          </li>
          <li>
            {t(
              'In /etc/new-api/cpr-ssh/config, define a Host alias with HostName, User and IdentityFile. Port is optional. Keep IdentityFile directly in the same directory.'
            )}
          </li>
          <li>
            {t(
              'Use a dedicated non-root account on Linux x86_64 with systemd user services and linger enabled. Prepare /etc/cpr-transfer/transfer.json and TLS files on the remote host.'
            )}
          </li>
        </ol>
      </CollapsibleContent>
    </Collapsible>
  )
}

export function ServerEditor(props: {
  inventory?: Inventory
  current: string
  aliases: string[]
  close: () => void
  submit: (command: GatewayCommand) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const form = useForm({
    defaultValues: { alias: '' },
    resolver: zodResolver(
      z.object({
        alias: z
          .string()
          .refine(
            (alias) => props.aliases.includes(alias),
            t('Select an SSH alias')
          ),
      })
    ),
  })
  const editing = Boolean(props.current)
  const [setup, setSetup] = useState(!editing && !props.aliases.length)
  if (setup) {
    return (
      <SetupWizard
        {...props}
        existing={props.aliases.length ? () => setSetup(false) : undefined}
      />
    )
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.close()
      }}
      title={editing ? t('Change server') : t('Add server')}
      description={
        editing
          ? t(
              'Replace {{alias}} in the list. The existing remote service will keep running.',
              { alias: props.current }
            )
          : t(
              'Select an unused host from the SSH configuration. You can deploy after registration.'
            )
      }
      contentClassName='sm:max-w-md'
      footer={
        <>
          <Button variant='outline' onClick={props.close}>
            {t('Cancel')}
          </Button>
          <Button type='submit' form={id}>
            {t('Save')}
          </Button>
        </>
      }
    >
      {!editing && (
        <Button
          className='mb-4 w-full'
          variant='outline'
          onClick={() => setSetup(true)}
        >
          {t('Configure a new SSH host')}
        </Button>
      )}
      <Form {...form}>
        <form
          id={id}
          onSubmit={form.handleSubmit(({ alias }) => {
            props.submit({
              alias: props.current || alias,
              replacement: editing ? alias : '',
              action: editing ? 'edit' : 'add',
              sha256: '',
            })
          })}
        >
          <FormField
            control={form.control}
            name='alias'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('SSH alias')}</FormLabel>
                <FormControl>
                  <NativeSelect {...field} className='w-full'>
                    <NativeSelectOption value='' disabled>
                      {t('Select an SSH alias')}
                    </NativeSelectOption>
                    {props.aliases.map((alias) => (
                      <NativeSelectOption key={alias} value={alias}>
                        {alias}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        </form>
      </Form>
    </Dialog>
  )
}
