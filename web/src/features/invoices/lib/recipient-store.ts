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
import { z } from 'zod'
import { createStore } from 'zustand'

import { siteKey } from '@/lib/site'

import type { Recipient } from '../types'
import { recipientSchema } from './invoice'

type State = {
  recipients: Recipient[]
  save: (recipient: Recipient) => void
  remove: (recipient: Recipient) => void
}

export function createRecipientStore(userId: number) {
  const key = siteKey(`invoice-recipients:${userId}`)
  function read(): Recipient[] {
    try {
      return z
        .array(recipientSchema)
        .parse(JSON.parse(localStorage.getItem(key) ?? '[]'))
    } catch {
      return []
    }
  }
  function excluding(recipient: Recipient): Recipient[] {
    return read().filter(
      (r) =>
        r.title !== recipient.title ||
        r.title_type !== recipient.title_type ||
        r.tax_id !== recipient.tax_id
    )
  }
  return createStore<State>((set) => {
    function write(recipients: Recipient[]) {
      if (recipients.length) {
        localStorage.setItem(key, JSON.stringify(recipients))
      } else localStorage.removeItem(key)
      set({ recipients })
    }
    return {
      recipients: read(),
      save: (recipient) => write([recipient, ...excluding(recipient)]),
      remove: (recipient) => write(excluding(recipient)),
    }
  })
}
