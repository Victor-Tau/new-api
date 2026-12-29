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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { useStore } from 'zustand'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import { createRecipientStore } from '../lib/recipient-store'
import type { Recipient } from '../types'

export function SavedRecipients(props: {
  userId: number
  readRecipient: () => Promise<Recipient | undefined>
  fill: (recipient: Recipient) => void
}) {
  const { t } = useTranslation()
  const [store] = useState(() => createRecipientStore(props.userId))
  const { recipients, save, remove } = useStore(store)
  const [selected, setSelected] = useState<Recipient>()
  const [confirm, setConfirm] = useState(false)

  async function saveCurrent() {
    const recipient = await props.readRecipient()
    if (!recipient) return
    try {
      save(recipient)
      setSelected(recipient)
      toast.success(t('Invoice title saved in this browser.'))
    } catch {
      toast.error(t('Could not update saved titles in this browser.'))
    }
  }

  return (
    <div className='flex flex-wrap items-center gap-2'>
      {recipients.length > 0 && (
        <>
          <NativeSelect
            className='min-w-0 flex-1 basis-44'
            aria-label={t('Saved titles')}
            value={selected ? recipients.indexOf(selected) : -1}
            onChange={(e) => {
              const recipient = recipients[Number(e.target.value)]
              setSelected(recipient)
              if (recipient) props.fill(recipient)
            }}
          >
            <NativeSelectOption value={-1}>
              {t('Saved titles')}
            </NativeSelectOption>
            {recipients.map((r, index) => (
              <NativeSelectOption key={JSON.stringify(r)} value={index}>
                {r.title}
                {r.tax_id ? ` · ${r.tax_id}` : ''}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <Button
            type='button'
            variant='outline'
            disabled={!selected}
            onClick={() => setConfirm(true)}
          >
            {t('Remove')}
          </Button>
        </>
      )}
      <Button
        type='button'
        variant='secondary'
        onClick={() => void saveCurrent()}
      >
        {t('Save title in this browser')}
      </Button>
      {selected && confirm && (
        <ConfirmDialog
          open
          onOpenChange={setConfirm}
          title={t('Remove this saved title?')}
          desc={<p className='break-all'>{selected.title}</p>}
          destructive
          confirmText={t('Remove')}
          handleConfirm={() => {
            try {
              remove(selected)
              setSelected(undefined)
              setConfirm(false)
            } catch {
              toast.error(t('Could not update saved titles in this browser.'))
            }
          }}
        />
      )}
    </div>
  )
}
