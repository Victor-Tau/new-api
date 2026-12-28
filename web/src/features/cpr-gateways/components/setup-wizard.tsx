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
import { useId, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'

import { listGateways, type GatewayCommand, type Inventory } from '../api'
import {
  mountCommand,
  prepareCommand,
  setupSchema,
  type Setup,
} from '../lib/setup'

function Command(props: { title: string; command: string }) {
  const { t } = useTranslation()
  return (
    <section className='min-w-0 space-y-2'>
      <div className='flex items-center justify-between gap-3'>
        <h3 className='font-medium'>{props.title}</h3>
        <CopyButton
          value={props.command}
          variant='outline'
          size='sm'
          aria-label={props.title}
        >
          {t('Copy command')}
        </CopyButton>
      </div>
      <pre
        tabIndex={0}
        className='bg-muted max-h-44 overflow-auto rounded-md p-3 text-xs'
      >
        {props.command}
      </pre>
    </section>
  )
}

export function SetupWizard(props: {
  inventory?: Inventory
  close: () => void
  existing?: () => void
  submit: (command: GatewayCommand) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const client = useQueryClient()
  const [setup, setSetup] = useState<Setup>()
  const fields: Record<keyof Setup, string> = {
    alias: t('Existing administrator SSH alias'),
    ip: t('Gateway private IPv4'),
    origin: t('CPR HTTPS hostname'),
    sshPort: t('Private SSH port'),
    gatewayPort: t('Gateway TLS port'),
    upstreamPort: t('Local CPR HTTP port'),
  }
  const form = useForm<Setup>({
    resolver: zodResolver(setupSchema),
    defaultValues: {
      alias: '',
      ip: '',
      origin: '',
      sshPort: '22',
      gatewayPort: '8443',
      upstreamPort: '8080',
    },
  })
  const check = useMutation({
    mutationFn: listGateways,
    retry: false,
    onSuccess: (data) => client.setQueryData(['cpr-gateways'], data),
  })
  const found =
    setup &&
    check.isSuccess &&
    check.data.aliases.includes(setup.alias) &&
    !check.data.gateways.some((g) => g.alias === setup.alias) &&
    check.data.prepared.includes(setup.alias)
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.close()
      }}
      title={t('Add server')}
      description={
        setup
          ? t(
              'Run these commands on the New API host, then check the configuration here.'
            )
          : t(
              'Use an existing trusted SSH alias with passwordless sudo on a fresh Linux x86_64 gateway.'
            )
      }
      bodyClassName='space-y-4 text-sm'
      footer={
        <>
          <Button
            variant='outline'
            disabled={check.isPending}
            onClick={() => {
              if (setup) {
                setSetup(undefined)
                check.reset()
              } else props.close()
            }}
          >
            {setup ? t('Back') : t('Cancel')}
          </Button>
          {!setup && (
            <Button type='submit' form={id}>
              {t('Generate commands')}
            </Button>
          )}
          {setup && !found && (
            <Button disabled={check.isPending} onClick={() => check.mutate()}>
              {check.isPending
                ? t('Checking configuration')
                : t('Check configuration')}
            </Button>
          )}
          {setup && found && (
            <Button
              onClick={() =>
                props.submit({
                  action: 'add',
                  alias: setup.alias,
                  replacement: '',
                  sha256: '',
                })
              }
            >
              {t('Save')}
            </Button>
          )}
        </>
      }
    >
      {!setup && (
        <>
          {props.existing && (
            <Button variant='outline' onClick={props.existing}>
              {t('Use a configured SSH alias')}
            </Button>
          )}
          <Form {...form}>
            <form
              id={id}
              className='grid gap-4 sm:grid-cols-2'
              onSubmit={form.handleSubmit(
                (values) => {
                  if (
                    props.inventory?.aliases.includes(values.alias) ||
                    props.inventory?.gateways.some(
                      (g) => g.alias === values.alias
                    )
                  ) {
                    form.setError('alias', {
                      message: t('Gateway already exists'),
                    })
                    return
                  }
                  setSetup(values)
                },
                (errors) => {
                  for (const key of Object.keys(errors) as (keyof Setup)[]) {
                    form.setError(key, {
                      message: t('Check the value for {{field}}', {
                        field: fields[key],
                      }),
                    })
                  }
                }
              )}
            >
              {(Object.keys(fields) as (keyof Setup)[]).map((name) => (
                <FormField
                  key={name}
                  control={form.control}
                  name={name}
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{fields[name]}</FormLabel>
                      <FormControl>
                        <Input autoComplete='off' {...field} />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              ))}
            </form>
          </Form>
          <p className='text-muted-foreground'>
            {t(
              'Use lowercase letters, digits and hyphens for the alias. Enter a private or CGNAT address and a hostname without https://. Use separate ports for SSH, HTTPS (443) and the gateway.'
            )}
          </p>
        </>
      )}
      {setup && (
        <>
          <p className='break-words'>
            <strong>{setup.alias}</strong> · {setup.ip}:{setup.gatewayPort} →
            https://{setup.origin}
          </p>
          {found ? (
            <p role='status'>
              {t(
                'Local SSH and profile files detected. Save to verify your identity and probe SSH. Deploy separately after the probe succeeds.'
              )}
            </p>
          ) : (
            <>
              <p>
                {t(
                  'Requires OpenSSL, Python 3, Docker and sudo. Creates cpr-deploy, SSH keys and one-year TLS certificates. Only run once per new host. Keep the private ports restricted to New API.'
                )}
              </p>
              <Command
                title={t('1. Prepare the gateway and client')}
                command={prepareCommand(setup)}
              />
              <p>
                {t(
                  'Only for the first setup. Run in the new-api Compose directory during maintenance. This recreates the container and briefly interrupts service. Merge existing overrides manually.'
                )}
              </p>
              <Command
                title={t('2. Mount the files read-only')}
                command={mountCommand}
              />
              {check.isSuccess && (
                <p role='alert'>
                  {t(
                    'Configuration not detected. Check the alias, file permissions, container user and read-only mounts, then retry.'
                  )}
                </p>
              )}
            </>
          )}
          <p className='text-muted-foreground'>
            {t(
              'For a type 65 channel, use profile {{alias}} and base URL https://{{origin}}. No channels or traffic will be changed.',
              setup
            )}
          </p>
        </>
      )}
    </Dialog>
  )
}
